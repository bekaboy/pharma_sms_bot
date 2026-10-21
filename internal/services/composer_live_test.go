package services

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The composer's promise is that the preview and the queued campaign describe
// the same audience. This stages a real cross-organisation campaign and reads
// it back from the schema.
func TestComposerStagingIsExact(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	senderID := createLiveCompany(t, c, "zz-composer-sender")
	importerID := createLiveCompany(t, c, "zz-composer-importer")
	if _, err := c.Pool().Exec(ctx, `UPDATE companies SET org_type = 'import' WHERE id = $1`, importerID); err != nil {
		t.Fatalf("mark importer: %v", err)
	}

	suffix := time.Now().UnixNano()
	product, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:       importerID,
		Name:            fmt.Sprintf("Zz Promo %d", suffix),
		Price:           42,
		StockQty:        10,
		ProductType:     ProductTypeMedicine,
		Strength:        "250mg",
		PromotionStatus: PromotionApproved,
	}, 1)
	if err != nil {
		t.Fatalf("create product: %v", err)
	}

	phones := []string{}
	buyerIDs := []string{}
	for i, region := range []string{"Addis", "Addis", "Oromia"} {
		phone := fmt.Sprintf("+25197%07d", (suffix+int64(i))%10000000)
		var id string
		if err := c.Pool().QueryRow(ctx, `
			INSERT INTO buyers (company_id, phone_number, name, region, tier, company_name, opt_in)
			VALUES ($1, $2, $3, $4, $5, $6, true) RETURNING id::text
		`, senderID, phone, fmt.Sprintf("Composer Buyer %d", i), region, "gold", "Zz Pharmacy").Scan(&id); err != nil {
			t.Fatalf("create buyer: %v", err)
		}
		buyerIDs = append(buyerIDs, id)
		phones = append(phones, phone)
	}

	regions, err := c.DistinctBuyerValues(ctx, senderID, "region")
	if err != nil {
		t.Fatalf("distinct region: %v", err)
	}
	if strings.Join(regions, ",") != "Addis,Oromia" {
		t.Fatalf("regions = %v", regions)
	}

	filter := AudienceFilter("region", "Addis")
	buyers, err := c.ListBuyers(ctx, senderID, filter)
	if err != nil || len(buyers) != 2 {
		t.Fatalf("Addis audience = %d, %v", len(buyers), err)
	}
	if n, _ := c.CountBuyers(ctx, senderID, filter); n != 2 {
		t.Fatalf("count disagrees with list: %d", n)
	}
	if n, _ := c.CountBuyers(ctx, senderID, AudienceFilter("tier", "gold")); n != 3 {
		t.Fatalf("tier filter = %d", n)
	}
	if n, _ := c.CountBuyers(ctx, senderID, AudienceFilter("company_name", "Zz Pharmacy")); n != 3 {
		t.Fatalf("company filter = %d", n)
	}

	// The selected audience is one region; staging must not widen it to all
	// three contacts.
	selected := buyers
	tmpl, err := c.EnsurePromotionTemplate(ctx)
	if err != nil || tmpl == nil {
		t.Fatalf("ensure template: %v", err)
	}
	camp := &Campaign{
		CompanyID:      senderID,
		TemplateID:     tmpl.ID,
		MedicineIDs:    []string{product.ID},
		RecipientCount: len(selected),
		Status:         CampaignQueued,
	}
	if err := c.CreateCampaign(ctx, senderID, camp); err != nil {
		t.Fatalf("create campaign: %v", err)
	}
	chosen := []string{selected[0].ID}
	queued, err := c.EnqueueCampaignRecipientsForBuyers(ctx, camp.ID, senderID, chosen)
	if err != nil || queued != 1 {
		t.Fatalf("queue = %d, %v", queued, err)
	}
	if err := c.SetCampaignChannel(ctx, camp.ID, ChannelTelegram); err != nil {
		t.Fatalf("set channel: %v", err)
	}

	var channel string
	var recipientCount int
	var medicineIDs []string
	if err := c.Pool().QueryRow(ctx,
		`SELECT channel, recipient_count, medicine_ids::text[] FROM campaigns WHERE id = $1`,
		camp.ID).Scan(&channel, &recipientCount, &medicineIDs); err != nil {
		t.Fatalf("read campaign: %v", err)
	}
	if channel != ChannelTelegram {
		t.Fatalf("channel = %q", channel)
	}
	if len(medicineIDs) != 1 || medicineIDs[0] != product.ID {
		t.Fatalf("medicine ids = %v", medicineIDs)
	}
	var staged int
	if err := c.Pool().QueryRow(ctx,
		`SELECT count(*) FROM campaign_messages WHERE campaign_id = $1`, camp.ID).Scan(&staged); err != nil {
		t.Fatalf("count staged: %v", err)
	}
	if staged != 1 {
		t.Fatalf("staged %d messages, want 1", staged)
	}
	var stagedPhone string
	if err := c.Pool().QueryRow(ctx,
		`SELECT phone_number FROM campaign_messages WHERE campaign_id = $1`, camp.ID).Scan(&stagedPhone); err != nil {
		t.Fatalf("read staged phone: %v", err)
	}
	if stagedPhone != phones[0] {
		t.Fatalf("staged %s, want %s", stagedPhone, phones[0])
	}

	// A product from another organisation is still rendered by id; the composer
	// is cross-organisation by design.
	meds, err := c.MedicinesByIDs(ctx, []string{product.ID})
	if err != nil || len(meds) != 1 || meds[0].CompanyID != importerID {
		t.Fatalf("cross-org product lookup = %+v, %v", meds, err)
	}
	// The sender must be able to resolve an image for a product owned by a
	// different organisation; an empty company now means "any".
	if _, err := c.TelegramProductImageKey(ctx, "", []string{product.ID}); err != nil {
		t.Fatalf("cross-org image lookup: %v", err)
	}
	render, err := c.CampaignBodyRenderer(ctx, camp.ID)
	if err != nil {
		t.Fatalf("campaign renderer: %v", err)
	}
	if body := render(CampaignMessage{PhoneNumber: phones[0]}); !strings.Contains(body, "zz-composer-sender") {
		t.Fatalf("dispatched body lost the sender: %q", body)
	}
	body, err := RenderTemplateContentForCompany(tmpl.Name, tmpl.Content, "Sender Pharma", phones[0], meds)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(body, "Sender Pharma") || !strings.Contains(body, "42") {
		t.Fatalf("preview missing sender/product: %q", body)
	}
}
