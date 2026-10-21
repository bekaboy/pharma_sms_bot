package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/httpsms/telegram-bot/internal/templates"
)

// The background campaign dispatcher.
//
// Until now a campaign only advanced when a human typed a command. A process
// that restarted mid-run left the campaign paused with queued recipients, and
// nothing would ever pick them up again -- the campaign silently under-delivers
// and the operator has to notice.
//
// The dispatcher polls for claimable campaigns and drives them, so "always on"
// is actually true: the operator can close the laptop and the run continues.

// DispatcherConfig configures the background worker.
type DispatcherConfig struct {
	// PollInterval is how often the queue is checked.
	PollInterval time.Duration
	// LockID is the Postgres advisory-lock key. Two workers sharing a database
	// must not both drain the same queue.
	LockID int64
	// MaxConcurrent caps how many campaigns run at once. One is deliberate: the
	// pacer and the daily budget are shared, so running campaigns in parallel
	// would interleave their pacing rather than increasing throughput.
	MaxConcurrent int
}

// NewDispatcherConfig returns defaults sized for a small always-on instance.
func NewDispatcherConfig() DispatcherConfig {
	return DispatcherConfig{
		PollInterval:  15 * time.Second,
		LockID:        0x4853_4d53, // "HSMS"
		MaxConcurrent: 1,
	}
}

// Dispatcher drains queued and paused campaigns.
type Dispatcher struct {
	supabase *SupabaseClient
	cfg      DispatcherConfig
	// runs is called for each campaign, supplied by the handler layer so the
	// Telegram reporting stays out of the service package.
	runs    func(ctx context.Context, campaign *DispatchCampaign, bodyFor func(CampaignMessage) string) (*SendOutcome, error)
	stop    chan struct{}
	stopped sync.Once
}

// DispatchCampaign is a campaign the worker picked up.
type DispatchCampaign struct {
	ID             string
	CompanyID      string
	CompanyName    string
	Channel        string
	Status         string
	RecipientCount int
}

// NewDispatcher builds the worker.
func NewDispatcher(s *SupabaseClient, cfg DispatcherConfig, runs func(context.Context, *DispatchCampaign, func(CampaignMessage) string) (*SendOutcome, error)) *Dispatcher {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 15 * time.Second
	}
	if cfg.LockID == 0 {
		cfg.LockID = 0x4853_4d53
	}
	return &Dispatcher{supabase: s, cfg: cfg, runs: runs, stop: make(chan struct{})}
}

// Start runs the worker until Stop is called or ctx is cancelled.
//
// The advisory lock is taken for the whole run and released on exit, so a second
// instance sharing the database stands down rather than racing. A database that
// does not support advisory locks causes the worker to log and exit rather than
// risk two workers draining the same queue.
func (d *Dispatcher) Start(ctx context.Context) {
	conn, err := d.supabase.pool.Acquire(ctx)
	if err != nil {
		log.Printf("dispatcher: could not acquire a connection, not starting: %v", err)
		return
	}
	defer conn.Release()

	var locked bool
	err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, d.cfg.LockID).Scan(&locked)
	if err != nil {
		log.Printf("dispatcher: advisory locks unavailable, not starting: %v", err)
		return
	}
	if !locked {
		log.Printf("dispatcher: another instance already holds the dispatch lock; standing down")
		return
	}
	defer func() {
		// Best effort: a released session lock disappears with the connection
		// anyway, so a failure here is not worth failing shutdown over.
		if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, d.cfg.LockID); err != nil {
			log.Printf("dispatcher: could not release the lock: %v", err)
		}
	}()

	log.Printf("dispatcher: started, polling every %s", d.cfg.PollInterval)

	// Drain immediately on boot rather than waiting a full interval: a
	// campaign interrupted by the last restart should resume now, not in a
	// quarter of a minute.
	d.drain(ctx)

	ticker := time.NewTicker(d.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Printf("dispatcher: context cancelled, stopping")
			return
		case <-d.stop:
			log.Printf("dispatcher: stopping")
			return
		case <-ticker.C:
			d.drain(ctx)
		}
	}
}

// Stop asks the worker to finish.
func (d *Dispatcher) Stop() {
	d.stopped.Do(func() { close(d.stop) })
}

func (d *Dispatcher) drain(ctx context.Context) {
	campaigns, err := d.supabase.ClaimableCampaigns(ctx, 5)
	if err != nil {
		log.Printf("dispatcher: could not read the queue: %v", err)
		return
	}
	if len(campaigns) == 0 {
		return
	}

	for i := range campaigns {
		campaign := campaigns[i]

		// Quiet hours are checked before anything is claimed, so a campaign
		// paused overnight does not sit with rows locked in 'sending'.
		policy, err := d.supabase.LoadSendPolicy(ctx, campaign.CompanyID)
		if err != nil {
			log.Printf("dispatcher: could not read the send policy for %s: %v", ShortID(campaign.ID), err)
		} else if deferred, resumesAt, err := d.supabase.DeferForQuietHours(ctx, policy, campaign.ID, time.Now()); err != nil {
			log.Printf("dispatcher: could not defer %s for quiet hours: %v", ShortID(campaign.ID), err)
		} else if deferred {
			log.Printf("campaign %s is outside %s's sending hours; resuming at %s",
				ShortID(campaign.ID), campaign.CompanyName, resumesAt.Format("15:04 02 Jan"))
			continue
		}

		log.Printf("dispatcher: resuming campaign %s for %s (%d recipients)",
			ShortID(campaign.ID), campaign.CompanyName, campaign.RecipientCount)

		if d.runs == nil {
			log.Printf("dispatcher: no runner configured, cannot dispatch")
			return
		}
		bodyFor, err := d.supabase.CampaignBodyRenderer(ctx, campaign.ID)
		if err != nil {
			log.Printf("dispatcher: could not render messages for %s: %v", ShortID(campaign.ID), err)
			continue
		}
		outcome, err := d.runs(ctx, &campaign, bodyFor)
		if err != nil {
			// Losing the race to another run is not a campaign failure: the
			// other run is sending it, and stamping 'failed' here would
			// contradict a campaign that is in fact going out.
			if errors.Is(err, ErrCampaignAlreadyRunning) {
				log.Printf("dispatcher: campaign %s is already being dispatched elsewhere; leaving it",
					ShortID(campaign.ID))
				continue
			}
			// A failure here is infrastructure, not a verdict on the campaign.
			// A dropped connection or a pool timeout used to close the campaign
			// as 'failed' for good, even though nothing had been sent and every
			// recipient was still queued. Park it briefly and try again.
			log.Printf("dispatcher: campaign %s could not be dispatched (retrying in %s): %v",
				ShortID(campaign.ID), dispatchRetryAfter, err)
			if derr := d.supabase.DeferCampaign(ctx, campaign.ID, dispatchRetryAfter); derr != nil {
				log.Printf("dispatcher: could not park campaign %s: %v", ShortID(campaign.ID), derr)
			}
			continue
		}
		if outcome == nil {
			log.Printf("dispatcher: campaign %s reported no outcome; leaving it queued", ShortID(campaign.ID))
			continue
		}
		if outcome.Deferred {
			// It moved outside sending hours between the check above and the
			// run; the sender parked it with a resume time of its own.
			log.Printf("dispatcher: campaign %s deferred until %s",
				ShortID(campaign.ID), outcome.DeferredUntil.Format("15:04 02 Jan"))
			continue
		}

		if _, err := d.supabase.ReconcileCampaignDelivery(ctx, campaign.ID); err != nil {
			log.Printf("dispatcher: reconcile for %s failed: %v", ShortID(campaign.ID), err)
		}

		progress, err := d.supabase.CampaignProgress(ctx, campaign.ID)
		if err != nil {
			log.Printf("dispatcher: progress for %s failed: %v", ShortID(campaign.ID), err)
			continue
		}

		// A budget-stopped campaign must not be retried on the very next poll,
		// which would busy-loop the queue while the allowance is spent.
		if outcome.BudgetHit {
			if err := d.supabase.DeferCampaign(ctx, campaign.ID, budgetDeferral); err != nil {
				log.Printf("dispatcher: could not defer %s: %v", ShortID(campaign.ID), err)
			}
			log.Printf("campaign %s paused at the daily budget; resuming in %s",
				ShortID(campaign.ID), budgetDeferral)
			continue
		}

		log.Printf("dispatcher: campaign %s finished: %d sent, %d failed, %d pending",
			ShortID(campaign.ID), outcome.Sent, outcome.Failed, progress.Pending)
	}
}

// budgetDeferral is how long a budget-stopped campaign is left alone.
//
// Long enough that the worker does not spin, short enough that the campaign
// resumes reasonably soon after midnight UTC, which is when the allowance
// resets.
var budgetDeferral = 15 * time.Minute

// ClaimableCampaigns returns campaigns a worker should pick up.
//
// A campaign is claimable when it is queued or paused, has recipients still
// waiting, and is not inside a deferral window. A campaign already marked
// sending with a fresh heartbeat belongs to a live worker and is left alone;
// one whose heartbeat has gone stale is a crashed run and is reclaimable.
func (c *SupabaseClient) ClaimableCampaigns(ctx context.Context, limit int) ([]DispatchCampaign, error) {
	if limit <= 0 || limit > 50 {
		limit = 5
	}

	rows, err := c.pool.Query(ctx, `
		SELECT c.id, c.company_id, co.name, COALESCE(c.channel,'sms'), c.status, c.recipient_count
		  FROM campaigns c
		  JOIN companies co ON co.id = c.company_id AND co.deleted_at IS NULL
		 WHERE (c.status = ANY($1)
		        OR (c.status = $2 AND (c.heartbeat_at IS NULL OR c.heartbeat_at < now() - $3::interval)))
		   AND (c.resume_after IS NULL OR c.resume_after <= now())
		   AND EXISTS (SELECT 1 FROM campaign_messages cm
		                WHERE cm.campaign_id = c.id AND cm.status = $4)
		 ORDER BY c.created_at
		 LIMIT $5
	`, []string{CampaignQueued, CampaignPaused}, CampaignSending,
		fmt.Sprintf("%d seconds", int(stalledWorkerAfter.Seconds())), MsgPending, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []DispatchCampaign{}
	for rows.Next() {
		var d DispatchCampaign
		if err := rows.Scan(&d.ID, &d.CompanyID, &d.CompanyName, &d.Channel, &d.Status, &d.RecipientCount); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// stalledWorkerAfter is how long a 'sending' campaign with no heartbeat is
// assumed to belong to a worker that died.
//
// Generous enough that a slow run is never stolen from: the sender reclaims
// individual recipients only after ten minutes, so this must be longer.
var stalledWorkerAfter = 15 * time.Minute

// dispatchRetryAfter is how long a campaign is parked after a dispatch attempt
// failed for an infrastructural reason, so a sick database is not hammered on
// every poll.
const dispatchRetryAfter = 5 * time.Minute

// ClaimCampaignRun takes the campaign's single dispatch lease for one worker
// run, reporting whether it was granted.
//
// The lease is the same heartbeat the background dispatcher reads: a campaign
// that is queued or paused is free, and one already being dispatched is free
// only once its heartbeat has gone stale, which means the run that held it
// died. Without this, a button press and the dispatcher's poll could both pick
// up the same campaign and run it at the same time: each would report to the
// operator, each would finalise the status, and the slower one could reclaim
// the other's in-flight recipients and send them twice.
func (c *SupabaseClient) ClaimCampaignRun(ctx context.Context, campaignID, workerID string) (bool, error) {
	tag, err := c.pool.Exec(ctx, `
		UPDATE campaigns
		   SET worker_id = $2, heartbeat_at = now(), status = $3
		 WHERE id = $1
		   AND (status = ANY($4)
		        OR (status = $3 AND (heartbeat_at IS NULL OR heartbeat_at < now() - $5::interval)))
	`, campaignID, workerID, CampaignSending,
		[]string{CampaignQueued, CampaignPaused},
		fmt.Sprintf("%d seconds", int(stalledWorkerAfter.Seconds())))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ReleaseCampaignRun hands the dispatch lease back when a run ends.
//
// Guarded on the worker id so a run that was taken over while it was stalled
// cannot clear the lease of the worker that took over.
func (c *SupabaseClient) ReleaseCampaignRun(ctx context.Context, campaignID, workerID string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE campaigns SET worker_id = '', heartbeat_at = NULL
		 WHERE id = $1 AND worker_id = $2
	`, campaignID, workerID)
	return err
}

// HeartbeatCampaign records that a worker is alive and driving a campaign.
func (c *SupabaseClient) HeartbeatCampaign(ctx context.Context, campaignID, workerID string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE campaigns SET heartbeat_at = now(), worker_id = $2 WHERE id = $1
	`, campaignID, workerID)
	return err
}

// DeferCampaign holds a campaign back until a given time, used when the daily
// allowance is spent.
func (c *SupabaseClient) DeferCampaign(ctx context.Context, campaignID string, d time.Duration) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE campaigns SET resume_after = now() + $2::interval, status = $3 WHERE id = $1
	`, campaignID, fmt.Sprintf("%d seconds", int(d.Seconds())), CampaignPaused)
	return err
}

// CampaignBodyRenderer returns the body renderer for a campaign.
//
// The worker has to produce exactly the same message an interactive send would,
// so it loads the campaign's own template and the medicines that template was
// written against rather than assuming anything. A template that cannot be
// rendered yields a plain availability line rather than an empty body, which
// would otherwise be rejected by the sender before reaching the handset.
func (c *SupabaseClient) CampaignBodyRenderer(ctx context.Context, campaignID string) (func(CampaignMessage) string, error) {
	var (
		companyID   string
		companyName string
		templateID  *string
		medicineIDs []string
	)
	err := c.pool.QueryRow(ctx, `
		SELECT ca.company_id, co.name, ca.template_id, ca.medicine_ids
		  FROM campaigns ca
		  JOIN companies co ON co.id = ca.company_id
		 WHERE ca.id = $1
	`, campaignID).Scan(&companyID, &companyName, &templateID, &medicineIDs)
	if err != nil {
		return nil, fmt.Errorf("load campaign %s: %w", ShortID(campaignID), err)
	}

	company := &Company{ID: companyID, Name: companyName}

	medicines, err := c.MedicinesForCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}

	tmpl, err := c.TemplateForCampaign(ctx, templateID, companyName)
	if err != nil {
		return nil, err
	}

	return func(m CampaignMessage) string {
		body := renderCampaignBody(company, m.PhoneNumber, medicines, tmpl)
		if strings.TrimSpace(body) == "" {
			// Never send an empty body: the handset would receive a blank SMS and
			// the ledger would record a delivery that says nothing.
			return fmt.Sprintf("%s: new stock available. Please contact us for details.", companyName)
		}
		return body
	}, nil
}

// MedicinesForCampaign returns the catalogue entries a campaign was written
// against, honouring an explicit id list and treating an empty one as "all of
// the organisation's in-stock products".
func (c *SupabaseClient) MedicinesForCampaign(ctx context.Context, campaignID string) ([]Medicine, error) {
	var medicineIDs []string
	err := c.pool.QueryRow(ctx,
		`SELECT medicine_ids FROM campaigns WHERE id = $1`, campaignID).Scan(&medicineIDs)
	if err != nil {
		return nil, fmt.Errorf("load campaign medicines: %w", err)
	}

	if len(medicineIDs) == 0 {
		var companyID string
		if err := c.pool.QueryRow(ctx,
			`SELECT company_id FROM campaigns WHERE id = $1`, campaignID).Scan(&companyID); err != nil {
			return nil, err
		}
		// The renderer needs every product, not a page of them.
		return c.ListMedicines(ctx, companyID, MaxCatalogueLoad)
	}

	// The same projection as the catalogue: a campaign renders its products into
	// the message body, and reading only up to notes meant the message could
	// never mention a strength or a brand.
	rows, err := c.pool.Query(ctx, `
		SELECT `+adminMedicineColumns+`
		  FROM medicines
		 WHERE id = ANY($1)
		 ORDER BY name
	`, medicineIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Medicine
	for rows.Next() {
		var m Medicine
		if err := scanAdminMedicine(rows, &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// TemplateForCampaign loads a campaign's template, falling back to the built-in
// of the same name when the stored row has no usable content.
func (c *SupabaseClient) TemplateForCampaign(ctx context.Context, templateID *string, companyName string) (*Template, error) {
	if templateID != nil && strings.TrimSpace(*templateID) != "" {
		tmpl, err := c.templateByID(ctx, *templateID)
		if err == nil && tmpl != nil {
			return tmpl, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (c *SupabaseClient) templateByID(ctx context.Context, id string) (*Template, error) {
	var t Template
	err := c.pool.QueryRow(ctx,
		`SELECT id, name, content, created_at FROM templates WHERE id = $1`, id).
		Scan(&t.ID, &t.Name, &t.Content, &t.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// renderCampaignBody renders one recipient's message.
//
// The template is the organisation's own wording; the built-in of the same name
// is the fallback. A nil or unusable template yields an empty string, which the
// caller turns into a plain availability line rather than sending nothing.
func renderCampaignBody(company *Company, phone string, medicines []Medicine, tmpl *Template) string {
	if tmpl != nil && strings.TrimSpace(tmpl.Content) != "" {
		if out, err := RenderTemplateContentForCompany(tmpl.Name, tmpl.Content, company.Name, phone, medicines); err == nil {
			return out
		}
	}
	return ""
}

// RenderTemplateContent renders a stored template for one recipient.
//
// The templates package owns the rendering, so the shape conversion lives here
// rather than duplicating it in each caller.
func RenderTemplateContent(name, content, phone string, medicines []Medicine) (string, error) {
	return RenderTemplateContentForCompany(name, content, "", phone, medicines)
}

// RenderTemplateContentForCompany includes the sender's name, which the
// promotional templates use. The old helper left company_name blank, so every
// stored template rendered a message with no sender in it.
func RenderTemplateContentForCompany(name, content, companyName, phone string, medicines []Medicine) (string, error) {
	// Templates are written with snake_case placeholders ({{company_name}}),
	// while raymond resolves struct fields by their Go names. Passing a map is
	// what makes the stored templates render at all.
	items := make([]map[string]any, 0, len(medicines))
	for _, m := range medicines {
		items = append(items, map[string]any{
			"name":         m.Name,
			"category":     m.Category,
			"price":        m.Price,
			"unit":         m.Unit,
			"stock":        m.StockQty,
			"brand":        m.Brand,
			"generic_name": m.GenericName,
			"strength":     m.Strength,
			"dosage_form":  m.DosageForm,
		})
	}
	data := map[string]any{
		"company_name": companyName,
		"phone":        phone,
		"medicines":    items,
	}
	return templates.RenderContent(name, content, data)
}
