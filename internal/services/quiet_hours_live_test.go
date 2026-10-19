package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// A campaign dispatched outside the organisation's sending hours must park
// itself, whoever started it.
//
// Quiet hours were enforced only by the background dispatcher, so a campaign
// started by pressing a button in the bot -- or a paused one resumed by hand --
// went out at whatever hour the operator happened to be holding their phone.
// The window is a promise to the recipients, and it has to hold on every path
// that sends.
func TestQuietHoursParkAHandlerRun(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live quiet-hours check")
	}
	ctx := context.Background()

	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	phone := "+2519115" + suffix
	var companyID, campaignID string

	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, "zz-hours-test-"+suffix, "ZH"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create test company: %v", err)
	}
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO campaigns (company_id, status, recipient_count)
		VALUES ($1, 'queued', 1) RETURNING id
	`, companyID).Scan(&campaignID); err != nil {
		t.Fatalf("create test campaign: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO campaign_messages (campaign_id, phone_number, status)
		VALUES ($1, $2, 'queued')
	`, campaignID, phone); err != nil {
		t.Fatalf("stage recipient: %v", err)
	}

	t.Cleanup(func() {
		defer c.Close()
		_, _ = c.Pool().Exec(ctx, `DELETE FROM campaign_messages WHERE campaign_id = $1`, campaignID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM campaigns WHERE id = $1`, campaignID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM send_policy WHERE company_id = $1`, companyID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	})

	// A window that does not contain the current local hour. The end has to be
	// after the start, since a window wrapping midnight cannot be expressed by
	// two hours.
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	nowHour := time.Now().In(loc).Hour()
	start, end := 1, 2
	if nowHour <= 21 {
		start, end = nowHour+1, nowHour+2
	} else {
		start, end = nowHour-4, nowHour-3
	}

	if err := c.SetSendPolicy(ctx, &SendPolicy{
		CompanyID: companyID, QuietStart: start, QuietEnd: end, Timezone: loc.String(),
	}); err != nil {
		t.Fatalf("set quiet hours: %v", err)
	}

	// A handler-started run. httpsms is left nil on purpose: if the run fails
	// to defer it will try to send and the test must not quietly succeed, so
	// the sender is never given the chance to reach the network.
	sender := NewCampaignSender(c, nil, SenderConfig{MaxRetries: 1})
	outcome, err := sender.SendCampaign(ctx, campaignID, func(CampaignMessage) string { return "hello" })
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if !outcome.Deferred {
		t.Fatal("a campaign dispatched outside sending hours did not defer; " +
			"quiet hours are only enforced by the dispatcher, so a button press ignores them")
	}
	if outcome.Sent != 0 {
		t.Errorf("deferred run reported %d sent messages", outcome.Sent)
	}
	if !outcome.DeferredUntil.After(time.Now()) {
		t.Errorf("resume time %s is not in the future", outcome.DeferredUntil)
	}

	var status string
	var resumeAt *time.Time
	if err := c.Pool().QueryRow(ctx,
		`SELECT status, resume_after FROM campaigns WHERE id = $1`, campaignID).
		Scan(&status, &resumeAt); err != nil {
		t.Fatalf("read campaign: %v", err)
	}
	if status != CampaignPaused {
		t.Errorf("campaign status is %q after deferral, want %q", status, CampaignPaused)
	}
	if resumeAt == nil {
		t.Error("the deferred campaign has no resume time, so nothing will ever pick it up")
	}

	// Nothing may have been claimed: the recipients wait for the window.
	var recipientStatus string
	if err := c.Pool().QueryRow(ctx,
		`SELECT status FROM campaign_messages WHERE campaign_id = $1 AND phone_number = $2`,
		campaignID, phone).Scan(&recipientStatus); err != nil {
		t.Fatalf("read recipient: %v", err)
	}
	if recipientStatus != MsgPending {
		t.Errorf("recipient is %q after a deferred run, want %q", recipientStatus, MsgPending)
	}

	// While the window is shut the dispatcher leaves it alone too.
	claimable, err := c.ClaimableCampaigns(ctx, 50)
	if err != nil {
		t.Fatalf("read claimable campaigns: %v", err)
	}
	for _, d := range claimable {
		if d.ID == campaignID {
			t.Error("a campaign parked outside sending hours was offered to the dispatcher")
		}
	}

	// When the window opens it becomes dispatchable again. This is the other
	// half of the promise: parking must not strand the campaign forever.
	if _, err := c.Pool().Exec(ctx,
		`UPDATE campaigns SET resume_after = now() - interval '1 minute' WHERE id = $1`,
		campaignID); err != nil {
		t.Fatalf("open the window: %v", err)
	}
	claimable, err = c.ClaimableCampaigns(ctx, 50)
	if err != nil {
		t.Fatalf("read claimable campaigns: %v", err)
	}
	found := false
	for _, d := range claimable {
		if d.ID == campaignID {
			found = true
		}
	}
	if !found {
		t.Error("the campaign never came back after its resume time; its recipients are stranded")
	}
}
