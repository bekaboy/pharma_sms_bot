package services

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// The report's counts must equal the ledger rows, not an approximation from
// recipient_count. This stages one campaign with every delivery outcome and
// timeline events from its audience.
func TestCampaignReportMatchesLedger(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-report")
	suffix := time.Now().UnixNano()

	phones := []string{}
	for i := 0; i < 4; i++ {
		phones = append(phones, fmt.Sprintf("+25196%07d", (suffix+int64(i))%10000000))
	}
	tmpl, err := c.EnsurePromotionTemplate(ctx)
	if err != nil || tmpl == nil {
		t.Fatalf("template: %v", err)
	}
	camp := &Campaign{
		CompanyID:      companyID,
		TemplateID:     tmpl.ID,
		MedicineIDs:    []string{},
		RecipientCount: len(phones),
		Status:         CampaignCompleted,
	}
	if err := c.CreateCampaign(ctx, companyID, camp); err != nil {
		t.Fatalf("campaign: %v", err)
	}
	for i, status := range []string{MsgDelivered, MsgFailed, MsgUnknown, MsgPending} {
		if _, err := c.Pool().Exec(ctx, `
			INSERT INTO campaign_messages (campaign_id, phone_number, status)
			VALUES ($1, $2, $3)
		`, camp.ID, phones[i], status); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
	}

	events := []struct{ phone, eventType string }{
		{phones[0], EventReplyReceived},
		{phones[1], EventQuoteRequested},
		{phones[2], EventConsentWithdrawn},
		{"+251900000000", EventCallbackRequested}, // not in the audience
	}
	for _, e := range events {
		if _, err := c.RecordCustomerEvent(ctx, CustomerEvent{
			CompanyID: companyID, Phone: e.phone, EventType: e.eventType,
		}); err != nil {
			t.Fatalf("event %s: %v", e.eventType, err)
		}
	}

	report, err := c.CampaignReport(ctx, camp.ID)
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if report.Progress.Total != 4 || report.Progress.Delivered != 1 ||
		report.Progress.Failed != 1 || report.Progress.Unknown != 1 ||
		report.Progress.Pending != 1 {
		t.Fatalf("progress = %+v", report.Progress)
	}
	if report.Replies != 1 || report.Leads != 1 || report.OptOuts != 1 {
		t.Fatalf("engagement replies=%d leads=%d optouts=%d events=%v",
			report.Replies, report.Leads, report.OptOuts, report.Events)
	}
	if report.Events[EventCallbackRequested] != 0 {
		t.Fatalf("event from a non-recipient was attributed: %v", report.Events)
	}

	leads, err := c.RecentLeads(ctx, 50)
	if err != nil {
		t.Fatalf("recent leads: %v", err)
	}
	found := map[string]bool{}
	for _, l := range leads {
		if l.Phone == phones[1] || l.Phone == phones[2] {
			found[l.EventType] = true
		}
	}
	if !found[EventQuoteRequested] {
		t.Fatalf("recent leads missing the quote fixture: %v", found)
	}
}
