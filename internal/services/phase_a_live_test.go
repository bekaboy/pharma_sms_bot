package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// liveClient opens the database configured for the bot, or skips. It mirrors the
// other live tests: they are opt-in so `go test ./...` stays hermetic.
func liveClient(t *testing.T) *SupabaseClient {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live Phase A checks")
	}
	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// createLiveCompany inserts an isolated organisation and removes it afterwards.
// Buyers, campaigns, products and channel rows cascade from it.
func createLiveCompany(t *testing.T, c *SupabaseClient, name string) string {
	t.Helper()
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	var id string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, invite_code) VALUES ($1, $2) RETURNING id
	`, name+"-"+suffix, "PA"+suffix[len(suffix)-6:]).Scan(&id); err != nil {
		t.Fatalf("create company: %v", err)
	}
	t.Cleanup(func() {
		_, _ = c.Pool().Exec(context.Background(), `DELETE FROM companies WHERE id = $1`, id)
	})
	return id
}

// An SMS-routed contact with no Telegram link is invite-eligible once; a
// delivered invite starts the cooldown, and linking removes eligibility
// entirely. This is the exact sequence the sender relies on.
func TestRouteRecipientsInviteLifecycle(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-invite")

	suffix := fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	phone := "+2519" + suffix
	var buyerID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO buyers (company_id, phone_number, name, opt_in)
		VALUES ($1, $2, 'Invite Test', true) RETURNING id
	`, companyID, phone).Scan(&buyerID); err != nil {
		t.Fatalf("create buyer: %v", err)
	}

	var campaignID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO campaigns (company_id, recipient_count, status)
		VALUES ($1, 1, 'completed') RETURNING id
	`, companyID).Scan(&campaignID); err != nil {
		t.Fatalf("create campaign: %v", err)
	}

	recips := []CampaignMessage{{BuyerID: buyerID, PhoneNumber: phone}}
	cutoff := time.Now().Add(-30 * 24 * time.Hour)

	routes, err := c.RouteRecipients(ctx, campaignID, companyID, ChannelSMS, recips, cutoff)
	if err != nil {
		t.Fatalf("route new buyer: %v", err)
	}
	if route := routes[phone]; !route.InviteEligible {
		t.Fatalf("a fresh, unlinked, opted-in contact must be invite-eligible: %+v", route)
	}

	if err := c.MarkTelegramInvited(ctx, campaignID, phone); err != nil {
		t.Fatalf("mark invited: %v", err)
	}
	routes, err = c.RouteRecipients(ctx, campaignID, companyID, ChannelSMS, recips, cutoff)
	if err != nil {
		t.Fatalf("route after invite: %v", err)
	}
	if route := routes[phone]; route.InviteEligible {
		t.Fatal("a recently invited contact must wait out the cooldown")
	}

	// A zero cutoff means cooldown disabled: the contact is eligible again.
	routes, _ = c.RouteRecipients(ctx, campaignID, companyID, ChannelSMS, recips, time.Time{})
	if route := routes[phone]; !route.InviteEligible {
		t.Fatal("a zero cutoff must disable the cooldown")
	}

	if _, err := c.Pool().Exec(ctx, `
		UPDATE buyers SET telegram_chat_id = 424242, telegram_opt_in = true WHERE id = $1
	`, buyerID); err != nil {
		t.Fatalf("link chat: %v", err)
	}
	routes, _ = c.RouteRecipients(ctx, campaignID, companyID, ChannelSMS, recips, time.Time{})
	if route := routes[phone]; route.InviteEligible {
		t.Fatal("a contact already linked to Telegram must never be invited")
	}

	routes, _ = c.RouteRecipients(ctx, campaignID, companyID, ChannelBoth, recips, time.Time{})
	if route := routes[phone]; route.Channel != ChannelTelegram || route.TelegramChatID != 424242 {
		t.Fatalf("a linked, consented contact must route to Telegram: %+v", route)
	}
}

// Telegram consent is independent of SMS consent: opting out on Telegram must
// not hide the buyer from /resume, and must not route DMs to them.
func TestBuyerChatLookupAndTelegramConsent(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-chat")

	phone := fmt.Sprintf("+2518%06d", time.Now().UnixNano()%1000000)
	var buyerID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO buyers (company_id, phone_number, name, opt_in, telegram_chat_id, telegram_opt_in)
		VALUES ($1, $2, 'Chat Test', true, 777777, true) RETURNING id
	`, companyID, phone).Scan(&buyerID); err != nil {
		t.Fatalf("create buyer: %v", err)
	}

	buyer, err := c.FindBuyerByChatID(ctx, 777777)
	if err != nil || buyer == nil {
		t.Fatalf("find by chat: %v, %+v", err, buyer)
	}
	if buyer.ID != buyerID || buyer.Phone != phone || !buyer.TelegramOptIn {
		t.Fatalf("unexpected buyer: %+v", buyer)
	}

	if err := c.SetBuyerTelegramOptIn(ctx, companyID, phone, false); err != nil {
		t.Fatalf("telegram opt out: %v", err)
	}
	buyer, _ = c.FindBuyerByChatID(ctx, 777777)
	if buyer == nil || buyer.TelegramOptIn {
		t.Fatalf("the buyer must still resolve after a Telegram stop: %+v", buyer)
	}

	// The SMS opt-in is untouched by a Telegram-only stop.
	if err := c.Pool().QueryRow(ctx, `SELECT opt_in FROM buyers WHERE id = $1`, buyerID).Scan(&buyer.OptIn); err != nil {
		t.Fatalf("read sms consent: %v", err)
	}
	if !buyer.OptIn {
		t.Fatal("a Telegram stop must not withdraw SMS consent")
	}

	if err := c.SetBuyerTelegramOptIn(ctx, companyID, phone, true); err != nil {
		t.Fatalf("telegram opt in: %v", err)
	}
	buyer, _ = c.FindBuyerByChatID(ctx, 777777)
	if buyer == nil || !buyer.TelegramOptIn {
		t.Fatal("resume must restore Telegram consent")
	}
}

// Approved-only advertising is the single source of truth for both /offers and
// the channel composer.
func TestListPromotersAndApprovedOffers(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-importer")
	if _, err := c.Pool().Exec(ctx,
		`UPDATE companies SET org_type = 'import' WHERE id = $1`, companyID); err != nil {
		t.Fatalf("set org type: %v", err)
	}

	var approvedID, draftID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO medicines (company_id, name, price, units_per_box, promotion_status)
		VALUES ($1, 'Paracetamol 500mg', 12.5, 20, 'approved') RETURNING id
	`, companyID).Scan(&approvedID); err != nil {
		t.Fatalf("create approved product: %v", err)
	}
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO medicines (company_id, name, promotion_status)
		VALUES ($1, 'Draft Product', 'draft') RETURNING id
	`, companyID).Scan(&draftID); err != nil {
		t.Fatalf("create draft product: %v", err)
	}

	offers, err := c.ListApprovedOffers(ctx, companyID, 10)
	if err != nil {
		t.Fatalf("list offers: %v", err)
	}
	if len(offers) != 1 || offers[0].MedicineID != approvedID {
		t.Fatalf("only approved products may be advertised: %+v", offers)
	}

	promoters, err := c.ListPromoters(ctx)
	if err != nil {
		t.Fatalf("list promoters: %v", err)
	}
	found := false
	for _, p := range promoters {
		if p.CompanyID == companyID {
			found = true
			if p.Approved != 1 {
				t.Errorf("promoter approved count = %d, want 1", p.Approved)
			}
		}
	}
	if !found {
		t.Fatal("an importer with an approved product must be listed")
	}

	// Pausing promotions hides the catalogue without touching product status.
	if _, err := c.Pool().Exec(ctx,
		`UPDATE companies SET promotions_paused = true WHERE id = $1`, companyID); err != nil {
		t.Fatalf("pause promotions: %v", err)
	}
	offers, _ = c.ListApprovedOffers(ctx, companyID, 10)
	if len(offers) != 0 {
		t.Fatalf("a paused importer must not be advertised: %+v", offers)
	}
}

// A channel post is only recorded after Telegram accepted it, so the row is the
// ledger for what is live in the channel.
func TestSaveChannelPostRecordsLedger(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-channel")

	chatID := -1000000000000 - time.Now().UnixNano()%1000000
	postID, err := c.SaveChannelPost(ctx, companyID, chatID, "Test Channel",
		[]string{"11111111-1111-1111-1111-111111111111"}, "hello channel", 99, 933955823)
	if err != nil {
		t.Fatalf("save post: %v", err)
	}
	if postID == "" {
		t.Fatal("save post returned no id")
	}

	var (
		gotChannel string
		gotMsgID   int
		gotBody    string
		medicines  []string
	)
	if err := c.Pool().QueryRow(ctx, `
		SELECT ch.title, p.telegram_message_id, p.body, p.medicine_ids
		  FROM channel_posts p
		  JOIN telegram_channels ch ON ch.id = p.channel_id
		 WHERE p.id = $1
	`, postID).Scan(&gotChannel, &gotMsgID, &gotBody, &medicines); err != nil {
		t.Fatalf("read post: %v", err)
	}
	if gotChannel != "Test Channel" || gotMsgID != 99 || gotBody != "hello channel" {
		t.Fatalf("unexpected post: %q %d %q", gotChannel, gotMsgID, gotBody)
	}
	if len(medicines) != 1 {
		t.Fatalf("medicine ids = %v", medicines)
	}

	// A second post to the same channel reuses the channel row.
	postID2, err := c.SaveChannelPost(ctx, companyID, chatID, "Renamed Channel", nil, "second", 100, 933955823)
	if err != nil {
		t.Fatalf("save second post: %v", err)
	}
	var channelCount int
	if err := c.Pool().QueryRow(ctx,
		`SELECT count(*) FROM telegram_channels WHERE chat_id = $1`, chatID).Scan(&channelCount); err != nil {
		t.Fatalf("count channels: %v", err)
	}
	if channelCount != 1 {
		t.Fatalf("channel rows for one chat = %d, want 1", channelCount)
	}
	if postID2 == "" {
		t.Fatal("second post returned no id")
	}
}
