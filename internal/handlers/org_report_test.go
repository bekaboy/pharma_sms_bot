package handlers

import (
	"strings"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestOrgReportTextIncludesDeliveryEngagementAndRevenueNote(t *testing.T) {
	since := time.Date(2026, time.October, 18, 0, 0, 0, 0, time.UTC)
	r := &services.OrgReport{
		CompanyName: "Adulis Pharma",
		OrgType:     services.OrgTypeDistributor,
		Status:      "active",
		Range:       services.ReportRange{Key: "7", Label: "Last 7 days", Days: 7},
		Since:       &since,
		Campaigns:   2,
		Progress: services.CampaignProgress{
			Total: 10, Pending: 1, Sent: 2, Delivered: 6, Failed: 1, Unknown: 0,
		},
		Leads: 3, Replies: 2, OptOuts: 1, Licences: 1, ChannelPosts: 4,
	}
	text := orgReportText(r)
	for _, want := range []string{
		"Adulis Pharma", "Last 7 days", "18 Oct 2026",
		"Campaigns: 2", "Recipients: 10", "Delivered: 6",
		"Leads: 3", "Replies: 2", "Opt-outs: 1",
		"Licence documents: 1", "Channel posts: 4",
		"Revenue is not available",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("report text is missing %q:\n%s", want, text)
		}
	}
}

func TestOrgReportMarkupHasCSVAndRangeButtons(t *testing.T) {
	markup := orgReportMarkup("abc123def456", "7")
	want := map[string]bool{
		"rep:csv:abc123def456:7": false,
		"rep:r:abc123def456":     false,
		"rep:orgs:0":             false,
		"rep:campaigns":          false,
		dashHome:                 false,
	}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if _, ok := want[button.Data]; ok {
				want[button.Data] = true
			}
		}
	}
	for data, present := range want {
		if !present {
			t.Errorf("report markup is missing a button for %q", data)
		}
	}
}
