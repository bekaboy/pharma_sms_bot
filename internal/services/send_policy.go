package services

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// Per-organisation sending policy: how often a contact may be messaged, and
// when.
//
// The schema for this arrived in migration 012 and was never enforced, which
// left two real problems. A contact could be texted by consecutive campaigns as
// often as the operator liked -- the fastest way to get a sender number
// blocked, and a direct route to burning the daily allowance. And nothing
// stopped a campaign running at three in the morning, when a pharmacy owner is
// asleep and the message is the first thing that makes them distrust you.

// SendPolicy is an organisation's sending rules.
type SendPolicy struct {
	CompanyID string
	// MaxPerWeek caps how many campaigns a single contact may receive in a
	// rolling week. Zero means no cap.
	MaxPerWeek int
	// QuietStart and QuietEnd are local hours outside which nothing is sent.
	// QuietEnd greater than QuietStart is a window (09:00-21:00). An end that
	// is not greater than the start is treated as "no quiet hours", because a
	// window wrapping midnight is ambiguous and guessing would silently block
	// every send.
	QuietStart int
	QuietEnd   int
	Timezone   string
}

// DefaultSendPolicy is used when an organisation has no policy row.
func DefaultSendPolicy(companyID string) *SendPolicy {
	return &SendPolicy{
		CompanyID: companyID,
		// No cap and no quiet window until the operator sets one: silently
		// imposing a policy would stop their sends for reasons they did not
		// choose and could not see.
		MaxPerWeek: 0,
		QuietStart: 0,
		QuietEnd:   0,
		Timezone:   "Africa/Addis_Ababa",
	}
}

// LoadSendPolicy returns an organisation's policy, or the default.
func (c *SupabaseClient) LoadSendPolicy(ctx context.Context, companyID string) (*SendPolicy, error) {
	var p SendPolicy
	p.CompanyID = companyID
	p.Timezone = "Africa/Addis_Ababa"

	err := c.pool.QueryRow(ctx, `
		SELECT COALESCE(max_per_week, 0), COALESCE(quiet_start, 0), COALESCE(quiet_end, 0),
		       COALESCE(timezone, 'Africa/Addis_Ababa')
		  FROM send_policy WHERE company_id = $1
	`, companyID).Scan(&p.MaxPerWeek, &p.QuietStart, &p.QuietEnd, &p.Timezone)
	if err != nil {
		// A missing policy row is the default, not a failure.
		return DefaultSendPolicy(companyID), nil
	}
	return &p, nil
}

// SetSendPolicy stores an organisation's policy.
func (c *SupabaseClient) SetSendPolicy(ctx context.Context, p *SendPolicy) error {
	if p.Timezone == "" {
		p.Timezone = "Africa/Addis_Ababa"
	}
	if p.QuietStart < 0 || p.QuietStart > 24 || p.QuietEnd < 0 || p.QuietEnd > 24 {
		return fmt.Errorf("quiet hours must be between 0 and 24")
	}
	if p.MaxPerWeek < 0 {
		return fmt.Errorf("the weekly cap must not be negative")
	}

	_, err := c.pool.Exec(ctx, `
		INSERT INTO send_policy (company_id, max_per_week, quiet_start, quiet_end, timezone, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (company_id) DO UPDATE
		   SET max_per_week = EXCLUDED.max_per_week,
		       quiet_start = EXCLUDED.quiet_start,
		       quiet_end = EXCLUDED.quiet_end,
		       timezone = EXCLUDED.timezone,
		       updated_at = now()
	`, p.CompanyID, p.MaxPerWeek, p.QuietStart, p.QuietEnd, p.Timezone)
	return err
}

// LocalHour returns the hour of day in the organisation's timezone.
func (p *SendPolicy) LocalHour(at time.Time) (int, error) {
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		// An unknown timezone falls back to UTC rather than dropping the send:
		// an hour out is a much smaller problem than a campaign that never runs.
		return at.UTC().Hour(), nil
	}
	return at.In(loc).Hour(), nil
}

// WithinQuietHours reports whether sending is allowed at the given moment.
//
// The end hour is treated as the start of the allowed window, so a 09-21 policy
// sends between 09:00 and 20:59 and pauses for the remaining hour. A policy
// whose end is not after its start is treated as no quiet window, because a
// window wrapping midnight cannot be expressed by two hour fields and guessing
// would block every send.
func (p *SendPolicy) WithinQuietHours(at time.Time) (bool, error) {
	if p.QuietStart == 0 && p.QuietEnd == 0 {
		return true, nil
	}
	if p.QuietEnd <= p.QuietStart {
		return true, nil
	}

	hour, err := p.LocalHour(at)
	if err != nil {
		return true, nil
	}
	return hour >= p.QuietStart && hour < p.QuietEnd, nil
}

// QuietWindow describes when sending resumes, for the operator's report.
func (p *SendPolicy) QuietWindow(now time.Time) (resumesAt time.Time, active bool) {
	if p.QuietStart == 0 && p.QuietEnd == 0 {
		return time.Time{}, false
	}
	if p.QuietEnd <= p.QuietStart {
		return time.Time{}, false
	}

	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		loc = time.UTC
	}
	local := now.In(loc)

	if local.Hour() >= p.QuietStart && local.Hour() < p.QuietEnd {
		return time.Time{}, false
	}

	// Build the next start-of-window in local terms, then convert back so the
	// caller gets an absolute moment regardless of timezone or DST.
	resume := time.Date(local.Year(), local.Month(), local.Day(), p.QuietStart, 0, 0, 0, loc)
	if !resume.After(local) {
		resume = resume.AddDate(0, 0, 1)
	}
	return resume, true
}

// PolicyDecision is why a contact was or was not allowed into a campaign.
type PolicyDecision struct {
	Allowed bool
	Reason  string
}

// EvaluateContact checks the frequency cap for one contact.
//
// The count is of distinct campaign_messages rows in the window, which is what
// "how many times have we messaged them" actually means: one row per recipient
// per campaign, so a campaign that is retried does not inflate the count.
func (c *SupabaseClient) EvaluateContact(ctx context.Context, policy *SendPolicy, buyerID, campaignID string, now time.Time) (PolicyDecision, error) {
	if policy == nil || policy.MaxPerWeek <= 0 {
		return PolicyDecision{Allowed: true}, nil
	}
	if buyerID == "" {
		// A recipient with no buyer row has no history to count, so there is
		// nothing to suppress it on.
		return PolicyDecision{Allowed: true}, nil
	}

	var sent int
	err := c.pool.QueryRow(ctx, `
		SELECT count(DISTINCT campaign_id)
		  FROM campaign_messages
		 WHERE buyer_id = $1
		   AND created_at >= $2
		   AND ($3::uuid IS NULL OR campaign_id <> $3::uuid)
	`, buyerID, now.AddDate(0, 0, -7), nullableUUID(campaignID)).Scan(&sent)
	if err != nil {
		// A cap that cannot be evaluated must not silently stop sending, or a
		// database hiccup would pause every campaign.
		return PolicyDecision{Allowed: true}, nil
	}

	if sent >= policy.MaxPerWeek {
		return PolicyDecision{
			Allowed: false,
			Reason: fmt.Sprintf("already messaged %d time(s) in the last 7 days (cap %d)",
				sent, policy.MaxPerWeek),
		}, nil
	}
	return PolicyDecision{Allowed: true}, nil
}

func nullableUUID(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// Suppression is one reason a recipient was held back, with a count.
type Suppression struct {
	Reason string
	Count  int
}

// StagedRecipients is the outcome of applying the policy to a recipient list.
type StagedRecipients struct {
	Eligible   []CampaignMessage
	Suppressed []Suppression
}

// TotalSuppressed is how many recipients were held back.
func (s StagedRecipients) TotalSuppressed() int {
	total := 0
	for _, x := range s.Suppressed {
		total += x.Count
	}
	return total
}

// ApplySendPolicy filters candidates through the frequency cap, grouped by
// reason so the operator can see why contacts were held back.
//
// Quiet hours are deliberately not applied here. They are a property of the
// moment a send happens, not of a recipient, and applying them at staging time
// would stage nothing at nine in the evening and then have nothing to send in
// the morning.
func (c *SupabaseClient) ApplySendPolicy(ctx context.Context, policy *SendPolicy, campaignID string, candidates []CampaignMessage, now time.Time) (StagedRecipients, error) {
	out := StagedRecipients{}
	counts := map[string]int{}

	if policy == nil || policy.MaxPerWeek <= 0 {
		out.Eligible = candidates
		return out, nil
	}

	// One pass per distinct buyer rather than one per recipient: a campaign of
	// five thousand recipients is often a few hundred contacts, and a query per
	// recipient would be five hundred round trips.
	byBuyer := map[string][]CampaignMessage{}
	for _, cand := range candidates {
		byBuyer[cand.BuyerID] = append(byBuyer[cand.BuyerID], cand)
	}

	for buyerID, group := range byBuyer {
		decision, err := c.EvaluateContact(ctx, policy, buyerID, campaignID, now)
		if err != nil {
			return out, err
		}
		if decision.Allowed {
			out.Eligible = append(out.Eligible, group...)
			continue
		}
		counts[decision.Reason] += len(group)
	}

	// A stable order keeps the report readable between runs.
	reasons := make([]string, 0, len(counts))
	for reason := range counts {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	for _, reason := range reasons {
		out.Suppressed = append(out.Suppressed, Suppression{Reason: reason, Count: counts[reason]})
	}
	return out, nil
}
