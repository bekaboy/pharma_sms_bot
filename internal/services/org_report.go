package services

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"strconv"
	"strings"
	"time"
)

var ErrReportRange = errors.New("invalid report range")

type ReportRange struct {
	Key   string
	Label string
	Days  int
}

var reportRanges = []ReportRange{
	{Key: "7", Label: "Last 7 days", Days: 7},
	{Key: "30", Label: "Last 30 days", Days: 30},
	{Key: "90", Label: "Last 90 days", Days: 90},
	{Key: "all", Label: "All time", Days: 0},
}

func ReportRangeOptions() []ReportRange {
	out := make([]ReportRange, len(reportRanges))
	copy(out, reportRanges)
	return out
}

func ReportRangeByKey(key string) (ReportRange, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	for _, r := range reportRanges {
		if r.Key == key {
			return r, true
		}
	}
	return ReportRange{}, false
}

func (r ReportRange) Since(now time.Time) *time.Time {
	if r.Days <= 0 {
		return nil
	}
	since := now.AddDate(0, 0, -r.Days)
	return &since
}

type OrgReport struct {
	CompanyID    string
	CompanyName  string
	OrgType      string
	Status       string
	Range        ReportRange
	Since        *time.Time
	Leads        int
	Replies      int
	OptOuts      int
	Licences     int
	ChannelPosts int
}

func (c *SupabaseClient) OrgReportFor(ctx context.Context, companyID, rangeKey string, now time.Time) (*OrgReport, error) {
	reportRange, ok := ReportRangeByKey(rangeKey)
	if !ok {
		return nil, ErrReportRange
	}
	since := reportRange.Since(now)

	var r OrgReport
	r.Range = reportRange
	r.Since = since

	err := c.pool.QueryRow(ctx, `
		WITH company AS (
			SELECT co.id, co.name, COALESCE(co.org_type,''), co.status,
			       (SELECT count(*) FROM media m
			         WHERE m.company_id = co.id AND m.kind IN ('license','certificate')) AS licences
			  FROM companies co
			 WHERE co.id = $1 AND co.deleted_at IS NULL
		),
		events AS (
			SELECT count(*) FILTER (WHERE ce.event_type IN ($3,$4,$5)) AS leads,
			       count(*) FILTER (WHERE ce.event_type = $6) AS replies,
			       count(*) FILTER (WHERE ce.event_type = $7) AS optouts
			  FROM customer_events ce
			 WHERE ce.company_id = $1
			   AND ($2::timestamptz IS NULL OR ce.created_at >= $2)
		),
		posts AS (
			SELECT count(*) AS channel_posts
			  FROM channel_posts p
			 WHERE p.company_id = $1
			   AND ($2::timestamptz IS NULL OR p.created_at >= $2)
		)
		SELECT c.id::text, c.name, c.org_type, c.status, c.licences,
		       e.leads, e.replies, e.optouts, p.channel_posts
		  FROM company c
		  CROSS JOIN events e
		  CROSS JOIN posts p
	`, companyID, since,
		EventQuoteRequested, EventCallbackRequested, EventInterest,
		EventReplyReceived, EventConsentWithdrawn,
	).Scan(
		&r.CompanyID, &r.CompanyName, &r.OrgType, &r.Status, &r.Licences,
		&r.Leads, &r.Replies, &r.OptOuts, &r.ChannelPosts,
	)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func OrgReportCSV(r *OrgReport) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil organisation report")
	}
	since := ""
	if r.Since != nil {
		since = r.Since.UTC().Format("2006-01-02")
	}
	rows := [][]string{
		{
			"organisation", "status", "org_type", "range", "since",
			"leads", "replies", "opt_outs", "licence_documents", "channel_posts",
		},
		{
			r.CompanyName, r.Status, OrgTypeLabel(r.OrgType), r.Range.Label, since,
			strconv.Itoa(r.Leads), strconv.Itoa(r.Replies), strconv.Itoa(r.OptOuts),
			strconv.Itoa(r.Licences), strconv.Itoa(r.ChannelPosts),
		},
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.WriteAll(rows); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
