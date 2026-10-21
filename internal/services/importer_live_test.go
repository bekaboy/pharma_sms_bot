package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// The importer's company is the security boundary. This exercises the whole
// self-service loop against the real schema: submit, approve, commercial edit
// keeping the approval, identity edit returning it to review, and pause hiding
// the catalogue.
func TestImporterSelfServiceBoundaries(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	otherID := createLiveCompany(t, c, "zz-importer-other")
	companyID := createLiveCompany(t, c, "zz-importer")

	for _, id := range []string{companyID, otherID} {
		if _, err := c.Pool().Exec(ctx,
			`UPDATE companies SET org_type = 'import' WHERE id = $1`, id); err != nil {
			t.Fatalf("mark importer: %v", err)
		}
	}

	suffix := time.Now().UnixNano()
	created, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:       companyID,
		Name:            fmt.Sprintf("Zz Self Service %d", suffix),
		Price:           10,
		StockQty:        5,
		ProductType:     ProductTypeMedicine,
		Strength:        "500mg",
		PromotionStatus: PromotionSubmitted,
	}, 1)
	if err != nil {
		t.Fatalf("create submitted product: %v", err)
	}

	var status string
	var requestedAt *time.Time
	if err := c.Pool().QueryRow(ctx,
		`SELECT promotion_status, promotion_requested_at FROM medicines WHERE id = $1`,
		created.ID).Scan(&status, &requestedAt); err != nil {
		t.Fatalf("read created product: %v", err)
	}
	if status != PromotionSubmitted || requestedAt == nil {
		t.Fatalf("importer product must start submitted and timestamped: status=%q requested=%v", status, requestedAt)
	}

	// Another importer can never decide this product, even with its id.
	if err := c.SetProductPromotionStatus(ctx, otherID, created.ID, PromotionApproved, "", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-company approval must be refused, got %v", err)
	}

	if err := c.SetProductPromotionStatus(ctx, companyID, created.ID, PromotionApproved, "", 1); err != nil {
		t.Fatalf("approve own product: %v", err)
	}

	// A price edit is a commercial correction and must stay approved.
	if _, err := c.UpdateProduct(ctx, companyID, created.ID, 1, map[string]string{"price": "12.5"}); err != nil {
		t.Fatalf("price edit: %v", err)
	}
	if status = productStatus(t, c, created.ID); status != PromotionApproved {
		t.Fatalf("price edit must stay approved, got %q", status)
	}

	// Changing what the product is invalidates the approval.
	if _, err := c.UpdateProduct(ctx, companyID, created.ID, 1, map[string]string{"strength": "999mg"}); err != nil {
		t.Fatalf("identity edit: %v", err)
	}
	if status = productStatus(t, c, created.ID); status != PromotionSubmitted {
		t.Fatalf("identity edit must return to submitted, got %q", status)
	}
	if err := c.Pool().QueryRow(ctx,
		`SELECT promotion_requested_at FROM medicines WHERE id = $1`, created.ID).Scan(&requestedAt); err != nil {
		t.Fatalf("read requested_at: %v", err)
	}
	if requestedAt == nil {
		t.Fatal("identity edit must stamp promotion_requested_at")
	}

	if err := c.SetProductPromotionStatus(ctx, companyID, created.ID, PromotionApproved, "", 1); err != nil {
		t.Fatalf("re-approve: %v", err)
	}

	// An admin correcting a draft must not accidentally queue it for review.
	draft, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:   companyID,
		Name:        fmt.Sprintf("Zz Draft %d", suffix),
		ProductType: ProductTypeMedicine,
		Strength:    "250mg",
	}, 1)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := c.UpdateProduct(ctx, companyID, draft.ID, 1, map[string]string{"strength": "500mg"}); err != nil {
		t.Fatalf("draft identity edit: %v", err)
	}
	if status = productStatus(t, c, draft.ID); status != PromotionDraft {
		t.Fatalf("draft identity edit must stay draft, got %q", status)
	}

	// Pausing is reversible and takes the product out of the buyer offers feed.
	if !offersContain(t, c, companyID, created.ID) {
		t.Fatal("approved importer product should appear in approved offers")
	}
	if err := c.SetPromotionsPaused(ctx, companyID, true); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if offersContain(t, c, companyID, created.ID) {
		t.Fatal("paused importer must not appear in approved offers")
	}
	profile, err := c.LoadCompanyProfile(ctx, companyID)
	if err != nil {
		t.Fatalf("load profile: %v", err)
	}
	if !profile.PromotionsPaused {
		t.Fatal("profile must report promotions_paused")
	}
	if err := c.SetPromotionsPaused(ctx, companyID, false); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !offersContain(t, c, companyID, created.ID) {
		t.Fatal("resumed importer must return to approved offers")
	}
}

func productStatus(t *testing.T, c *SupabaseClient, id string) string {
	t.Helper()
	var status string
	if err := c.Pool().QueryRow(context.Background(),
		`SELECT promotion_status FROM medicines WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	return status
}

func offersContain(t *testing.T, c *SupabaseClient, importerID, productID string) bool {
	t.Helper()
	offers, err := c.ListApprovedOffers(context.Background(), importerID, 50)
	if err != nil {
		t.Fatalf("list offers: %v", err)
	}
	for _, o := range offers {
		if o.MedicineID == productID {
			return true
		}
	}
	return false
}

// Invite tokens are bearer credentials: single use, expiring, and refused when
// the organisation is already bound to a different chat.
func TestOrgInviteConsume(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-org-invite")
	otherID := createLiveCompany(t, c, "zz-org-invite-other")
	expiredID := createLiveCompany(t, c, "zz-org-invite-expired")
	for _, id := range []string{companyID, otherID, expiredID} {
		if _, err := c.Pool().Exec(ctx,
			`UPDATE companies SET org_type = 'import' WHERE id = $1`, id); err != nil {
			t.Fatalf("mark importer: %v", err)
		}
	}

	chatID := time.Now().UnixNano()
	token, expires, err := c.NewOrgInvite(ctx, companyID, 1)
	if err != nil {
		t.Fatalf("new invite: %v", err)
	}
	if token == "" || time.Until(expires) < 6*24*time.Hour {
		t.Fatalf("invite token/expiry wrong: %q %v", token, expires)
	}

	if _, err := c.ConsumeOrgInvite(ctx, token, chatID); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	profile, err := c.LoadCompanyProfile(ctx, companyID)
	if err != nil || profile.TelegramChatID != chatID {
		t.Fatalf("company not bound: %v chat=%d", err, profile.TelegramChatID)
	}
	if _, err := c.ConsumeOrgInvite(ctx, token, chatID); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("replay must be refused, got %v", err)
	}

	// Two live invites for the same org: the first binds, the second must not
	// be able to move the org to another chat.
	secondA, _, err := c.NewOrgInvite(ctx, otherID, 1)
	if err != nil {
		t.Fatalf("second invite: %v", err)
	}
	secondB, _, err := c.NewOrgInvite(ctx, otherID, 1)
	if err != nil {
		t.Fatalf("third invite: %v", err)
	}
	if _, err := c.ConsumeOrgInvite(ctx, secondA, chatID+1); err != nil {
		t.Fatalf("consume second: %v", err)
	}
	if _, err := c.ConsumeOrgInvite(ctx, secondB, chatID+2); !errors.Is(err, ErrCompanyBound) {
		t.Fatalf("bound company must refuse another chat, got %v", err)
	}
	if _, _, err := c.NewOrgInvite(ctx, otherID, 1); err == nil {
		t.Fatal("a bound company must not get another invite")
	}

	// Expired tokens are indistinguishable from unknown ones.
	fresh, _, err := c.NewOrgInvite(ctx, expiredID, 1)
	if err != nil {
		t.Fatalf("fresh invite: %v", err)
	}
	if _, err := c.Pool().Exec(ctx,
		`UPDATE org_invites SET expires_at = now() - interval '1 hour' WHERE token_hash = $1`,
		hashInvite(fresh)); err != nil {
		t.Fatalf("expire invite: %v", err)
	}
	if _, err := c.ConsumeOrgInvite(ctx, fresh, chatID+3); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("expired invite must be refused, got %v", err)
	}

	// A wholesaler is not an importer and must never be bound by this path.
	wholesaleID := createLiveCompany(t, c, "zz-org-invite-wholesale")
	if _, _, err := c.NewOrgInvite(ctx, wholesaleID, 1); err == nil {
		t.Fatal("wholesale organisation must not get an importer invite")
	}
}
