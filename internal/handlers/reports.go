package handlers

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Reports read the delivery ledger and the customer timeline; they never
// recount anything from the message text.

func (h *AdminHandler) handleReportCommand(c tb.Context) error {
	args := args(c)
	if len(args) == 0 {
		return h.renderReports(c)
	}
	return h.renderReport(c, args[0])
}

// handleReportCallback serves rep:<short> from the reports list.
func (h *AdminHandler) handleReportCallback(c tb.Context, data string) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	ref := strings.TrimPrefix(data, "rep:")
	return h.renderReport(c, ref)
}

func (h *AdminHandler) renderReports(c tb.Context) error {
	ctx := context.Background()
	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return c.Send("Could not load campaigns.")
	}
	ids := make([]string, 0, len(companies))
	for _, co := range companies {
		ids = append(ids, co.ID)
	}
	campaigns, err := h.supabase.ListRecentCampaigns(ctx, ids, 15)
	if err != nil {
		return c.Send("Could not load campaigns.")
	}
	if len(campaigns) == 0 {
		return c.Send("No campaigns yet.", promoCancelButton())
	}

	markup := &tb.ReplyMarkup{}
	for _, camp := range campaigns {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(fmt.Sprintf("%s · %s · %s", camp.CompanyName, services.ShortID(camp.ID), camp.Status)),
			Data: "rep:" + services.ShortID(camp.ID),
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "👥 Leads", Data: "dash:leads"},
		tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
	)
	return c.Send("📊 *Reports*\n\nPick a campaign to see delivery and engagement.",
		markup, tb.ModeMarkdown)
}

// handleDashboardLeads is the dashboard's "Leads" cell.
func (h *AdminHandler) handleDashboardLeads(c tb.Context) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.handleLeads(c)
}

func (h *AdminHandler) handleLeads(c tb.Context) error {
	leads, err := h.supabase.RecentLeads(context.Background(), 20)
	if err != nil {
		return c.Send("Could not load leads.")
	}
	if len(leads) == 0 {
		return c.Send("No leads or replies yet.", promoCancelButton())
	}

	var b strings.Builder
	b.WriteString("👥 *Recent leads*\n\n")
	for _, l := range leads {
		who := l.BuyerName
		if who == "" {
			who = l.Phone
		}
		b.WriteString(fmt.Sprintf("• *%s* — %s\n  %s · %s · %s\n",
			escapeMD(who), escapeMD(leadLabel(l.EventType)),
			escapeMD(l.CompanyName), escapeMD(l.Phone),
			l.CreatedAt.UTC().Format("02 Jan 15:04")))
	}
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📊 Reports", Data: "dash:report"},
		tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
	)
	return c.Send(b.String(), markup, tb.ModeMarkdown)
}

func leadLabel(eventType string) string {
	switch eventType {
	case services.EventQuoteRequested:
		return "quote requested"
	case services.EventCallbackRequested:
		return "callback requested"
	case services.EventInterest:
		return "interested"
	case services.EventReplyReceived:
		return "replied"
	case services.EventConsentWithdrawn:
		return "opted out"
	default:
		return eventType
	}
}

func (h *AdminHandler) renderReport(c tb.Context, ref string) error {
	ctx := context.Background()
	campaignID, err := h.supabase.ResolveCampaign(ctx, ref)
	if err != nil {
		return c.Send("No campaign with that id.", promoCancelButton())
	}
	r, err := h.supabase.CampaignReport(ctx, campaignID)
	if err != nil {
		return c.Send("Could not load that report.")
	}

	events := make([]string, 0, 4)
	for _, eventType := range []string{
		services.EventQuoteRequested, services.EventCallbackRequested,
		services.EventInterest, services.EventReplyReceived,
	} {
		if n := r.Events[eventType]; n > 0 {
			events = append(events, fmt.Sprintf("%s: %d", leadLabel(eventType), n))
		}
	}
	if len(events) == 0 {
		events = []string{"none yet"}
	}

	text := fmt.Sprintf("📊 *Campaign %s*\n\n"+
		"*From:* %s\n*Status:* %s · *Channel:* %s\n"+
		"*Created:* %s\n\n"+
		"*Delivery*\n"+
		"Total: %d · Sent: %d · Delivered: %d\n"+
		"Queued: %d · Failed: %d · Unknown: %d\n\n"+
		"*Engagement*\n"+
		"Leads: %d · Replies: %d · Opt-outs: %d\n%s",
		escapeMD(r.ShortID), escapeMD(r.CompanyName), escapeMD(r.Status), escapeMD(r.Channel),
		r.CreatedAt.UTC().Format("02 Jan 2006 15:04"),
		r.Progress.Total, r.Progress.Sent, r.Progress.Delivered,
		r.Progress.Pending, r.Progress.Failed, r.Progress.Unknown,
		r.Leads, r.Replies, r.OptOuts, escapeMD(strings.Join(events, " · ")))

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "👥 Leads", Data: "dash:leads"},
		tb.Btn{Text: "📊 Reports", Data: "dash:report"},
		tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
	)
	return c.Send(text, markup, tb.ModeMarkdown)
}

// SendDigest builds and delivers today's summary. force skips the once-a-day
// check so /digest can be used for a smoke test.
func (h *AdminHandler) SendDigest(ctx context.Context, force bool) error {
	if !h.cfg.AdminDigestEnabled && !force {
		return nil
	}
	if !force {
		due, err := h.supabase.DigestDue(ctx, time.Now())
		if err != nil || !due {
			return err
		}
	}
	since := time.Now().Add(-24 * time.Hour)
	if last, err := h.supabase.LastDigestAt(ctx); err == nil && last != nil && !force {
		since = *last
	}
	d, err := h.supabase.BuildDigest(ctx, since)
	if err != nil {
		return err
	}

	var b strings.Builder
	b.WriteString("☀️ *Daily summary*\n\n")
	fmt.Fprintf(&b, "⏳ Pending approvals: *%d*\n", d.PendingApprovals)
	fmt.Fprintf(&b, "🏭 Importers needing an update: *%d*\n", d.StaleImporterCount)
	if len(d.StaleImporters) > 0 {
		fmt.Fprintf(&b, "   %s\n", escapeMD(strings.Join(d.StaleImporters, ", ")))
	}
	fmt.Fprintf(&b, "👥 Wholesalers not on Telegram: *%d*\n", d.UnlinkedWholesalers)
	fmt.Fprintf(&b, "🔔 New leads: *%d*\n", d.NewLeads)
	fmt.Fprintf(&b, "🚫 Opt-outs: *%d*\n", d.OptOuts)

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "👥 Leads", Data: "dash:leads"},
		tb.Btn{Text: "📊 Reports", Data: "dash:report"},
	)

	for _, chatID := range h.cfg.AdminChatIDs() {
		if _, err := h.bot.Send(tb.ChatID(chatID), b.String(), markup, tb.ModeMarkdown); err != nil {
			return err
		}
	}
	if err := h.supabase.RecordDigest(ctx, d); err != nil {
		return err
	}
	log.Printf("digest: sent (pending=%d stale=%d unlinked=%d leads=%d optouts=%d)",
		d.PendingApprovals, d.StaleImporterCount, d.UnlinkedWholesalers, d.NewLeads, d.OptOuts)
	return nil
}

// StartDigestScheduler runs the in-process daily digest. Free Render has no
// cron, so the process checks itself; the audit row makes it once per UTC day
// across restarts.
func (h *AdminHandler) StartDigestScheduler(ctx context.Context) {
	if !h.cfg.AdminDigestEnabled {
		return
	}
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		if err := h.SendDigest(ctx, false); err != nil {
			log.Printf("digest: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *AdminHandler) handleDigestCommand(c tb.Context) error {
	if err := h.SendDigest(context.Background(), true); err != nil {
		return c.Send("Could not send the digest: " + err.Error())
	}
	return c.Send("✅ Digest sent to the admin chats.")
}
