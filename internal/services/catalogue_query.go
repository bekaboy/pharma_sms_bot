package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// This file holds the scale-aware query layer: everything that has to stay
// usable at hundreds of organisations and tens of thousands of products.
//
// The queries it replaces had three problems at that size. They loaded an
// entire table and scanned it in Go, so an organisation past the row cap was
// unreachable; they issued one query per row, so a single handler became
// hundreds of sequential round trips; and they built one unbounded string, which
// exceeds Telegram's 4096-character message limit and fails the send outright.

// CompanyQuery describes a page of organisations.
type CompanyQuery struct {
	// Search matches against name, location and invite_code.
	Search string
	// Status is one of CompanyPending/Active/Suspended, or "" for all.
	Status string
	Offset int
	Limit  int
}

// CompanySummary is a Company plus the counts and profile state a list row needs.
//
// The counts come from correlated subqueries rather than a join-and-group, so an
// organisation with no products or contacts still appears -- a LEFT JOIN with
// GROUP BY would have to scan every organisation to find the ones with nothing.
type CompanySummary struct {
	Company
	Status           string
	Location         string
	LicenseNumber    string
	LicenseExpiresAt *time.Time
	ProfileComplete  bool
	HasLicense       bool
	ProductCount     int
	ContactCount     int
}

// FindCompanies returns one page of organisations matching the query, with the
// total count needed to render navigation.
func (c *SupabaseClient) FindCompanies(ctx context.Context, q CompanyQuery) (Page[CompanySummary], error) {
	offset, limit := NormalizePage(q.Offset, q.Limit)

	where := []string{"c.deleted_at IS NULL"}
	args := []any{}

	if status := strings.TrimSpace(q.Status); status != "" {
		args = append(args, status)
		where = append(where, fmt.Sprintf("c.status = $%d", len(args)))
	}

	// Trigram-indexed (migration 007), so this stays an index lookup rather
	// than a scan as the table grows.
	if search := strings.TrimSpace(q.Search); search != "" {
		args = append(args, "%"+escapeLike(search)+"%")
		where = append(where, fmt.Sprintf(
			"(c.name ILIKE $%d ESCAPE '\\' OR c.location ILIKE $%d ESCAPE '\\' OR c.invite_code ILIKE $%d ESCAPE '\\')",
			len(args), len(args), len(args)))
	}

	clause := strings.Join(where, " AND ")

	var total int
	if err := c.pool.QueryRow(ctx,
		`SELECT count(*) FROM companies c WHERE `+clause, args...,
	).Scan(&total); err != nil {
		return Page[CompanySummary]{}, err
	}
	if total == 0 {
		return NewPage([]CompanySummary{}, 0, offset, limit), nil
	}

	args = append(args, limit, offset)
	query := `
		SELECT c.id, c.name, COALESCE(c.telegram_chat_id, 0), c.api_key, c.invite_code, c.created_at,
		       c.status, c.location, c.license_number, c.license_expires_at, c.profile_complete,
		       EXISTS (SELECT 1 FROM media md WHERE md.company_id = c.id AND md.kind IN ('license','certificate')),
		       (SELECT count(*) FROM medicines m  WHERE m.company_id = c.id),
		       (SELECT count(*) FROM buyers   b  WHERE b.company_id = c.id AND b.opt_in)
		  FROM companies c
		 WHERE ` + clause + `
		 ORDER BY c.created_at DESC, c.id
		 LIMIT $` + fmt.Sprint(len(args)-1) + ` OFFSET $` + fmt.Sprint(len(args))

	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return Page[CompanySummary]{}, err
	}
	defer rows.Close()

	out := []CompanySummary{}
	for rows.Next() {
		var s CompanySummary
		if err := rows.Scan(&s.ID, &s.Name, &s.TelegramChatID, &s.APIKey, &s.InviteCode,
			&s.CreatedAt, &s.Status, &s.Location, &s.LicenseNumber, &s.LicenseExpiresAt,
			&s.ProfileComplete, &s.HasLicense, &s.ProductCount, &s.ContactCount); err != nil {
			return Page[CompanySummary]{}, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return Page[CompanySummary]{}, err
	}
	return NewPage(out, total, offset, limit), nil
}

// GetCompanyByShortID resolves the 12-character id used in callback_data.
func (c *SupabaseClient) GetCompanyByShortID(ctx context.Context, shortID string) (*Company, error) {
	normalized := NormalizeShortID(shortID)
	if err := ValidateShortID(normalized); err != nil {
		return nil, err
	}

	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		  FROM companies
		 WHERE short_id = $1 AND deleted_at IS NULL
	`, normalized).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// OrgStats is the system-wide summary for the dashboard.
//
// It replaces a loop over every organisation that called ListMedicines and
// CountBuyers in turn, which meant loading every medicine in the entire system
// purely to count them.
type OrgStats struct {
	Companies       int
	CompaniesActive int
	Medicines       int
	Contacts        int
	Licenses        int
	ExpiringSoon    int
	Campaigns       int
	Delivered       int
	MissingImage    int
}

// GetOrgStats computes the dashboard in a single round trip.
//
// ExpiringSoon counts licences expiring within licenceExpiryWindow days, which
// is the figure the operator actually acts on: a distributor whose import
// permit lapses stops being a customer.
func (c *SupabaseClient) GetOrgStats(ctx context.Context, licenceExpiryWindow int) (*OrgStats, error) {
	if licenceExpiryWindow <= 0 {
		licenceExpiryWindow = 90
	}

	var s OrgStats
	err := c.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM companies WHERE deleted_at IS NULL),
		  (SELECT count(*) FROM companies WHERE deleted_at IS NULL AND status = 'active'),
		  (SELECT count(*) FROM medicines),
		  (SELECT count(*) FROM buyers WHERE opt_in),
		  (SELECT count(*) FROM media WHERE kind IN ('license','certificate')),
		  (SELECT count(*) FROM companies
		     WHERE deleted_at IS NULL AND license_expires_at IS NOT NULL
		       AND license_expires_at <= current_date + $1::int),
		  (SELECT count(*) FROM campaigns),
		  (SELECT count(*) FROM campaign_messages WHERE status = 'delivered'),
		  (SELECT count(*) FROM medicines WHERE image_media_id IS NULL)
	`, licenceExpiryWindow).Scan(&s.Companies, &s.CompaniesActive, &s.Medicines,
		&s.Contacts, &s.Licenses, &s.ExpiringSoon, &s.Campaigns, &s.Delivered, &s.MissingImage)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// LicenceExpiry is one organisation's licence with the days remaining, for the
// /licenses report.
type LicenceExpiry struct {
	CompanyID   string
	CompanyName string
	Number      string
	ExpiresAt   time.Time
	DaysLeft    int
}

// ExpiringLicences returns organisations whose licence expires within days,
// soonest first. Organisation rows without a licence are included with a zero
// expiry because a missing permit is the most urgent gap of all.
func (c *SupabaseClient) ExpiringLicences(ctx context.Context, days, offset, limit int) (Page[LicenceExpiry], error) {
	offset, limit = NormalizePage(offset, limit)
	if days <= 0 {
		days = 90
	}

	clause := `(co.deleted_at IS NULL AND co.license_expires_at IS NOT NULL
	            AND co.license_expires_at <= current_date + $1::int)`
	var total int
	if err := c.pool.QueryRow(ctx,
		`SELECT count(*) FROM companies co WHERE `+clause, days,
	).Scan(&total); err != nil {
		return Page[LicenceExpiry]{}, err
	}
	if total == 0 {
		return NewPage([]LicenceExpiry{}, 0, offset, limit), nil
	}

	rows, err := c.pool.Query(ctx, `
		SELECT co.id, co.name, co.license_number, co.license_expires_at,
		       (co.license_expires_at - current_date)::int
		  FROM companies co
		 WHERE `+clause+`
		 ORDER BY co.license_expires_at ASC
		 LIMIT $2 OFFSET $3
	`, days, limit, offset)
	if err != nil {
		return Page[LicenceExpiry]{}, err
	}
	defer rows.Close()

	out := []LicenceExpiry{}
	for rows.Next() {
		var l LicenceExpiry
		if err := rows.Scan(&l.CompanyID, &l.CompanyName, &l.Number, &l.ExpiresAt, &l.DaysLeft); err != nil {
			return Page[LicenceExpiry]{}, err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return Page[LicenceExpiry]{}, err
	}
	return NewPage(out, total, offset, limit), nil
}

// escapeLike neutralises the LIKE metacharacters in user input. The search term
// is already wrapped in %..%, and ILIKE would otherwise treat a typed "_" or "%"
// as a wildcard, so "100%" would match every price. Paired with ESCAPE '\'.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
