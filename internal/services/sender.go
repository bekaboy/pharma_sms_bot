package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// Campaign lifecycle values used by the send worker.
const (
	CampaignSending   = "sending"
	CampaignPaused    = "paused"
	CampaignCompleted = "completed"
	CampaignPartial   = "partial"
	CampaignFailed    = "failed"
)

// ErrDailyBudgetExhausted is returned when the day's sending allowance is gone.
// It is a normal stop condition, not a failure: the worker parks the campaign
// and it resumes tomorrow.
var ErrDailyBudgetExhausted = errors.New("daily sending budget exhausted")

// SenderConfig configures the paced, resumable send worker.
type SenderConfig struct {
	PerSecond  int
	PauseEvery int
	PauseFor   time.Duration
	DailyMax   int
	MaxRetries int
	Now        func() time.Time
	// ProgressFunc, when set, is called as the campaign advances so the caller
	// can report progress without waiting for the whole run to finish.
	ProgressFunc func(sent, total, failed int)
	// Pace is an optional process-wide pacer. When nil a local one is created.
	// Supplying a shared one keeps consecutive campaigns inside the same rate
	// limit instead of each getting its own fresh burst allowance.
	Pace *Pacer
}

// SendOutcome summarises what a worker run achieved.
type SendOutcome struct {
	CampaignID   string
	Sent         int
	Failed       int
	Skipped      int
	BudgetHit    bool
	StoppedEarly bool
	Elapsed      time.Duration
}

// CampaignSender dispatches a campaign's queued recipients with pacing, a daily
// cap, per-recipient retries, and a ledger written before each message so an
// interrupted run resumes instead of duplicating.
type CampaignSender struct {
	supabase *SupabaseClient
	httpsms  *HTTPSMSClient
	// telegram is optional. Without it a campaign targeting Telegram reports the
	// recipients as unreachable rather than silently sending nothing, which is
	// the failure that looks like success.
	telegram *TelegramSender
	// publicURL turns a stored object key into a URL Telegram can fetch. It is
	// supplied by the R2 client, which is the only thing that knows the bucket's
	// public base.
	publicURL func(objectKey string) string
	cfg       SenderConfig
	// budget is the day's sending allowance. It is process-wide rather than
	// per-run: a budget created per campaign resets on every restart and on
	// every campaign, so the configured daily cap was not actually a daily cap.
	budget *DailyBudget
	pace   *Pacer
}

// NewCampaignSender builds a sender with sane defaults.
func NewCampaignSender(s *SupabaseClient, h *HTTPSMSClient, cfg SenderConfig) *CampaignSender {
	if cfg.PerSecond <= 0 {
		cfg.PerSecond = 2
	}
	if cfg.PauseEvery <= 0 {
		cfg.PauseEvery = 50
	}
	if cfg.PauseFor <= 0 {
		cfg.PauseFor = 5 * time.Second
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 3
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	// Shared across the process, not per campaign. A limiter constructed per run
	// gave every campaign a fresh burst allowance, so the configured rate was
	// never a sustained platform-wide limit, and a budget constructed per run
	// meant SMS_DAILY_MAX was not a daily cap at all.
	if cfg.Pace == nil {
		cfg.Pace = newSharedPacer(cfg.PerSecond, cfg.PauseEvery, cfg.PauseFor)
	}
	budget := newSharedDailyBudget(cfg.DailyMax, cfg.Now)

	return &CampaignSender{supabase: s, httpsms: h, cfg: cfg, budget: budget, pace: cfg.Pace}
}

// DailyBudget exposes the shared budget for operator-facing messages.
func (s *CampaignSender) DailyBudget() *DailyBudget { return s.budget }

// WithTelegram attaches the direct-message sender, enabling the telegram and
// both channels.
//
// r2 supplies the public base for product images; Telegram fetches an image by
// URL, so without it a direct message carries its caption alone.
func (s *CampaignSender) WithTelegram(t *TelegramSender, r2 *R2Client) *CampaignSender {
	s.telegram = t
	if r2 != nil && r2.isR2Configured() {
		s.publicURL = func(objectKey string) string {
			if url := r2.PublicURL(objectKey); url != "" {
				return url
			}
			return ""
		}
	}
	return s
}

// ClaimQueuedRecipients atomically claims a batch of queued recipients.
//
// The UPDATE ... WHERE status = 'queued' RETURNING is the real guard against
// sending the same message twice. Previously a plain SELECT read the queued rows
// and a later UPDATE recorded the result, so two workers -- or a worker that
// restarted between the read and the send -- would both pick up the same
// recipient and both send.
//
// A recipient whose row is still 'sending' from a crashed run is stranded. The
// reclaim below picks those up once they are older than the stale window, which
// is the only safe time to conclude no live worker holds them.
func (c *SupabaseClient) ClaimQueuedRecipients(ctx context.Context, campaignID string, limit int) ([]CampaignMessage, error) {
	rows, err := c.pool.Query(ctx, `
		WITH claimed AS (
		    UPDATE campaign_messages
		       SET status = $2, attempts = attempts + 1
		     WHERE id IN (
		         SELECT id FROM campaign_messages
		          WHERE campaign_id = $1 AND status = $3
		          ORDER BY created_at
		          LIMIT $4
		          FOR UPDATE SKIP LOCKED
		     )
		    RETURNING id, campaign_id, COALESCE(buyer_id::text,''), phone_number,
		              status, attempts, created_at, error
		)
		SELECT id, campaign_id, COALESCE(buyer_id::text,''), phone_number, status, attempts, created_at
		  FROM claimed
		 ORDER BY created_at
	`, campaignID, MsgSending, MsgPending, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []CampaignMessage{}
	for rows.Next() {
		var m CampaignMessage
		if err := rows.Scan(&m.ID, &m.CampaignID, &m.BuyerID, &m.PhoneNumber,
			&m.Status, &m.Attempts, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ReclaimStuckRecipients returns rows a crashed run left in 'sending' back to
// the queue.
//
// Without this, a process that dies mid-campaign strands every recipient it had
// claimed: they are neither queued (so never retried) nor sent (so never
// reported), and the campaign silently under-delivers. The window is deliberately
// long so a slow in-flight send is never stolen out from under a live worker.
func (c *SupabaseClient) ReclaimStuckRecipients(ctx context.Context, campaignID string, olderThan time.Duration) (int, error) {
	if olderThan <= 0 {
		olderThan = 10 * time.Minute
	}
	tag, err := c.pool.Exec(ctx, `
		UPDATE campaign_messages
		   SET status = $2, error = 'reclaimed after an interrupted send'
		 WHERE campaign_id = $1
		   AND status = $3
		   AND created_at < now() - $4::interval
	`, campaignID, MsgPending, MsgSending, fmt.Sprintf("%d seconds", int(olderThan.Seconds())))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ReleaseClaim returns a claimed recipient to the queue, used when a send is
// abandoned before it was actually attempted.
func (c *SupabaseClient) ReleaseClaim(ctx context.Context, campaignID, phone string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE campaign_messages
		   SET status = $3, attempts = GREATEST(attempts - 1, 0)
		 WHERE campaign_id = $1 AND phone_number = $2 AND status = $4
	`, campaignID, phone, MsgPending, MsgSending)
	return err
}

// SuppressRecipient removes a staged recipient that send policy filtered out.
//
// ReleaseClaim only matches rows a worker has already claimed, which is the
// wrong primitive here: policy runs against freshly staged rows that are still
// 'queued', so releasing them silently matched nothing and the weekly cap
// failed open. A row that is still queued is deleted outright because it was
// never attempted; a row a dispatcher claimed concurrently is returned to the
// queue instead, so the filter is re-applied on the next attempt rather than
// being sent.
func (c *SupabaseClient) SuppressRecipient(ctx context.Context, campaignID, phone string) error {
	_, err := c.pool.Exec(ctx, `
		WITH dropped AS (
			DELETE FROM campaign_messages
			 WHERE campaign_id = $1 AND phone_number = $2 AND status = $3
		)
		UPDATE campaign_messages
		   SET status = $4, attempts = GREATEST(attempts - 1, 0)
		 WHERE campaign_id = $1 AND phone_number = $2 AND status = $5
	`, campaignID, phone, MsgPending, MsgPending, MsgSending)
	return err
}

// SendCampaign paced-dispatches a campaign. It is safe to call again after an
// interruption: only recipients still in 'queued' state are attempted.
func (s *CampaignSender) SendCampaign(ctx context.Context, campaignID string, bodyFor func(CampaignMessage) string) (*SendOutcome, error) {
	started := s.cfg.Now()
	outcome := &SendOutcome{CampaignID: campaignID}

	// A crashed run may have left recipients stranded mid-flight.
	if n, err := s.supabase.ReclaimStuckRecipients(ctx, campaignID, 0); err != nil {
		log.Printf("campaign %s: could not reclaim interrupted sends: %v", campaignID, err)
	} else if n > 0 {
		log.Printf("campaign %s: reclaimed %d interrupted recipient(s)", campaignID, n)
	}

	// A bounded batch keeps memory flat and the ledger fresh; the caller can
	// loop until nothing is queued.
	recipients, err := s.supabase.ClaimQueuedRecipients(ctx, campaignID, 500)
	if err != nil {
		return nil, fmt.Errorf("claim recipients: %w", err)
	}
	if len(recipients) == 0 {
		return outcome, nil
	}

	routes, photoURL, err := s.route(ctx, campaignID, recipients)
	if err != nil {
		log.Printf("campaign %s: could not determine the delivery route: %v", campaignID, err)
	}

	_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignSending)

	// The sequential path sends one at a time, so the counters need no locking;
	// the mutex exists only to give sendOne a single signature.
	var counts sync.Mutex

	for _, r := range recipients {
		if err := ctx.Err(); err != nil {
			// Hand the unfinished rows back so a later run can pick them up
			// rather than leaving them stranded in 'sending'.
			_ = s.supabase.ReleaseClaim(ctx, campaignID, r.PhoneNumber)
			outcome.StoppedEarly = true
			break
		}

		if !s.budget.Allow() {
			// Park the campaign; queued rows remain for tomorrow. This row was
			// already claimed, so it has to be released too.
			_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignPaused)
			_ = s.supabase.ReleaseClaim(ctx, campaignID, r.PhoneNumber)
			outcome.BudgetHit = true
			outcome.StoppedEarly = true
			log.Printf("campaign %s: paused at daily budget (%s)", campaignID, s.budget)
			break
		}

		if err := s.pace.Wait(ctx); err != nil {
			_ = s.supabase.ReleaseClaim(ctx, campaignID, r.PhoneNumber)
			outcome.StoppedEarly = true
			break
		}

		body := bodyFor(r)
		if strings.TrimSpace(body) == "" {
			s.fail(ctx, campaignID, r.PhoneNumber, "empty message body", nil, &outcome.Failed)
			continue
		}
		body = TruncateToMaxBytes(body, MaxSMSBytes)

		if !s.deliver(ctx, &counts, campaignID, r, body, routes[r.PhoneNumber], photoURL, outcome) {
			continue
		}
		s.report(ctx, campaignID, outcome, len(recipients))
	}

	s.finalise(ctx, campaignID, outcome)

	outcome.Elapsed = s.cfg.Now().Sub(started)
	return outcome, nil
}

// SendCampaignConcurrent is SendCampaign with bounded parallel dispatch.
func (s *CampaignSender) SendCampaignConcurrent(ctx context.Context, campaignID string, bodyFor func(CampaignMessage) string, workers int) (*SendOutcome, error) {
	if workers <= 0 {
		workers = 3
	}
	if workers > 10 {
		workers = 10
	}

	started := s.cfg.Now()
	outcome := &SendOutcome{CampaignID: campaignID}

	if n, err := s.supabase.ReclaimStuckRecipients(ctx, campaignID, 0); err != nil {
		log.Printf("campaign %s: could not reclaim interrupted sends: %v", campaignID, err)
	} else if n > 0 {
		log.Printf("campaign %s: reclaimed %d interrupted recipient(s)", campaignID, n)
	}

	recipients, err := s.supabase.ClaimQueuedRecipients(ctx, campaignID, 2000)
	if err != nil {
		return nil, fmt.Errorf("claim recipients: %w", err)
	}
	if len(recipients) == 0 {
		return outcome, nil
	}

	_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignSending)

	concurrentRoutes, concurrentPhoto, err := s.route(ctx, campaignID, recipients)
	if err != nil {
		log.Printf("campaign %s: could not determine the delivery route: %v", campaignID, err)
	}

	var (
		wg        sync.WaitGroup
		sem       = make(chan struct{}, workers)
		hitBudget bool
	)
	// Guards the outcome counters shared by the send goroutines.
	var counts sync.Mutex

	for _, r := range recipients {
		if err := ctx.Err(); err != nil {
			_ = s.supabase.ReleaseClaim(ctx, campaignID, r.PhoneNumber)
			outcome.StoppedEarly = true
			break
		}

		if !s.budget.Allow() {
			_ = s.supabase.ReleaseClaim(ctx, campaignID, r.PhoneNumber)
			if !hitBudget {
				hitBudget = true
			}
			break
		}

		if err := s.pace.Wait(ctx); err != nil {
			_ = s.supabase.ReleaseClaim(ctx, campaignID, r.PhoneNumber)
			outcome.StoppedEarly = true
			break
		}

		rec := r
		wg.Add(1)
		go func() {
			// Deferred so a panic inside the goroutine cannot deadlock the
			// wait below; the handler still has to survive it, but the failure
			// is contained to this recipient.
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			// Registered last so it runs first on panic: recovery has to happen
			// before the semaphore is handed back. recover() is only effective
			// when called directly from a deferred function, so this cannot be
			// an ordinary call at the top of the body.
			defer func() {
				// A panic in one recipient must not take down the campaign or
				// deadlock the wait below. The row is released so it can be
				// retried rather than left claimed forever.
				if r := recover(); r != nil {
					log.Printf("campaign %s: panic sending to %s: %v", campaignID, rec.PhoneNumber, r)
					_ = s.supabase.ReleaseClaim(ctx, campaignID, rec.PhoneNumber)
				}
			}()

			body := bodyFor(rec)
			if strings.TrimSpace(body) == "" {
				s.fail(ctx, campaignID, rec.PhoneNumber, "empty message body", &counts, &outcome.Failed)
				return
			}
			s.deliver(ctx, &counts, campaignID, rec, TruncateToMaxBytes(body, MaxSMSBytes),
				concurrentRoutes[rec.PhoneNumber], concurrentPhoto, outcome)
		}()
	}

	wg.Wait()

	if hitBudget {
		outcome.BudgetHit = true
		outcome.StoppedEarly = true
		_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignPaused)
		log.Printf("campaign %s: paused at daily budget (%s)", campaignID, s.budget)
	}

	s.report(ctx, campaignID, outcome, len(recipients))
	s.finalise(ctx, campaignID, outcome)

	outcome.Elapsed = s.cfg.Now().Sub(started)
	return outcome, nil
}

// sendOne delivers one claimed recipient, retrying only failures that could
// plausibly succeed on a second attempt.
func (s *CampaignSender) sendOne(ctx context.Context, mu *sync.Mutex, campaignID string, r CampaignMessage, body string, outcome *SendOutcome) {
	var lastErr error

	for attempt := 1; attempt <= s.cfg.MaxRetries; attempt++ {
		res, err := s.httpsms.SendSMS(ctx, r.PhoneNumber, body, campaignMessageRequestID(campaignID, r.PhoneNumber))
		if err == nil {
			if res.Status == "failed" || res.Error != "" {
				reason := res.Error
				if reason == "" {
					reason = "api reported failure"
				}
				s.fail(ctx, campaignID, r.PhoneNumber, reason, mu, &outcome.Failed)
			} else {
				s.record(ctx, campaignID, r.PhoneNumber, res.ID)
				atomicAddInt(mu, &outcome.Sent, 1)
			}
			return
		}

		lastErr = err

		// A 4xx is a malformed request, an invalid number or a bad key: none of
		// those change on a second attempt, so retrying is pure cost. The old
		// code retried every error three times, including "invalid phone
		// number", which tripled the load and the latency for a guaranteed
		// failure.
		if !RetryableError(err) {
			break
		}
		if attempt == s.cfg.MaxRetries {
			break
		}

		// Linear backoff, bounded by the context so a shutdown does not have to
		// wait out a sleep.
		select {
		case <-ctx.Done():
			lastErr = ctx.Err()
			return
		case <-time.After(time.Duration(attempt) * time.Second):
		}
	}

	if lastErr != nil {
		reason := lastErr.Error()
		if AmbiguousDelivery(lastErr) {
			// The outcome is genuinely unknown: the request may have been
			// accepted. Saying so plainly is more useful than claiming a
			// definite failure, because the ledger reconciles against the API's
			// own message log and may well find it.
			reason += " (delivery unknown: the API may have accepted this message)"
		}
		s.fail(ctx, campaignID, r.PhoneNumber, reason, mu, &outcome.Failed)
	}
}

// campaignMessageRequestID is the traceable label sent as request_id.
//
// It is a label, not an idempotency key -- httpSMS stores and indexes it but
// does not deduplicate on it -- so the ledger claim above is what prevents a
// duplicate. Its value is that a message can be tied back to the exact
// campaign_message row that produced it.
func campaignMessageRequestID(campaignID, phone string) string {
	return fmt.Sprintf("cm:%s:%s", campaignID, phone)
}

func (s *CampaignSender) record(ctx context.Context, campaignID, phone, providerID string) {
	// A dropped ledger write means the recipient stays unrecorded and is
	// re-sent on the next run -- a real duplicate at the operator's expense.
	// The old code discarded these errors silently, so nothing indicated it.
	if err := s.supabase.RecordSendAttempt(ctx, campaignID, phone, providerID, MsgSent, ""); err != nil {
		log.Printf("campaign %s: RECORD FAILED for %s after a successful send: %v "+
			"(this recipient may be sent again)", campaignID, phone, err)
	}
}

func (s *CampaignSender) fail(ctx context.Context, campaignID, phone, reason string, mu *sync.Mutex, counter *int) {
	if err := s.supabase.MarkSendFailed(ctx, campaignID, phone, reason); err != nil {
		log.Printf("campaign %s: could not record a failure for %s: %v", campaignID, phone, err)
	}
	if mu != nil {
		atomicAddInt(mu, counter, 1)
	} else {
		*counter++
	}
}

func (s *CampaignSender) report(ctx context.Context, campaignID string, outcome *SendOutcome, total int) {
	if s.cfg.ProgressFunc == nil {
		return
	}
	if (outcome.Sent+outcome.Failed)%25 != 0 {
		return
	}
	s.cfg.ProgressFunc(outcome.Sent, total, outcome.Failed)
}

func (s *CampaignSender) finalise(ctx context.Context, campaignID string, outcome *SendOutcome) {
	progress, err := s.supabase.CampaignProgress(ctx, campaignID)
	if err != nil {
		log.Printf("campaign %s: could not read final progress: %v", campaignID, err)
		return
	}

	status := CampaignCompleted
	switch {
	case outcome.BudgetHit || outcome.StoppedEarly:
		status = CampaignPaused
	case progress.Pending > 0:
		status = CampaignPaused
	case progress.Failed > 0:
		status = CampaignPartial
	}
	if err := s.supabase.FinaliseCampaign(ctx, campaignID, status); err != nil {
		log.Printf("campaign %s: could not finalise: %v", campaignID, err)
	}
}

// route determines, for a claimed batch, which channel each recipient gets and
// what product image a direct message would carry.
//
// A failure here is logged rather than fatal: the caller falls back to SMS, which
// is the right degradation because a campaign that silently reached nobody would
// look identical to one that succeeded.
func (s *CampaignSender) route(ctx context.Context, campaignID string, recipients []CampaignMessage) (map[string]RecipientRoute, string, error) {
	channel, err := s.supabase.CampaignChannel(ctx, campaignID)
	if err != nil {
		return nil, "", err
	}
	if channel == ChannelSMS || s.telegram == nil {
		if channel != ChannelSMS && s.telegram == nil {
			log.Printf("campaign %s targets %q but no direct-message sender is configured; falling back to SMS",
				ShortID(campaignID), channel)
		}
		return nil, "", nil
	}

	var companyID string
	if err := s.supabase.pool.QueryRow(ctx,
		`SELECT company_id FROM campaigns WHERE id = $1`, campaignID).Scan(&companyID); err != nil {
		return nil, "", err
	}

	medicineIDs, err := s.supabase.campaignMedicineIDs(ctx, campaignID)
	if err != nil {
		return nil, "", err
	}

	photoURL := ""
	if imageKey, err := s.supabase.TelegramProductImageKey(ctx, companyID, medicineIDs); err != nil {
		log.Printf("campaign %s: could not resolve a product image: %v", ShortID(campaignID), err)
	} else if imageKey != "" && s.publicURL != nil {
		photoURL = s.publicURL(imageKey)
	}

	routes, err := s.supabase.RouteRecipients(ctx, campaignID, companyID, channel, recipients)
	if err != nil {
		return nil, "", err
	}
	return routes, photoURL, nil
}

// deliver routes one recipient to its channel, reporting whether it was handled.
//
// A Telegram recipient is recorded as delivered only once the message actually
// went out. Marking a row sent for a message that was never delivered would make
// the campaign report a success rate the operator never got.
func (s *CampaignSender) deliver(ctx context.Context, mu *sync.Mutex, campaignID string, r CampaignMessage, body string, route RecipientRoute, photoURL string, outcome *SendOutcome) bool {
	if route.Channel == ChannelTelegram {
		if s.telegram == nil {
			s.fail(ctx, campaignID, r.PhoneNumber, "no direct-message sender configured", mu, &outcome.Failed)
			return false
		}

		msg := TelegramMessageFor(route.TelegramChatID, r.PhoneNumber, body, photoURL)
		if err := s.telegram.SendDM(ctx, msg); err != nil {
			// A budget stop is a normal outcome, not a failure: the campaign is
			// parked and resumes when the allowance resets.
			if errors.Is(err, ErrDailyBudgetExhausted) {
				_ = s.supabase.ReleaseClaim(ctx, campaignID, r.PhoneNumber)
				outcome.BudgetHit = true
				outcome.StoppedEarly = true
				return false
			}
			s.fail(ctx, campaignID, r.PhoneNumber, err.Error(), mu, &outcome.Failed)
			return false
		}

		s.record(ctx, campaignID, r.PhoneNumber, "tg:"+r.PhoneNumber)
		atomicAddInt(mu, &outcome.Sent, 1)
		return true
	}

	s.sendOne(ctx, mu, campaignID, r, body, outcome)
	return true
}
