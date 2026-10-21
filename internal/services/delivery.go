package services

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Delivery status values for campaign_messages. They mirror the states the
// httpSMS messages table reports so reconciliation is a direct comparison.
const (
	MsgPending = "queued"
	// MsgSending is the claim state: a worker has taken the row and is
	// delivering it. It distinguishes "nobody has tried yet" from "someone is
	// on it right now", which is what makes a restart recoverable instead of
	// silently stranding the row.
	MsgSending   = "sending"
	MsgSent      = "sent"
	MsgDelivered = "delivered"
	MsgFailed    = "failed"
	MsgUnknown   = "unknown"
)

// CampaignMessage is one recipient's delivery record within a campaign.
type CampaignMessage struct {
	ID                string
	CampaignID        string
	BuyerID           string
	PhoneNumber       string
	Status            string
	Attempts          int
	ProviderMessageID string
	Error             string
	CreatedAt         time.Time
	SentAt            *time.Time
	DeliveredAt       *time.Time
}

// CampaignProgress summarises a campaign's delivery outcomes.
type CampaignProgress struct {
	Total     int
	Pending   int
	Sent      int
	Delivered int
	Failed    int
	Unknown   int
}

// EnqueueCampaignRecipients records every opt-in recipient of a company against
// a campaign so delivery can be tracked per number. It returns how many rows
// were queued. Each (campaign, phone) is inserted at most once, making this
// safe to re-run if a campaign is retried.
func (c *SupabaseClient) EnqueueCampaignRecipients(ctx context.Context, campaignID, companyID string) (int, error) {
	tag, err := c.pool.Exec(ctx, `
		INSERT INTO campaign_messages (campaign_id, buyer_id, phone_number, status)
		SELECT $1, b.id, b.phone_number, $2
		  FROM buyers b
		 WHERE b.company_id = $3
		   AND b.opt_in = true
		ON CONFLICT (campaign_id, phone_number) DO NOTHING
	`, campaignID, MsgPending, companyID)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// RecordSendAttempt stores the httpSMS message id for a queued recipient and
// advances its status. It is called once per recipient right after the API
// accepts the message.
func (c *SupabaseClient) RecordSendAttempt(ctx context.Context, campaignID, phone, providerMessageID, status, errMsg string) error {
	// Treat an accepted API response as 'sent'; the reconciler will later
	// upgrade it to 'delivered' or 'failed' from the messages table.
	if status == "" {
		status = MsgSent
	}
	_, err := c.pool.Exec(ctx, `
		UPDATE campaign_messages
		   SET status = $3,
		       provider_message_id = $4,
		       error = NULLIF($5, ''),
		       attempts = attempts + 1,
		       sent_at = COALESCE(sent_at, now())
		 WHERE campaign_id = $1 AND phone_number = $2
	`, campaignID, phone, status, providerMessageID, errMsg)
	return err
}

// MarkSendFailed records a failed send attempt for a recipient.
func (c *SupabaseClient) MarkSendFailed(ctx context.Context, campaignID, phone, reason string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE campaign_messages
		   SET status = $3, error = $4, attempts = attempts + 1
		 WHERE campaign_id = $1 AND phone_number = $2
	`, campaignID, phone, MsgFailed, reason)
	return err
}

// MarkSendUnknown closes a recipient whose delivery outcome cannot be
// determined: the request to the API failed in a way that may still have been
// accepted (a timeout, a dropped connection, a 5xx from the proxy in front of
// the API).
//
// It is deliberately not 'failed'. Retrying such a row is what sends a
// recipient the same SMS twice, and the operator pays for both; recording a
// plain failure would also be a lie, because the message may well be on its
// way. The row keeps no provider_message_id, so reconciliation against the
// httpSMS message log leaves it alone and a human decides what to do with it.
func (c *SupabaseClient) MarkSendUnknown(ctx context.Context, campaignID, phone, reason string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE campaign_messages
		   SET status = $3, error = $4, attempts = attempts + 1
		 WHERE campaign_id = $1 AND phone_number = $2
	`, campaignID, phone, MsgUnknown, reason)
	return err
}

// ReconcileCampaignDelivery joins the campaign ledger against the httpSMS
// messages table (same database) and moves each recipient to its true delivery
// state. It returns the number of rows whose status changed.
//
// Only rows the API has accepted (provider_message_id present) are reconciled;
// still-pending rows are left alone so the sender can pick them up on a retry.
func (c *SupabaseClient) ReconcileCampaignDelivery(ctx context.Context, campaignID string) (int, error) {
	// A message the API has accepted but that carries no timestamps yet is
	// still in httpSMS's send queue; from the campaign's point of view it is
	// 'sent' (in flight), awaiting a delivery report — not 'unknown'.
	tag, err := c.pool.Exec(ctx, `
		UPDATE campaign_messages cm
		   SET status = CASE
		                    WHEN m.delivered_at IS NOT NULL THEN $2
		                    WHEN m.failed_at IS NOT NULL    THEN $3
		                    ELSE $4
		                END,
		       delivered_at = m.delivered_at,
		       error = CASE WHEN m.failed_at IS NOT NULL THEN m.failure_reason ELSE cm.error END
		  FROM messages m
		 WHERE cm.campaign_id = $1
		   AND cm.provider_message_id = m.id::text
		   AND cm.status IS DISTINCT FROM CASE
		                    WHEN m.delivered_at IS NOT NULL THEN $2
		                    WHEN m.failed_at IS NOT NULL    THEN $3
		                    ELSE $4
		                END
	`, campaignID, MsgDelivered, MsgFailed, MsgSent)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// CampaignProgress counts delivery outcomes for a campaign.
func (c *SupabaseClient) CampaignProgress(ctx context.Context, campaignID string) (*CampaignProgress, error) {
	var p CampaignProgress
	err := c.pool.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = $2),
			COUNT(*) FILTER (WHERE status = $3),
			COUNT(*) FILTER (WHERE status = $4),
			COUNT(*) FILTER (WHERE status = $5),
			COUNT(*) FILTER (WHERE status = $6)
		FROM campaign_messages
		WHERE campaign_id = $1
	`, campaignID, MsgPending, MsgSent, MsgDelivered, MsgFailed, MsgUnknown).
		Scan(&p.Total, &p.Pending, &p.Sent, &p.Delivered, &p.Failed, &p.Unknown)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// SetCampaignStatus updates a campaign's lifecycle status.
func (c *SupabaseClient) SetCampaignStatus(ctx context.Context, campaignID, status string) error {
	_, err := c.pool.Exec(ctx, `UPDATE campaigns SET status = $2 WHERE id = $1`, campaignID, status)
	return err
}

// FinaliseCampaign stamps sent_at once the sender has dispatched every queued
// recipient and rolls the campaign status to the supplied value.
func (c *SupabaseClient) FinaliseCampaign(ctx context.Context, campaignID, status string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE campaigns SET status = $2, sent_at = COALESCE(sent_at, now()) WHERE id = $1
	`, campaignID, status)
	return err
}

// FormatProgress renders a one-line human summary of campaign progress.
//
// Unknown outcomes get their own field rather than being folded into failures:
// "the API may or may not have accepted this message" is a call the operator
// has to make, and hiding it inside a failed count would not tell them to.
func (p *CampaignProgress) FormatProgress() string {
	if p.Total == 0 {
		return "no recipients queued"
	}
	line := fmt.Sprintf("%d/%d delivered · %d sent · %d failed · %d pending",
		p.Delivered, p.Total, p.Sent, p.Failed, p.Pending)
	if p.Unknown > 0 {
		line += fmt.Sprintf(" · %d unknown", p.Unknown)
	}
	return line
}

// CampaignQueued marks a campaign whose recipients are staged but not yet
// dispatched.
const CampaignQueued = "queued"

// FindResumableCampaign returns an organisation's campaign that can still be
// dispatched, or nil.
//
// A campaign left queued or paused by an interrupted or budget-stopped run is
// resumable: its ledger already holds the recipients, so re-dispatching it
// continues where it stopped. Creating a new campaign instead would re-stage
// every recipient from scratch and re-send to everyone, which is what /broadcast
// used to do on every invocation.
func (c *SupabaseClient) FindResumableCampaign(ctx context.Context, companyID string) (*Campaign, error) {
	var camp Campaign
	err := c.pool.QueryRow(ctx, `
		SELECT id, company_id, template_id, medicine_ids, recipient_count, status, sent_at, created_at
		  FROM campaigns
		 WHERE company_id = $1
		   AND status = ANY($2)
		 ORDER BY created_at DESC
		 LIMIT 1
	`, companyID, []string{CampaignQueued, CampaignPaused, CampaignSending}).
		Scan(&camp.ID, &camp.CompanyID, &camp.TemplateID, &camp.MedicineIDs,
			&camp.RecipientCount, &camp.Status, &camp.SentAt, &camp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &camp, nil
}

// HasPendingRecipients reports whether a campaign still has queued work.
func (c *SupabaseClient) HasPendingRecipients(ctx context.Context, campaignID string) (bool, error) {
	var n int
	err := c.pool.QueryRow(ctx, `
		SELECT count(*) FROM campaign_messages WHERE campaign_id = $1 AND status = $2
	`, campaignID, MsgPending).Scan(&n)
	return n > 0, err
}

// StagedRecipientsFor returns a campaign's currently-queued recipients, which
// is the set a frequency cap and a dry run both operate on.
func (c *SupabaseClient) StagedRecipientsFor(ctx context.Context, campaignID string) ([]CampaignMessage, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, campaign_id, COALESCE(buyer_id::text,''), phone_number, status,
		       attempts, created_at
		  FROM campaign_messages
		 WHERE campaign_id = $1 AND status = $2
		 ORDER BY created_at
	`, campaignID, MsgPending)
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

// EnqueueCampaignRecipientsForBuyers queues an explicit audience. The composer
// segments by region, tier or company, so it cannot use the "every opted-in
// contact" query: staging all of them would silently widen the campaign.
func (c *SupabaseClient) EnqueueCampaignRecipientsForBuyers(ctx context.Context, campaignID, companyID string, buyerIDs []string) (int, error) {
	if len(buyerIDs) == 0 {
		return 0, nil
	}
	tag, err := c.pool.Exec(ctx, `
		INSERT INTO campaign_messages (campaign_id, buyer_id, phone_number, status)
		SELECT $1, b.id, b.phone_number, $2
		  FROM buyers b
		 WHERE b.company_id = $3
		   AND b.id::text = ANY($4::text[])
		   AND b.opt_in = true
		ON CONFLICT (campaign_id, phone_number) DO NOTHING
	`, campaignID, MsgPending, companyID, buyerIDs)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// SetCampaignChannel stores the delivery route before the first send.
func (c *SupabaseClient) SetCampaignChannel(ctx context.Context, campaignID, channel string) error {
	if _, err := NormaliseChannel(channel); err != nil {
		return err
	}
	_, err := c.pool.Exec(ctx,
		`UPDATE campaigns SET channel = $2 WHERE id = $1`, campaignID, channel)
	return err
}
