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
	Campaigns    int
	Progress     CampaignProgress
	Leads        int
	Replies      int
	OptOuts      int
	Licences     int
	ChannelPosts int
}

func (r *OrgReport) OtherDeliveries() int {
	if r == nil {
		return 0
	}
	other := r.Progress.Total -
		(r.Progress.Pending + r.Progress.Sent + r.Progress.Delivered +
			r.Progress.Failed + r.Progress.Unknown)
	if other < 0 {
		return 0
	}
	return other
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
		camp AS (
			SELECT count(*) AS campaigns
			  FROM campaigns ca
			 WHERE ca.company_id = $1
			   AND ($2::timestamptz IS NULL OR ca.created_at >= $2)
		),
		delivery AS (
			SELECT count(*) AS total,
			       count(*) FILTER (WHERE cm.status = $3) AS pending,
			       count(*) FILTER (WHERE cm.status = $4) AS sent,
			       count(*) FILTER (WHERE cm.status = $5) AS delivered,
			       count(*) FILTER (WHERE cm.status = $6) AS failed,
			       count(*) FILTER (WHERE cm.status = $7) AS unknown
			  FROM campaign_messages cm
			  JOIN campaigns ca ON ca.id = cm.campaign_id
			 WHERE ca.company_id = $1
			   AND ($2::timestamptz IS NULL OR cm.created_at >= $2)
		),
		events AS (
			SELECT count(*) FILTER (WHERE ce.event_type IN ($8,$9,$10)) AS leads,
			       count(*) FILTER (WHERE ce.event_type = $11) AS replies,
			       count(*) FILTER (WHERE ce.event_type = $12) AS optouts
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
		       camp.campaigns, d.total, d.pending, d.sent, d.delivered, d.failed, d.unknown,
		       e.leads, e.replies, e.optouts, p.channel_posts
		  FROM company c
		  CROSS JOIN camp
		  CROSS JOIN delivery d
		  CROSS JOIN events e
		  CROSS JOIN posts p
	`, companyID, since,
		MsgPending, MsgSent, MsgDelivered, MsgFailed, MsgUnknown,
		EventQuoteRequested, EventCallbackRequested, EventInterest,
		EventReplyReceived, EventConsentWithdrawn,
	).Scan(
		&r.CompanyID, &r.CompanyName, &r.OrgType, &r.Status, &r.Licences,
		&r.Campaigns,
		&r.Progress.Total, &r.Progress.Pending, &r.Progress.Sent,
		&r.Progress.Delivered, &r.Progress.Failed, &r.Progress.Unknown,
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
			"organisation", "status", "org_type", "range", "since", "campaigns",
			"recipients", "queued", "sent", "delivered", "failed", "unknown",
			"other_statuses", "leads", "replies", "opt_outs",
			"licence_documents", "channel_posts",
		},
		{
			r.CompanyName, r.Status, OrgTypeLabel(r.OrgType), r.Range.Label, since,
			strconv.Itoa(r.Campaigns), strconv.Itoa(r.Progress.Total),
			strconv.Itoa(r.Progress.Pending), strconv.Itoa(r.Progress.Sent),
			strconv.Itoa(r.Progress.Delivered), strconv.Itoa(r.Progress.Failed),
			strconv.Itoa(r.Progress.Unknown), strconv.Itoa(r.OtherDeliveries()),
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
