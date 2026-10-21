package services

import (
	"context"
	"errors"
	"time"
)

// CampaignReport is the ledger view of one campaign. Delivery counts come from
// campaign_messages; replies and lead taps come from customer_events matched to
// the same phone number. Attribution is by recipient, because a lead tap does
// not carry the campaign id (the button is reused across campaigns).
type CampaignReport struct {
	CampaignID  string
	ShortID     string
	CompanyID   string
	CompanyName string
	Status      string
	Channel     string
	CreatedAt   time.Time
	SentAt      *time.Time
	Progress    CampaignProgress
	Events      map[string]int
	Replies     int
	Leads       int
	OptOuts     int
}

// CampaignReport loads one campaign's delivery and engagement counts.
func (c *SupabaseClient) CampaignReport(ctx context.Context, campaignID string) (*CampaignReport, error) {
	var r CampaignReport
	var sentAt *time.Time
	err := c.pool.QueryRow(ctx, `
		SELECT ca.id::text, ca.company_id::text, co.name, ca.status,
		       COALESCE(ca.channel, 'sms'), ca.created_at, ca.sent_at
		  FROM campaigns ca
		  JOIN companies co ON co.id = ca.company_id
		 WHERE ca.id = $1
	`, campaignID).Scan(&r.CampaignID, &r.CompanyID, &r.CompanyName,
		&r.Status, &r.Channel, &r.CreatedAt, &sentAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.SentAt = sentAt
	r.ShortID = ShortID(r.CampaignID)

	progress, err := c.CampaignProgress(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	r.Progress = *progress

	rows, err := c.pool.Query(ctx, `
		SELECT ce.event_type, count(*)
		  FROM customer_events ce
		  JOIN campaigns ca ON ca.id = $1 AND ca.company_id = ce.company_id
		  JOIN campaign_messages cm ON cm.campaign_id = ca.id AND cm.phone_number = ce.phone
		 WHERE ce.created_at >= ca.created_at
		 GROUP BY ce.event_type
	`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	r.Events = map[string]int{}
	for rows.Next() {
		var eventType string
		var n int
		if err := rows.Scan(&eventType, &n); err != nil {
			return nil, err
		}
		r.Events[eventType] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	r.Replies = r.Events[EventReplyReceived]
	r.OptOuts = r.Events[EventConsentWithdrawn]
	for _, eventType := range []string{EventQuoteRequested, EventCallbackRequested, EventInterest} {
		r.Leads += r.Events[eventType]
	}
	return &r, nil
}

// LeadEvent is one contact action worth following up.
type LeadEvent struct {
	ID          int64
	CompanyName string
	Phone       string
	BuyerName   string
	EventType   string
	CampaignID  *string
	CreatedAt   time.Time
}

// RecentLeads lists lead actions across organisations, newest first. Replies
// are included because an answer to a promotion is a lead even when it did not
// arrive through a button.
func (c *SupabaseClient) RecentLeads(ctx context.Context, limit int) ([]LeadEvent, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := c.pool.Query(ctx, `
		SELECT ce.id, co.name, ce.phone, COALESCE(b.name, ''), ce.event_type,
		       ce.campaign_id::text, ce.created_at
		  FROM customer_events ce
		  JOIN companies co ON co.id = ce.company_id
		  LEFT JOIN buyers b ON b.id = ce.buyer_id
		 WHERE ce.event_type IN ($1, $2, $3, $4)
		 ORDER BY ce.created_at DESC
		 LIMIT $5
	`, EventQuoteRequested, EventCallbackRequested, EventInterest,
		EventReplyReceived, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []LeadEvent{}
	for rows.Next() {
		var l LeadEvent
		if err := rows.Scan(&l.ID, &l.CompanyName, &l.Phone, &l.BuyerName,
			&l.EventType, &l.CampaignID, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
