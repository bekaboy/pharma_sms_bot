package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// The reclaim rescues recipients a crashed run left in 'sending'. It used to
// measure staleness from created_at — when the row was staged — so any run
// started more than the window after staging reclaimed rows another worker was
// holding right then, and both senders sent them. The first sender never
// re-reads the status, so the recipient got two SMS and the operator paid twice.
//
// This is the exact shape of the bug: a row staged hours ago but claimed a
// moment ago is in flight and must be left alone; a row claimed half an hour
// ago was abandoned and must be recovered. The old predicate reclaimed both.
func TestReclaimKeysOnClaimTimeNotStagingTime(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live reclaim check")
	}
	ctx := context.Background()

	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	var companyID, campaignID string

	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, "zz-reclaim-test-"+suffix, "ZR"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create test company: %v", err)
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
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	})

	// staged long ago, but claimed a moment ago: a live worker holds this.
	inFlight := "+2519118" + suffix + "1"
	// staged long ago and claimed half an hour ago: the worker died.
	abandoned := "+2519118" + suffix + "2"
	// waiting to be claimed at all.
	queued := "+2519118" + suffix + "3"

	for _, row := range []struct {
		phone     string
		status    string
		claimedAt string
	}{
		{inFlight, MsgSending, "now() - interval '30 seconds'"},
		{abandoned, MsgSending, "now() - interval '30 minutes'"},
		{queued, MsgPending, "NULL"},
	} {
		if _, err := c.Pool().Exec(ctx, fmt.Sprintf(`
			INSERT INTO campaign_messages
			    (campaign_id, phone_number, status, attempts, created_at, claimed_at)
			VALUES ($1, $2, $3, 1, now() - interval '3 hours', %s)
		`, row.claimedAt), campaignID, row.phone, row.status); err != nil {
			t.Fatalf("insert %s: %v", row.phone, err)
		}
	}

	// Ten-minute window. Only the abandoned row is stale.
	reclaimed, err := c.ReclaimStuckRecipients(ctx, campaignID, 10*time.Minute)
	if err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	if reclaimed != 1 {
		t.Errorf("expected exactly the abandoned row to be reclaimed, got %d "+
			"(an in-flight row reclaimed here is a duplicate SMS)", reclaimed)
	}

	state := func(phone string) string {
		var status string
		if err := c.Pool().QueryRow(ctx,
			`SELECT status FROM campaign_messages WHERE campaign_id = $1 AND phone_number = $2`,
			campaignID, phone).Scan(&status); err != nil {
			t.Fatalf("read state of %s: %v", phone, err)
		}
		return status
	}

	if got := state(inFlight); got != MsgSending {
		t.Errorf("the in-flight row was taken from a live worker: status is %q, want %q",
			got, MsgSending)
	}
	if got := state(abandoned); got != MsgPending {
		t.Errorf("the abandoned row was not recovered: status is %q, want %q", got, MsgPending)
	}

	// A claim must record when it happened, or the next reclaim has nothing to
	// measure from and would have to fall back to the staging time.
	claimed, err := c.ClaimQueuedRecipients(ctx, campaignID, 10)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(claimed) != 2 {
		t.Fatalf("expected 2 rows claimable, got %d", len(claimed))
	}
	var unset int
	if err := c.Pool().QueryRow(ctx, `
		SELECT count(*) FROM campaign_messages
		 WHERE campaign_id = $1 AND status = $2 AND claimed_at IS NULL
	`, campaignID, MsgSending).Scan(&unset); err != nil {
		t.Fatalf("count unclaimed-at rows: %v", err)
	}
	if unset != 0 {
		t.Errorf("%d claimed rows have no claimed_at, so the next reclaim cannot "+
			"tell an in-flight row from an abandoned one", unset)
	}
}
