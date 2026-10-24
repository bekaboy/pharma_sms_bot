package services

import (
	"bytes"
	"encoding/csv"
	"testing"
	"time"
)

func TestReportRangeOptionsAndSince(t *testing.T) {
	now := time.Date(2026, time.October, 25, 12, 0, 0, 0, time.UTC)
	seven, ok := ReportRangeByKey("7")
	if !ok || seven.Label != "Last 7 days" || seven.Days != 7 {
		t.Fatalf("7-day range = %+v, %v", seven, ok)
	}
	since := seven.Since(now)
	if since == nil || !since.Equal(now.AddDate(0, 0, -7)) {
		t.Fatalf("7-day since = %v", since)
	}
	all, ok := ReportRangeByKey("all")
	if !ok || all.Since(now) != nil {
		t.Fatalf("all-time range = %+v, %v", all, ok)
	}
	if _, ok := ReportRangeByKey("12"); ok {
		t.Fatal("an unsupported range was accepted")
	}
}

func TestOrgReportOtherDeliveries(t *testing.T) {
	r := &OrgReport{Progress: CampaignProgress{
		Total: 10, Pending: 2, Sent: 3, Delivered: 4, Failed: 1, Unknown: 0,
	}}
	if got := r.OtherDeliveries(); got != 0 {
		t.Errorf("other deliveries = %d, want 0", got)
	}
	r.Progress.Total = 12
	if got := r.OtherDeliveries(); got != 2 {
		t.Errorf("other deliveries = %d, want 2", got)
	}
}

func TestOrgReportCSV(t *testing.T) {
	since := time.Date(2026, time.October, 18, 0, 0, 0, 0, time.UTC)
	r := &OrgReport{
		CompanyName: "Acme, Inc.",
		OrgType:     OrgTypeDistributor,
		Status:      "active",
		Range:       ReportRange{Key: "7", Label: "Last 7 days", Days: 7},
		Since:       &since,
		Campaigns:   2,
		Progress: CampaignProgress{
			Total: 10, Pending: 1, Sent: 2, Delivered: 6, Failed: 1, Unknown: 0,
		},
		Leads: 3, Replies: 2, OptOuts: 1, Licences: 1, ChannelPosts: 4,
	}
	data, err := OrgReportCSV(r)
	if err != nil {
		t.Fatalf("OrgReportCSV: %v", err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("CSV has %d rows, want 2", len(rows))
	}
	if got := rows[1][0]; got != "Acme, Inc." {
		t.Errorf("organisation = %q", got)
	}
	if got := rows[1][3]; got != "Last 7 days" {
		t.Errorf("range = %q", got)
	}
	if got := rows[1][4]; got != "2026-10-18" {
		t.Errorf("since = %q", got)
	}
	if got := rows[1][12]; got != "0" {
		t.Errorf("other statuses = %q", got)
	}
}
