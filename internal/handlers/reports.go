package handlers

import (
	"bytes"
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
		return h.renderOrgReportPicker(c, 0)
	}
	return h.renderReport(c, args[0])
}

func (h *AdminHandler) handleReportCallback(c tb.Context, data string) error {
	payload := strings.TrimPrefix(data, "rep:")
	switch {
	case payload == "campaigns":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderCampaignReports(c)
	case strings.HasPrefix(payload, "orgs:"):
		offset := services.ParseIntDefault(strings.TrimPrefix(payload, "orgs:"), 0)
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgReportPicker(c, offset)
	case strings.HasPrefix(payload, "r:"):
		short := strings.TrimPrefix(payload, "r:")
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgRangePicker(c, short)
	case strings.HasPrefix(payload, "o:"):
		parts := strings.Split(strings.TrimPrefix(payload, "o:"), ":")
		if len(parts) != 2 {
			return c.Respond(&tb.CallbackResponse{Text: "Bad report link", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgReport(c, parts[0], parts[1])
	case strings.HasPrefix(payload, "csv:"):
		parts := strings.Split(strings.TrimPrefix(payload, "csv:"), ":")
		if len(parts) != 2 {
			return c.Respond(&tb.CallbackResponse{Text: "Bad report link", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.sendOrgReportCSV(c, parts[0], parts[1])
	default:
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderReport(c, payload)
	}
}

func (h *AdminHandler) renderCampaignReports(c tb.Context) error {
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
		tb.Btn{Text: "🏢 Organisations", Data: "rep:orgs:0"},
		tb.Btn{Text: "👥 Leads", Data: "dash:leads"},
		tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
	)
	return c.Send("📊 *Campaign reports*\n\nPick a campaign to see delivery and engagement.",
		markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderOrgReportPicker(c tb.Context, offset int) error {
	if offset < 0 {
		offset = 0
	}
	page, err := h.supabase.FindCompanies(context.Background(), services.CompanyQuery{
		IncludeSuspended: true,
		Offset:           offset,
		Limit:            services.DefaultPageSize,
	})
	if err != nil {
		return c.Send("Could not load organisations.", errorButtons(dashReport), tb.ModeMarkdown)
	}
	if page.Empty() {
		if offset > 0 {
			return h.renderOrgReportPicker(c, 0)
		}
		return c.Send("🏢 No organisations yet.", nextStepHint("🏠 Dashboard", dashHome), tb.ModeMarkdown)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📊 *Organisation reports* — %s\n\n", page.Range())
	b.WriteString("Pick an organisation to see delivery, lead and channel activity.\n\n")
	b.WriteString("_Revenue is not available: there is no order or payment data._")

	markup := &tb.ReplyMarkup{}
	for _, org := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(org.Name),
			Data: "rep:r:" + services.ShortID(org.ID),
		})
	}
	prev := max(0, offset-services.DefaultPageSize)
	next := offset + services.DefaultPageSize
	var nav []tb.Btn
	if page.HasPrev() {
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: fmt.Sprintf("rep:orgs:%d", prev)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: fmt.Sprintf("rep:orgs:%d", next)})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup,
		tb.Btn{Text: "📊 Campaign reports", Data: "rep:campaigns"},
		homeButton(),
	)
	return SendChunked(c, b.String(), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderOrgRangePicker(c tb.Context, short string) error {
	comp, err := h.supabase.ResolveCompany(context.Background(), short)
	if err != nil {
		return c.Send("No organisation with that id.", errorButtons(dashReport), tb.ModeMarkdown)
	}
	markup := &tb.ReplyMarkup{}
	for _, r := range services.ReportRangeOptions() {
		inlineRow(markup, tb.Btn{
			Text: r.Label,
			Data: "rep:o:" + services.ShortID(comp.ID) + ":" + r.Key,
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "↩ Organisations", Data: "rep:orgs:0"},
		tb.Btn{Text: "📊 Campaign reports", Data: "rep:campaigns"},
	)
	inlineRow(markup, homeButton())
	return c.Send(fmt.Sprintf("📊 *Report — %s*\n\nChoose a period.", escapeMD(comp.Name)),
		markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderOrgReport(c tb.Context, short, rangeKey string) error {
	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, short)
	if err != nil {
		return c.Send("No organisation with that id.", errorButtons(dashReport), tb.ModeMarkdown)
	}
	report, err := h.supabase.OrgReportFor(ctx, comp.ID, rangeKey, time.Now())
	if err != nil {
		return c.Send("Could not load that report.", errorButtons(dashReport), tb.ModeMarkdown)
	}
	return c.Send(orgReportText(report), orgReportMarkup(short, rangeKey), tb.ModeMarkdown)
}

func (h *AdminHandler) sendOrgReportCSV(c tb.Context, short, rangeKey string) error {
	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, short)
	if err != nil {
		return c.Send("No organisation with that id.")
	}
	report, err := h.supabase.OrgReportFor(ctx, comp.ID, rangeKey, time.Now())
	if err != nil {
		return c.Send("Could not load that report.")
	}
	data, err := services.OrgReportCSV(report)
	if err != nil {
		return c.Send("Could not build the CSV: " + err.Error())
	}
	doc := &tb.Document{
		File:     tb.FromReader(bytes.NewReader(data)),
		FileName: fmt.Sprintf("report-%s-%s.csv", services.ShortID(comp.ID), report.Range.Key),
		MIME:     "text/csv",
		Caption:  fmt.Sprintf("Organisation report — %s — %s", comp.Name, report.Range.Label),
	}
	return c.Send(doc)
}

func orgReportText(r *services.OrgReport) string {
	status := r.Status
	if status == "" {
		status = "unknown"
	}
	since := "all time"
	if r.Since != nil {
		since = "since " + r.Since.UTC().Format("02 Jan 2006")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📊 *Report — %s*\n\n", escapeMD(r.CompanyName))
	fmt.Fprintf(&b, "Period: *%s* (%s)\n", escapeMD(r.Range.Label), escapeMD(since))
	fmt.Fprintf(&b, "Status: %s · Type: %s\n\n", escapeMD(status),
		escapeMD(services.OrgTypeLabel(r.OrgType)))

	b.WriteString("*Delivery*\n")
	fmt.Fprintf(&b, "Campaigns: %d · Recipients: %d\n", r.Campaigns, r.Progress.Total)
	fmt.Fprintf(&b, "Delivered: %d · Sent: %d · Failed: %d\n",
		r.Progress.Delivered, r.Progress.Sent, r.Progress.Failed)
	fmt.Fprintf(&b, "Queued: %d · Unknown: %d", r.Progress.Pending, r.Progress.Unknown)
	if other := r.OtherDeliveries(); other > 0 {
		fmt.Fprintf(&b, " · Other: %d", other)
	}
	b.WriteString("\n\n")

	b.WriteString("*Engagement*\n")
	fmt.Fprintf(&b, "Leads: %d · Replies: %d · Opt-outs: %d\n\n",
		r.Leads, r.Replies, r.OptOuts)

	b.WriteString("*Activity*\n")
	fmt.Fprintf(&b, "Licence documents: %d · Channel posts: %d\n\n",
		r.Licences, r.ChannelPosts)
	b.WriteString("_Revenue is not available: there is no order or payment data._")
	return b.String()
}

func orgReportMarkup(short, rangeKey string) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📄 CSV", Data: "rep:csv:" + short + ":" + rangeKey},
		tb.Btn{Text: "🔄 Change range", Data: "rep:r:" + short},
	)
	inlineRow(markup,
		tb.Btn{Text: "🏢 Organisations", Data: "rep:orgs:0"},
		tb.Btn{Text: "📊 Campaign reports", Data: "rep:campaigns"},
	)
	inlineRow(markup, homeButton())
	return markup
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
		tb.Btn{Text: "📊 Campaigns", Data: "rep:campaigns"},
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
