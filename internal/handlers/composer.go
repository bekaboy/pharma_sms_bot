package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Cross-organisation promotion composer.
//
// The operator chooses an importer, then approved products, then an audience.
// The campaign belongs to the sender organisation (SENDER_ORG_ID), while the
// medicine ids come from the importer, which is exactly what the dispatcher's
// renderer already supports.
const promoState = "admin_promo"

func (h *AdminHandler) promoSession(ctx context.Context, userID int64) (map[string]string, error) {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil {
		return nil, err
	}
	if state == nil || state.State != promoState {
		return nil, fmt.Errorf("no promotion in progress")
	}
	return state.Data, nil
}

func (h *AdminHandler) savePromo(ctx context.Context, userID int64, data map[string]string) error {
	return h.fsm.SetState(ctx, userID, promoState, data, 0)
}

// handlePromoCallback is the only entry point for the promo: namespace.
func (h *AdminHandler) handlePromoCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	if data == "promo:cancel" {
		_ = h.fsm.ClearState(ctx, userID)
		if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
			return err
		}
		return h.renderDashboard(c)
	}
	if data == "promo:start" {
		_ = h.fsm.ClearState(ctx, userID)
		if err := h.savePromo(ctx, userID, map[string]string{"step": "importer"}); err != nil {
			return c.Send("Could not start the composer.")
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoImporters(c)
	}

	session, err := h.promoSession(ctx, userID)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "This promotion expired. Start again from the dashboard.", ShowAlert: true})
	}

	switch {
	case strings.HasPrefix(data, "promo:imp:"):
		short := strings.TrimPrefix(data, "promo:imp:")
		importer, err := h.supabase.ResolveCompany(ctx, short)
		if err != nil {
			return c.Respond(&tb.CallbackResponse{Text: "Importer not found", ShowAlert: true})
		}
		products, err := h.supabase.PromotableProducts(ctx, importer.ID)
		if err != nil || len(products) == 0 {
			return c.Respond(&tb.CallbackResponse{Text: "That importer has no approved products", ShowAlert: true})
		}
		ids := make([]string, 0, len(products))
		for _, p := range products {
			ids = append(ids, p.ID)
		}
		session["importer"] = importer.ID
		session["catalog"] = strings.Join(ids, ",")
		session["selected"] = ""
		session["step"] = "products"
		if err := h.savePromo(ctx, userID, session); err != nil {
			return err
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoProducts(c, session)

	case strings.HasPrefix(data, "promo:t:"):
		idx := services.ParseIntDefault(strings.TrimPrefix(data, "promo:t:"), -1)
		ids := splitCSV(session["catalog"])
		if idx < 0 || idx >= len(ids) {
			return c.Respond(&tb.CallbackResponse{Text: "Unknown product"})
		}
		session["selected"] = toggleCSV(session["selected"], ids[idx])
		if err := h.savePromo(ctx, userID, session); err != nil {
			return err
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoProducts(c, session)

	case data == "promo:aback":
		session["audience"] = ""
		session["aud_value"] = ""
		delete(session, "aud_options")
		session["step"] = "audience"
		if err := h.savePromo(ctx, userID, session); err != nil {
			return err
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoAudience(c)

	case data == "promo:pdone":
		if len(splitCSV(session["selected"])) == 0 {
			return c.Respond(&tb.CallbackResponse{Text: "Pick at least one product", ShowAlert: true})
		}
		session["step"] = "audience"
		if err := h.savePromo(ctx, userID, session); err != nil {
			return err
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoAudience(c)

	case strings.HasPrefix(data, "promo:ar:"):
		kind := strings.TrimPrefix(data, "promo:ar:")
		switch kind {
		case "all":
			session["audience"] = "all"
			session["aud_value"] = ""
			delete(session, "aud_options")
			if err := h.savePromo(ctx, userID, session); err != nil {
				return err
			}
			if err := c.Respond(&tb.CallbackResponse{}); err != nil {
				return err
			}
			return h.renderPromoChannel(c, session)
		case "region", "tier", "company_name":
			senderID, err := h.senderCompany(ctx)
			if err != nil {
				return c.Send("❌ No sending organisation found.")
			}
			values, err := h.supabase.DistinctBuyerValues(ctx, senderID, kind)
			if err != nil {
				return c.Send("Could not load audience options.")
			}
			if len(values) == 0 {
				return c.Send("No contacts have " + kind + " recorded yet.")
			}
			session["audience"] = kind
			session["aud_value"] = ""
			session["aud_options"] = strings.Join(values, "\x1f")
			if err := h.savePromo(ctx, userID, session); err != nil {
				return err
			}
			if err := c.Respond(&tb.CallbackResponse{}); err != nil {
				return err
			}
			return h.renderPromoOptions(c, kind, values)
		default:
			return c.Respond(&tb.CallbackResponse{Text: "Unknown audience"})
		}

	case strings.HasPrefix(data, "promo:av:"):
		idx := services.ParseIntDefault(strings.TrimPrefix(data, "promo:av:"), -1)
		values := strings.Split(session["aud_options"], "\x1f")
		if idx < 0 || idx >= len(values) {
			return c.Respond(&tb.CallbackResponse{Text: "Unknown option"})
		}
		session["aud_value"] = values[idx]
		if err := h.savePromo(ctx, userID, session); err != nil {
			return err
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoChannel(c, session)

	case strings.HasPrefix(data, "promo:ch:"):
		raw := strings.TrimPrefix(data, "promo:ch:")
		channel := ""
		if raw == "channel" {
			if !h.cfg.ChannelPostingEnabled {
				return c.Respond(&tb.CallbackResponse{Text: "Channel posting is off", ShowAlert: true})
			}
			channel = "channel"
		} else {
			normalised, err := services.NormaliseChannel(raw)
			if err != nil {
				return c.Respond(&tb.CallbackResponse{Text: "Unknown channel"})
			}
			channel = normalised
		}
		session["channel"] = channel
		if err := h.savePromo(ctx, userID, session); err != nil {
			return err
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoPreview(c, session)

	case data == "promo:send":
		if err := c.Respond(&tb.CallbackResponse{Text: "Sending…"}); err != nil {
			return err
		}
		return h.sendPromo(c, session)

	case data == "promo:back":
		session["step"] = "importer"
		if err := h.savePromo(ctx, userID, session); err != nil {
			return err
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderPromoImporters(c)
	}

	return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
}

func (h *AdminHandler) renderPromoImporters(c tb.Context) error {
	promoters, err := h.supabase.ListPromoters(context.Background())
	if err != nil {
		return c.Send("Could not load importers.")
	}
	if len(promoters) == 0 {
		return c.Send("No importer has approved products yet.", promoCancelButton())
	}

	markup := &tb.ReplyMarkup{}
	for _, p := range promoters {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(fmt.Sprintf("%s (%d)", p.Name, p.Approved)),
			Data: "promo:imp:" + services.ShortID(p.CompanyID),
		})
	}
	inlineRow(markup, tb.Btn{Text: "❌ Cancel", Data: "promo:cancel"})
	return c.Send("🚀 *New promotion*\n\nChoose the importer whose products to feature.",
		markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderPromoProducts(c tb.Context, session map[string]string) error {
	ids := splitCSV(session["catalog"])
	selected := map[string]bool{}
	for _, id := range splitCSV(session["selected"]) {
		selected[id] = true
	}
	products, err := h.supabase.MedicinesByIDs(context.Background(), ids)
	if err != nil {
		return c.Send("Could not load those products.")
	}

	markup := &tb.ReplyMarkup{}
	for i, p := range products {
		mark := "▫️"
		if selected[p.ID] {
			mark = "✅"
		}
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(mark + " " + p.Name),
			Data: fmt.Sprintf("promo:t:%d", i),
		})
	}
	inlineRow(markup,
		tb.Btn{Text: fmt.Sprintf("➡️ Continue (%d)", len(selected)), Data: "promo:pdone"},
		tb.Btn{Text: "❌ Cancel", Data: "promo:cancel"},
	)
	return c.Send("🧪 *Choose products*\n\nGreen products are included in the promotion.",
		markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderPromoAudience(c tb.Context) error {
	ctx := context.Background()
	senderID, err := h.senderCompany(ctx)
	if err != nil {
		return c.Send("❌ No sending organisation found.")
	}
	all, _ := h.supabase.CountBuyers(ctx, senderID, map[string]string{})

	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: fmt.Sprintf("🌍 Everyone (%d)", all), Data: "promo:ar:all"})
	inlineRow(markup,
		tb.Btn{Text: "📍 Region", Data: "promo:ar:region"},
		tb.Btn{Text: "🏢 Company", Data: "promo:ar:company_name"},
	)
	inlineRow(markup, tb.Btn{Text: "⭐ Tier", Data: "promo:ar:tier"})
	inlineRow(markup,
		tb.Btn{Text: "↩ Back", Data: "promo:start"},
		tb.Btn{Text: "❌ Cancel", Data: "promo:cancel"},
	)
	return c.Send("👥 *Audience*\n\nWho should receive this promotion?",
		markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderPromoOptions(c tb.Context, kind string, values []string) error {
	markup := &tb.ReplyMarkup{}
	for i, v := range values {
		inlineRow(markup, tb.Btn{Text: truncateLabel(v), Data: fmt.Sprintf("promo:av:%d", i)})
	}
	inlineRow(markup,
		tb.Btn{Text: "↩ Back", Data: "promo:aback"},
		tb.Btn{Text: "❌ Cancel", Data: "promo:cancel"},
	)
	return c.Send("👥 *Audience — "+escapeMD(kind)+"*\n\nChoose one:", markup, tb.ModeMarkdown)
}

func (h *AdminHandler) promoBuyers(ctx context.Context, session map[string]string) (senderID string, buyers []services.Buyer, err error) {
	senderID, err = h.senderCompany(ctx)
	if err != nil {
		return "", nil, err
	}
	filter := services.AudienceFilter(session["audience"], session["aud_value"])
	buyers, err = h.supabase.ListBuyers(ctx, senderID, filter)
	return senderID, buyers, err
}

func (h *AdminHandler) renderPromoChannel(c tb.Context, session map[string]string) error {
	ctx := context.Background()
	_, buyers, err := h.promoBuyers(ctx, session)
	if err != nil {
		return c.Send("Could not count that audience.")
	}
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📱 SMS", Data: "promo:ch:sms"},
		tb.Btn{Text: "✈️ Telegram", Data: "promo:ch:telegram"},
	)
	inlineRow(markup, tb.Btn{Text: "📱✈️ Both (one per person)", Data: "promo:ch:both"})
	if h.cfg.ChannelPostingEnabled {
		inlineRow(markup, tb.Btn{Text: "📣 Post to channel", Data: "promo:ch:channel"})
	}
	inlineRow(markup, tb.Btn{Text: "❌ Cancel", Data: "promo:cancel"})
	if len(buyers) == 0 {
		return c.Send("📡 *Channel*\n\nNo contacts match that audience. "+
			"You can still post to the public channel without messaging anyone.",
			markup, tb.ModeMarkdown)
	}
	return c.Send(fmt.Sprintf("📡 *Channel*\n\n%d contacts match. How should they be reached?",
		len(buyers)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderPromoPreview(c tb.Context, session map[string]string) error {
	ctx := context.Background()
	senderID, buyers, err := h.promoBuyers(ctx, session)
	if err != nil {
		return c.Send("Could not count that audience.", promoCancelButton())
	}
	if session["channel"] != "channel" && len(buyers) == 0 {
		return c.Send("No contacts match that audience.", promoCancelButton())
	}
	company, err := h.supabase.LoadCompanyProfile(ctx, senderID)
	if err != nil {
		return c.Send("Could not load the sending organisation.")
	}

	ids := splitCSV(session["selected"])
	if !h.ownsApprovedProducts(ctx, session["importer"], ids) {
		return c.Send("One of those products is no longer approved. Start again.", promoCancelButton())
	}
	products, err := h.supabase.MedicinesByIDs(ctx, ids)
	if err != nil {
		return c.Send("Could not load those products.")
	}
	tmpl, err := h.supabase.EnsurePromotionTemplate(ctx)
	if err != nil {
		return c.Send("Could not prepare the promotion template.")
	}
	phone := ""
	if len(buyers) > 0 {
		phone = buyers[0].Phone
	}
	body, err := services.RenderTemplateContentForCompany(tmpl.Name, tmpl.Content,
		company.Name, phone, products)
	if err != nil {
		return c.Send("Could not render the preview: " + err.Error())
	}
	if runes := []rune(body); len(runes) > 2800 {
		body = string(runes[:2800]) + "…"
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "🚀 Send", Data: "promo:send"},
		tb.Btn{Text: "❌ Cancel", Data: "promo:cancel"},
	)
	audience := fmt.Sprintf("%d contacts (%s)", len(buyers), audienceLabel(session))
	if session["channel"] == "channel" {
		audience = "the public channel (the audience above is not messaged)"
	}
	return c.Send(fmt.Sprintf("👁 *Preview*\n\n*From:* %s\n*To:* %s\n*Channel:* %s\n\n```\n%s\n```",
		escapeMD(company.Name), escapeMD(audience),
		escapeMD(session["channel"]), body), markup, tb.ModeMarkdown)
}

func audienceLabel(session map[string]string) string {
	if session["audience"] == "all" || session["audience"] == "" {
		return "every opted-in contact"
	}
	return session["audience"] + ": " + session["aud_value"]
}

// ownsApprovedProducts re-checks the selection against the importer's current
// approved set. The catalogue can change between toggling and sending.
func (h *AdminHandler) ownsApprovedProducts(ctx context.Context, importerID string, ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	approved, err := h.supabase.PromotableProducts(ctx, importerID)
	if err != nil {
		return false
	}
	ok := map[string]bool{}
	for _, p := range approved {
		ok[p.ID] = true
	}
	for _, id := range ids {
		if !ok[id] {
			return false
		}
	}
	return true
}

func (h *AdminHandler) sendPromo(c tb.Context, session map[string]string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	senderID, buyers, err := h.promoBuyers(ctx, session)
	if err != nil {
		return c.Send("Could not build the audience: " + err.Error())
	}
	ids := splitCSV(session["selected"])
	if len(ids) == 0 {
		return c.Send("No products were selected.", promoCancelButton())
	}
	if !h.ownsApprovedProducts(ctx, session["importer"], ids) {
		return c.Send("A product is no longer approved. Nothing was sent.", promoCancelButton())
	}
	tmpl, err := h.supabase.EnsurePromotionTemplate(ctx)
	if err != nil || tmpl == nil {
		return c.Send("Could not prepare the promotion template.")
	}
	if session["channel"] == "channel" {
		return h.postPromoToChannel(c, session, senderID, tmpl, ids)
	}
	if len(buyers) == 0 {
		return c.Send("No contacts match that audience. Nothing was sent.", promoCancelButton())
	}
	if h.campaigns == nil {
		return c.Send("❌ The campaign sender is not configured.")
	}

	buyerIDs := make([]string, 0, len(buyers))
	for _, b := range buyers {
		buyerIDs = append(buyerIDs, b.ID)
	}

	camp := &services.Campaign{
		CompanyID:      senderID,
		TemplateID:     tmpl.ID,
		MedicineIDs:    ids,
		RecipientCount: len(buyerIDs),
		Status:         services.CampaignQueued,
	}
	if err := h.supabase.CreateCampaign(ctx, senderID, camp); err != nil {
		return c.Send("Could not record the campaign: " + err.Error())
	}
	queued, err := h.supabase.EnqueueCampaignRecipientsForBuyers(ctx, camp.ID, senderID, buyerIDs)
	if err != nil {
		return c.Send("Could not queue recipients: " + err.Error())
	}
	if queued == 0 {
		return c.Send("No recipient could be queued. Nothing was sent.", promoCancelButton())
	}
	channel := session["channel"]
	if channel == "" {
		channel = services.ChannelSMS
	}
	if err := h.supabase.SetCampaignChannel(ctx, camp.ID, channel); err != nil {
		return c.Send("Could not set the delivery channel.")
	}
	_ = h.fsm.ClearState(ctx, userID)

	company, err := h.supabase.LoadCompanyProfile(ctx, senderID)
	if err != nil {
		return c.Send("Campaign queued, but the sender name could not be loaded.")
	}
	shortID := services.ShortID(camp.ID)
	bodyFor, err := h.supabase.CampaignBodyRenderer(ctx, camp.ID)
	if err != nil {
		return c.Send("Campaign queued but not rendered: " + err.Error())
	}

	if err := c.Send(fmt.Sprintf("🚀 Dispatching *%d* message(s) from *%s*.\nCampaign `%s`\n\nI'll report when it finishes.",
		queued, escapeMD(company.Name), shortID), tb.ModeMarkdown); err != nil {
		return err
	}

	go func() {
		outcome, err := h.campaigns.SendCampaignConcurrent(context.Background(), camp.ID, bodyFor, h.cfg.QueueWorkers)
		if err != nil {
			_, _ = h.bot.Send(c.Chat(), "❌ Promotion `"+shortID+"` failed: "+err.Error(), tb.ModeMarkdown)
			return
		}
		if outcome.Deferred {
			_, _ = h.bot.Send(c.Chat(), fmt.Sprintf("🌙 Promotion `%s` is outside sending hours; it starts around %s.",
				shortID, outcome.DeferredUntil.Format("15:04")), tb.ModeMarkdown)
			return
		}
		_, _ = h.bot.Send(c.Chat(), fmt.Sprintf("✅ Promotion `%s`: %d sent · %d failed · %d skipped.",
			shortID, outcome.Sent, outcome.Failed, outcome.Skipped), tb.ModeMarkdown)
	}()
	return nil
}

// postPromoToChannel publishes once instead of staging per-contact messages.
func (h *AdminHandler) postPromoToChannel(c tb.Context, session map[string]string, senderID string,
	tmpl *services.Template, ids []string) error {
	if !h.cfg.ChannelPostingEnabled {
		return c.Send("📣 Channel posting is off.")
	}
	ctx := context.Background()
	company, err := h.supabase.LoadCompanyProfile(ctx, senderID)
	if err != nil {
		return c.Send("Could not load the sending organisation.")
	}
	products, err := h.supabase.MedicinesByIDs(ctx, ids)
	if err != nil {
		return c.Send("Could not load those products.")
	}
	body, err := services.RenderTemplateContentForCompany(tmpl.Name, tmpl.Content,
		company.Name, "", products)
	if err != nil {
		return c.Send("Could not render the post: " + err.Error())
	}
	targets, err := h.channelTargets(ctx, senderID)
	if err != nil {
		return c.Send("❌ No channel is configured. Add the bot to a channel as an administrator.")
	}
	if len(targets) == 0 {
		return c.Send("📣 No active channel targets. Resume one in /channel first.")
	}
	batchID, err := services.NewChannelBatchID()
	if err != nil {
		return c.Send("Could not create a post batch: " + err.Error())
	}
	poster := services.NewChannelPoster(h.supabase, h.telegram)
	card := services.ChannelCard{Text: body, Caption: body}
	var posted, failed, records []string
	for _, target := range targets {
		messageID, _, err := poster.PostCard(ctx, target, ids, card, batchID, c.Sender().ID)
		if err != nil {
			if messageID != 0 {
				posted = append(posted, fmt.Sprintf("%s (message %d)", channelTargetTitle(target), messageID))
				records = append(records, fmt.Sprintf("%s: posted but not recorded: %v", channelTargetTitle(target), err))
			} else {
				failed = append(failed, fmt.Sprintf("%s: %v", channelTargetTitle(target), err))
			}
			continue
		}
		posted = append(posted, fmt.Sprintf("%s (message %d)", channelTargetTitle(target), messageID))
	}
	_ = h.fsm.ClearState(ctx, c.Sender().ID)
	if len(posted) == 0 {
		return c.Send("❌ Channel post failed.\n\n"+strings.Join(failed, "\n"), promoDoneButton())
	}
	msg := fmt.Sprintf("✅ Posted to %d of %d destination(s).\n\n%s",
		len(posted), len(targets), strings.Join(posted, "\n"))
	if len(failed) > 0 {
		msg += "\n\nFailed:\n" + strings.Join(failed, "\n")
	}
	if len(records) > 0 {
		msg += "\n\n" + strings.Join(records, "\n")
	}
	return c.Send(msg, promoDoneButton())
}

func promoDoneButton() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "🏠 Dashboard", Data: dashHome})
	return m
}

func promoCancelButton() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "❌ Cancel", Data: "promo:cancel"})
	return m
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func toggleCSV(list, id string) string {
	items := splitCSV(list)
	out := make([]string, 0, len(items)+1)
	found := false
	for _, it := range items {
		if it == id {
			found = true
			continue
		}
		out = append(out, it)
	}
	if !found {
		out = append(out, id)
	}
	return strings.Join(out, ",")
}

// handlePromoCommand is a keyboard-free way to start the same composer.
func (h *AdminHandler) handlePromoCommand(c tb.Context) error {
	ctx := context.Background()
	_ = h.fsm.ClearState(ctx, c.Sender().ID)
	if err := h.savePromo(ctx, c.Sender().ID, map[string]string{"step": "importer"}); err != nil {
		return c.Send("Could not start the composer.")
	}
	return h.renderPromoImporters(c)
}
