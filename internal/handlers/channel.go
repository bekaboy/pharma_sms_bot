package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Channel posting: publish approved importer products to the operator's
// Telegram channel.
//
// The flow is button-only: pick an importer, toggle products, preview, post.
// The body is generated from the product rows so the channel cannot advertise a
// draft or a product whose importer paused promotions.

func (h *AdminHandler) handleChannelCommand(c tb.Context) error {
	if !h.cfg.ChannelPostingEnabled {
		return c.Send("📣 Channel posting is off.\n\n" +
			"Add the bot to the channel as an administrator, then set CHANNEL_POSTING_ENABLED=true.")
	}
	return h.renderChannelStart(c)
}

// senderCompany resolves the organisation that owns campaigns and channel
// posts: SENDER_ORG_ID when set, otherwise the non-wholesaler with the largest
// contact audience.
func (h *AdminHandler) senderCompany(ctx context.Context) (string, error) {
	if id := strings.TrimSpace(h.cfg.SenderOrgID); id != "" {
		profile, err := h.supabase.LoadCompanyProfile(ctx, id)
		if err != nil {
			return "", fmt.Errorf("SENDER_ORG_ID %s: %w", id, err)
		}
		if !services.ValidSenderOrgType(profile.OrgType) {
			return "", fmt.Errorf("SENDER_ORG_ID %s has org_type %q; campaigns must be owned by the operator or a distributor", id, profile.OrgType)
		}
		return id, nil
	}
	return h.supabase.SenderCompanyID(ctx)
}

func (h *AdminHandler) renderChannelStart(c tb.Context) error {
	ctx := context.Background()

	companyID, err := h.senderCompany(ctx)
	if err != nil {
		return c.Send("❌ No sending organisation found. Create an organisation first, or set SENDER_ORG_ID.")
	}

	target, err := h.supabase.ResolveChannel(ctx, companyID, h.cfg.TelegramChannelID)
	if err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("📣 No channel configured.\n\n" +
				"Create a channel, add this bot as an administrator, then set TELEGRAM_CHANNEL_ID " +
				"to its numeric id (-100...). A @username is not accepted because it can be renamed.")
		}
		return c.Send("Could not load the channel. Please try again.")
	}

	title, err := h.telegram.ChannelTitle(ctx, target.ChatID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ Cannot reach channel `%d`.\n\n"+
			"Add the bot to the channel as an administrator and check TELEGRAM_CHANNEL_ID.",
			target.ChatID), tb.ModeMarkdown)
	}
	target.Title = title

	promoters, err := h.supabase.ListPromoters(ctx)
	if err != nil {
		return c.Send("Could not load importers. Please try again.")
	}
	if len(promoters) == 0 {
		return c.Send("📣 *No products to post yet.*\n\n"+
			"An importer needs an approved product before it can appear in the channel.",
			tb.ModeMarkdown)
	}

	_ = h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, map[string]string{
		"channel_company": target.CompanyID,
		"channel_chat":    strconv.FormatInt(target.ChatID, 10),
		"channel_title":   target.Title,
	}, 0)

	markup := &tb.ReplyMarkup{}
	for _, p := range promoters {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(fmt.Sprintf("%s (%d)", p.Name, p.Approved)),
			Data: "chn:i:" + p.CompanyID,
		})
	}
	inlineRow(markup, tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"})

	return c.Send(fmt.Sprintf("📣 *Channel:* %s\n\nPick the importer whose products to post.",
		escapeMD(target.Title)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderChannelProducts(c tb.Context, importerID string) error {
	ctx := context.Background()

	offers, err := h.supabase.ListApprovedOffers(ctx, importerID, 20)
	if err != nil || len(offers) == 0 {
		return c.Send("That importer has no approved products right now.")
	}

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	// Switching importer starts a fresh selection; keeping the old ids would
	// silently mix two catalogues into one post.
	if state.Data["channel_importer"] != importerID {
		state.Data["channel_importer"] = importerID
		state.Data["channel_medicines"] = ""
	}
	if state.Data["channel_body"] != "" {
		state.Data["channel_body"] = ""
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save your selection. Please try again.")
	}

	selected := channelSelected(state.Data["channel_medicines"])
	markup := &tb.ReplyMarkup{}
	for _, o := range offers {
		mark := "◻"
		if selected[o.MedicineID] {
			mark = "✅"
		}
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(mark + " " + o.Name),
			Data: "chn:t:" + o.MedicineID,
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "Preview ▶", Data: "chn:done"},
		tb.Btn{Text: "↩ Importers", Data: "chn:list"},
	)
	inlineRow(markup, tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"})

	return c.Send(fmt.Sprintf("📦 *%s*\n\nTap products to include them (%d selected).",
		escapeMD(offers[0].CompanyName), len(selected)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) toggleChannelProduct(c tb.Context, medicineID string) error {
	ctx := context.Background()

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	if state.Data["channel_importer"] == "" {
		return c.Send("Pick an importer first.")
	}

	selected := channelSelected(state.Data["channel_medicines"])
	if selected[medicineID] {
		delete(selected, medicineID)
	} else {
		selected[medicineID] = true
	}
	ids := make([]string, 0, len(selected))
	for id := range selected {
		ids = append(ids, id)
	}
	state.Data["channel_medicines"] = strings.Join(ids, ",")
	state.Data["channel_body"] = ""
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save your selection. Please try again.")
	}

	return h.renderChannelProducts(c, state.Data["channel_importer"])
}

func (h *AdminHandler) previewChannelPost(c tb.Context) error {
	ctx := context.Background()

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	importerID := state.Data["channel_importer"]
	selected := channelSelected(state.Data["channel_medicines"])
	if importerID == "" || len(selected) == 0 {
		return c.Send("Pick at least one product first.")
	}

	offers, err := h.supabase.ListApprovedOffers(ctx, importerID, 20)
	if err != nil {
		return c.Send("Could not load the products. Please try again.")
	}

	var chosen []services.Offer
	for _, o := range offers {
		if selected[o.MedicineID] {
			chosen = append(chosen, o)
		}
	}
	if len(chosen) == 0 {
		return c.Send("Those products are no longer approved. Pick again.")
	}

	body := renderChannelBody(chosen)
	state.Data["channel_body"] = body
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save the preview. Please try again.")
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📣 Post now", Data: "chn:post"},
		tb.Btn{Text: "✏️ Change products", Data: "chn:back"},
	)
	inlineRow(markup, tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"})

	return c.Send(fmt.Sprintf("*Preview* — %s\n\n%s", escapeMD(state.Data["channel_title"]), body),
		markup, tb.ModeMarkdown)
}

func (h *AdminHandler) postChannelPost(c tb.Context) error {
	ctx := context.Background()

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}

	chatID, err := strconv.ParseInt(state.Data["channel_chat"], 10, 64)
	if err != nil || chatID == 0 {
		return c.Send("The channel destination is missing. Start again with /channel.")
	}
	companyID := state.Data["channel_company"]
	title := state.Data["channel_title"]
	body := state.Data["channel_body"]
	selected := channelSelected(state.Data["channel_medicines"])
	if companyID == "" || body == "" || len(selected) == 0 {
		return c.Send("There is nothing to post. Start again with /channel.")
	}

	ids := make([]string, 0, len(selected))
	for id := range selected {
		ids = append(ids, id)
	}

	poster := services.NewChannelPoster(h.supabase, h.telegram)
	messageID, postID, err := poster.Post(ctx, services.ChannelTarget{
		CompanyID: companyID,
		ChatID:    chatID,
		Title:     title,
	}, ids, body, c.Sender().ID)
	if err != nil {
		if messageID != 0 {
			// The channel post is live even though the row is missing; tell the
			// operator rather than inviting a second post.
			return c.Send(fmt.Sprintf("⚠️ Posted, but the record could not be saved: %v", err))
		}
		return c.Send(fmt.Sprintf("❌ Could not post: %v", err))
	}

	_ = h.fsm.ClearState(ctx, c.Sender().ID)
	return c.Send(fmt.Sprintf("✅ Posted to %s.\n\nMessage id: %d\nRecord: %s",
		titleOr(title), messageID, postID))
}

func (h *AdminHandler) cancelChannelPost(c tb.Context) error {
	_ = h.fsm.ClearState(context.Background(), c.Sender().ID)
	return c.Send("Channel post cancelled.", dashboardMarkup(false, false))
}

// handleChannelCallback routes the chn: namespace.
func (h *AdminHandler) handleChannelCallback(c tb.Context, data string) error {
	switch {
	case data == "chn:list":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelStart(c)
	case data == "chn:cancel":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.cancelChannelPost(c)
	case data == "chn:done":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.previewChannelPost(c)
	case data == "chn:back":
		ctx := context.Background()
		state, _ := h.fsm.GetState(ctx, c.Sender().ID)
		if state == nil || state.Data["channel_importer"] == "" {
			return h.renderChannelStart(c)
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelProducts(c, state.Data["channel_importer"])
	case data == "chn:post":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.postChannelPost(c)
	case strings.HasPrefix(data, "chn:i:"):
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelProducts(c, strings.TrimPrefix(data, "chn:i:"))
	case strings.HasPrefix(data, "chn:t:"):
		return h.toggleChannelProduct(c, strings.TrimPrefix(data, "chn:t:"))
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

func channelSelected(csv string) map[string]bool {
	out := map[string]bool{}
	for _, id := range strings.Split(csv, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	return out
}

func renderChannelBody(offers []services.Offer) string {
	company := offers[0].CompanyName
	var b strings.Builder
	fmt.Fprintf(&b, "🏷 *Pharmacy offers* — %s\n\n", escapeMD(company))
	for _, o := range offers {
		fmt.Fprintf(&b, "• *%s*", escapeMD(o.Name))
		if o.Price > 0 {
			fmt.Fprintf(&b, " — %.2f ETB", o.Price)
		}
		if o.BulkPrice > 0 {
			fmt.Fprintf(&b, " (bulk %.2f)", o.BulkPrice)
		}
		if o.UnitsPerBox > 0 {
			fmt.Fprintf(&b, " · %d/box", o.UnitsPerBox)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nOrder through your supplier.")
	return b.String()
}

func titleOr(title string) string {
	if strings.TrimSpace(title) == "" {
		return "the channel"
	}
	return title
}
