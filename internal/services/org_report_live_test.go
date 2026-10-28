package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestOrgReportCountsActivity(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-org-report")
	suffix := time.Now().UnixNano()

	for _, eventType := range []string{EventQuoteRequested, EventReplyReceived, EventConsentWithdrawn} {
		if _, err := c.RecordCustomerEvent(ctx, CustomerEvent{
			CompanyID: companyID, Phone: "+251900000000", EventType: eventType,
		}); err != nil {
			t.Fatalf("event %s: %v", eventType, err)
		}
	}

	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO media (company_id, owner_type, owner_id, kind, file_name, object_key, mime_type, uploaded_by)
		VALUES ($1, 'company', $1, 'license', 'licence.pdf', $2, 'application/pdf', 0)
	`, companyID, fmt.Sprintf("test/licence-%d.pdf", suffix)); err != nil {
		t.Fatalf("licence media: %v", err)
	}

	var channelID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO telegram_channels (company_id, chat_id, title)
		VALUES ($1, $2, 'Test channel') RETURNING id
	`, companyID, -1000000000000-(suffix%1000000000)).Scan(&channelID); err != nil {
		t.Fatalf("channel: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO channel_posts (channel_id, company_id, body, posted_at)
		VALUES ($1, $2, 'hello', now())
	`, channelID, companyID); err != nil {
		t.Fatalf("channel post: %v", err)
	}

	report, err := c.OrgReportFor(ctx, companyID, "7", time.Now())
	if err != nil {
		t.Fatalf("org report: %v", err)
	}
	if report.Leads != 1 || report.Replies != 1 || report.OptOuts != 1 {
		t.Fatalf("engagement leads=%d replies=%d optouts=%d", report.Leads, report.Replies, report.OptOuts)
	}
	if report.Licences != 1 || report.ChannelPosts != 1 {
		t.Fatalf("activity licences=%d posts=%d", report.Licences, report.ChannelPosts)
	}
	if _, err := c.OrgReportFor(ctx, companyID, "12", time.Now()); !errors.Is(err, ErrReportRange) {
		t.Fatalf("invalid range error = %v", err)
	}
}
