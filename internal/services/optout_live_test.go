package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// A STOP reply must stop the messages that have not gone out yet.
//
// Consent used to be checked only when the recipients were staged, so a STOP
// that arrived mid-campaign was acknowledged to the operator and then ignored:
// the sender kept working through rows staged before the reply and texted a
// contact who had just asked it to stop. This covers both halves of the fix --
// the cancel that runs when consent is withdrawn, and the re-check at claim
// time that closes the race between the two.
func TestOptOutCancelsQueuedRecipients(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live opt-out check")
	}
	ctx := context.Background()

	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	phone := "+2519117" + suffix
	var companyID, campaignID string

	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, "zz-optout-test-"+suffix, "ZO"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create test company: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO buyers (company_id, phone_number, name, opt_in)
		VALUES ($1, $2, 'Test Contact', true)
	`, companyID, phone); err != nil {
		t.Fatalf("create test buyer: %v", err)
	}
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO campaigns (company_id, status, recipient_count)
		VALUES ($1, 'queued', 0) RETURNING id
	`, companyID).Scan(&campaignID); err != nil {
		t.Fatalf("create test campaign: %v", err)
	}

	t.Cleanup(func() {
		defer c.Close()
		_, _ = c.Pool().Exec(ctx, `DELETE FROM campaign_messages WHERE campaign_id = $1`, campaignID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM campaigns WHERE id = $1`, campaignID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM buyers WHERE company_id = $1`, companyID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	})

	stage := func(status string) {
		if _, err := c.Pool().Exec(ctx, `
			INSERT INTO campaign_messages (campaign_id, phone_number, status, attempts)
			VALUES ($1, $2, $3, 0)
			ON CONFLICT (campaign_id, phone_number) DO UPDATE
			   SET status = EXCLUDED.status, error = NULL
		`, campaignID, phone, status); err != nil {
			t.Fatalf("stage %s recipient: %v", status, err)
		}
	}
	state := func() (status, reason string) {
		if err := c.Pool().QueryRow(ctx,
			`SELECT status, COALESCE(error,'') FROM campaign_messages
			  WHERE campaign_id = $1 AND phone_number = $2`,
			campaignID, phone).Scan(&status, &reason); err != nil {
			t.Fatalf("read recipient state: %v", err)
		}
		return status, reason
	}

	// The STOP arrives while this recipient is still queued and another is
	// already in flight.
	stage(MsgPending)
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO campaign_messages (campaign_id, phone_number, status, attempts)
		VALUES ($1, $2, 'sending', 1)
	`, campaignID, phone+"-9"); err != nil {
		t.Fatalf("stage in-flight recipient: %v", err)
	}

	stopped, err := c.SetBuyerOptIn(ctx, companyID, phone, false)
	if err != nil {
		t.Fatalf("withdraw consent: %v", err)
	}
	if stopped != 1 {
		t.Errorf("the STOP reported %d cancelled messages, want the 1 queued one", stopped)
	}

	if status, reason := state(); status != MsgFailed || reason == "" {
		t.Errorf("the queued recipient was not cancelled by the STOP: "+
			"status=%q error=%q, want status %q with a recorded reason",
			status, reason, MsgFailed)
	}
	var inFlight string
	if err := c.Pool().QueryRow(ctx,
		`SELECT status FROM campaign_messages WHERE campaign_id = $1 AND phone_number = $2`,
		campaignID, phone+"-9").Scan(&inFlight); err != nil {
		t.Fatalf("read in-flight state: %v", err)
	}
	if inFlight != MsgSending {
		t.Errorf("a message already in flight was rewritten to %q; its true "+
			"outcome has to come from the send itself, not the opt-out", inFlight)
	}

	// The race: a row staged before the STOP that the cancel did not see.
	stage(MsgPending)
	claimed, err := c.ClaimQueuedRecipients(ctx, campaignID, 50)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	for _, r := range claimed {
		if r.PhoneNumber == phone {
			t.Errorf("claimed a recipient whose contact had opted out; " +
				"that numbers is a message the contact asked not to receive")
		}
	}
	if status, _ := state(); status != MsgPending {
		t.Errorf("the unclaimed opted-out row is %q, want it left %q for the sweep",
			status, MsgPending)
	}

	// The sweep closes it so the campaign is not held open forever.
	n, err := c.CloseOptedOutRecipients(ctx, campaignID)
	if err != nil {
		t.Fatalf("sweep opted-out recipients: %v", err)
	}
	if n != 1 {
		t.Errorf("sweep closed %d rows, want exactly the 1 opted-out recipient", n)
	}
	if status, reason := state(); status != MsgFailed || reason == "" {
		t.Errorf("after the sweep the recipient is status=%q error=%q, want %q with a reason",
			status, reason, MsgFailed)
	}

	// Opting someone back in cancels nothing.
	stage(MsgPending)
	if restored, err := c.SetBuyerOptIn(ctx, companyID, phone, true); err != nil {
		t.Fatalf("restore consent: %v", err)
	} else if restored != 0 {
		t.Errorf("restoring consent reported %d cancelled messages; only withdrawal may cancel", restored)
	}
	if status, _ := state(); status != MsgPending {
		t.Errorf("recording consent cancelled a queued recipient (status %q); "+
			"only withdrawal may do that", status)
	}
	if _, err := c.ClaimQueuedRecipients(ctx, campaignID, 50); err != nil {
		t.Fatalf("claim after restoring consent: %v", err)
	}
}
