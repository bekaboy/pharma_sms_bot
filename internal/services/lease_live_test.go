package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// One campaign, one sender.
//
// Nothing stopped a button press and the background dispatcher from picking up
// the same campaign at the same moment. Both would run over the same
// recipients, both would report to the operator, and the slower one could
// reclaim the other's in-flight rows and pay to text those people again. The
// lease is the guarantee that only one run is live, while still letting a later
// run take over from one that died.
func TestDispatchLeaseAdmitsOneRunAtATime(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live dispatch-lease check")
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
	`, "zz-lease-test-"+suffix, "ZL"+suffix).Scan(&companyID); err != nil {
		t.Fatalf("create test company: %v", err)
	}
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO campaigns (company_id, status, recipient_count)
		VALUES ($1, 'queued', 1) RETURNING id
	`, companyID).Scan(&campaignID); err != nil {
		t.Fatalf("create test campaign: %v", err)
	}

	t.Cleanup(func() {
		defer c.Close()
		_, _ = c.Pool().Exec(ctx, `DELETE FROM campaign_messages WHERE campaign_id = $1`, campaignID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM campaigns WHERE id = $1`, campaignID)
		_, _ = c.Pool().Exec(ctx, `DELETE FROM companies WHERE id = $1`, companyID)
	})

	// The first run takes it.
	ok, err := c.ClaimCampaignRun(ctx, campaignID, "run-a")
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if !ok {
		t.Fatal("a queued campaign refused its first dispatch lease")
	}

	// A second run must be turned away, not allowed to work the same ledger.
	if ok, err := c.ClaimCampaignRun(ctx, campaignID, "run-b"); err != nil {
		t.Fatalf("second claim: %v", err)
	} else if ok {
		t.Error("a second run took the lease of a campaign that is being dispatched " +
			"right now; both runs would send the same recipients")
	}

	// The dispatcher's own queue read agrees: the campaign is not claimable
	// while the lease is fresh.
	claimable, err := c.ClaimableCampaigns(ctx, 50)
	if err != nil {
		t.Fatalf("read claimable campaigns: %v", err)
	}
	for _, d := range claimable {
		if d.ID == campaignID {
			t.Error("the dispatcher offered a campaign that another run is already dispatching")
		}
	}

	// A run that died leaves a stale heartbeat: its work must be recoverable,
	// so the lease is free again after the stall window.
	if _, err := c.Pool().Exec(ctx, `
		UPDATE campaigns SET heartbeat_at = now() - interval '20 minutes' WHERE id = $1
	`, campaignID); err != nil {
		t.Fatalf("age the lease: %v", err)
	}
	if ok, err := c.ClaimCampaignRun(ctx, campaignID, "run-c"); err != nil {
		t.Fatalf("takeover claim: %v", err)
	} else if !ok {
		t.Error("a campaign whose run died was never recoverable: its recipients " +
			"would stay queued forever")
	}

	// Ending the run frees the campaign for the next one.
	if err := c.ReleaseCampaignRun(ctx, campaignID, "run-c"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if ok, err := c.ClaimCampaignRun(ctx, campaignID, "run-d"); err != nil {
		t.Fatalf("claim after release: %v", err)
	} else if !ok {
		t.Error("a finished run still holds its campaign, so nothing can resume it")
	}

	// A takeover must not be undone by the run it replaced.
	if err := c.ReleaseCampaignRun(ctx, campaignID, "run-a"); err != nil {
		t.Fatalf("stale release: %v", err)
	}
	var holder string
	if err := c.Pool().QueryRow(ctx,
		`SELECT worker_id FROM campaigns WHERE id = $1`, campaignID).Scan(&holder); err != nil {
		t.Fatalf("read lease holder: %v", err)
	}
	if holder != "run-d" {
		t.Errorf("a run that had already been replaced cleared the live lease "+
			"(holder is %q, want run-d)", holder)
	}
}
