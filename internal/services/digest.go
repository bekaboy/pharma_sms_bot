package services

import (
	"context"
	"encoding/json"
	"time"
)

// Digest is the operator's once-a-day summary. It is built from the same
// tables the individual screens read, so the numbers cannot drift from what a
// tap shows.
type Digest struct {
	Since               time.Time
	StaleImporterCount  int
	StaleImporters      []string
	PendingApprovals    int
	UnlinkedWholesalers int
	NewLeads            int
	OptOuts             int
}

// BuildDigest counts everything that needs attention since the given time.
func (c *SupabaseClient) BuildDigest(ctx context.Context, since time.Time) (*Digest, error) {
	if since.IsZero() {
		since = time.Now().Add(-24 * time.Hour)
	}
	d := &Digest{Since: since}

	// Stale means the importer has not confirmed its catalogue recently. A
	// missing last_verified_at is stale: the column was added later, so every
	// existing importer starts unverified.
	const stale = 30 * 24 * time.Hour
	if err := c.pool.QueryRow(ctx, `
		SELECT count(*)
		  FROM companies
		 WHERE deleted_at IS NULL
		   AND COALESCE(org_type, '') = 'import'
		   AND (last_verified_at IS NULL OR last_verified_at < $1)
	`, time.Now().Add(-stale)).Scan(&d.StaleImporterCount); err != nil {
		return nil, err
	}

	rows, err := c.pool.Query(ctx, `
		SELECT name
		  FROM companies
		 WHERE deleted_at IS NULL
		   AND COALESCE(org_type, '') = 'import'
		   AND (last_verified_at IS NULL OR last_verified_at < $1)
		 ORDER BY last_verified_at NULLS FIRST, name
		 LIMIT 5
	`, time.Now().Add(-stale))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	d.StaleImporters = []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		d.StaleImporters = append(d.StaleImporters, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if err := c.pool.QueryRow(ctx,
		`SELECT count(*) FROM medicines WHERE promotion_status = $1`,
		PromotionSubmitted).Scan(&d.PendingApprovals); err != nil {
		return nil, err
	}

	if err := c.pool.QueryRow(ctx, `
		SELECT count(*) FROM buyers
		 WHERE opt_in = true AND telegram_chat_id IS NULL
	`).Scan(&d.UnlinkedWholesalers); err != nil {
		return nil, err
	}

	if err := c.pool.QueryRow(ctx, `
		SELECT count(*) FROM customer_events
		 WHERE created_at >= $1
		   AND event_type IN ($2, $3, $4, $5)
	`, since, EventQuoteRequested, EventCallbackRequested, EventInterest,
		EventReplyReceived).Scan(&d.NewLeads); err != nil {
		return nil, err
	}

	if err := c.pool.QueryRow(ctx, `
		SELECT count(*) FROM customer_events
		 WHERE created_at >= $1 AND event_type = $2
	`, since, EventConsentWithdrawn).Scan(&d.OptOuts); err != nil {
		return nil, err
	}

	return d, nil
}

// LastDigestAt returns the previous digest time, if one was ever recorded.
func (c *SupabaseClient) LastDigestAt(ctx context.Context) (*time.Time, error) {
	var at *time.Time
	if err := c.pool.QueryRow(ctx,
		`SELECT max(created_at) FROM audit_log WHERE action = 'admin_digest'`).Scan(&at); err != nil {
		return nil, err
	}
	return at, nil
}

// DigestDue reports whether a digest has not been sent yet today (UTC).
func (c *SupabaseClient) DigestDue(ctx context.Context, now time.Time) (bool, error) {
	last, err := c.LastDigestAt(ctx)
	if err != nil {
		return false, err
	}
	if last == nil {
		return true, nil
	}
	y, m, d := now.UTC().Date()
	ly, lm, ld := last.UTC().Date()
	return y != ly || m != lm || d != ld, nil
}

// RecordDigest records that today's digest went out. It is the same audit trail
// the rest of the admin surface uses, and it is what makes "once per day"
// survive a restart.
func (c *SupabaseClient) RecordDigest(ctx context.Context, d *Digest) error {
	details, err := json.Marshal(map[string]any{
		"since":                d.Since.UTC().Format(time.RFC3339),
		"stale_importers":      d.StaleImporterCount,
		"pending_approvals":    d.PendingApprovals,
		"unlinked_wholesalers": d.UnlinkedWholesalers,
		"new_leads":            d.NewLeads,
		"opt_outs":             d.OptOuts,
	})
	if err != nil {
		return err
	}
	_, err = c.pool.Exec(ctx, `
		INSERT INTO audit_log (staff_telegram_id, action, target_table, details)
		VALUES (NULL, 'admin_digest', 'companies', $1)
	`, string(details))
	return err
}
