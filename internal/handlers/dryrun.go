package handlers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The dry run.
//
// Every send costs money and reaches a real person. Showing what a campaign
// would do -- how many, at what cost, through which channel, and who would be
// held back -- before committing to it is the difference between a campaign and a
// mistake.

// DryRunReport is the outcome of previewing a campaign.
type DryRunReport struct {
	Company      *services.Company
	Channel      string
	Total        int
	SMS          int
	Telegram     int
	Suppressed   []services.Suppression
	OnTelegram   int
	Samples      []string
	QuietAllowed bool
	ResumesAt    time.Time
	BudgetLeft   int
}

// SuppressedTotal is how many recipients would be held back.
func (r *DryRunReport) SuppressedTotal() int {
	total := 0
	for _, s := range r.Suppressed {
		total += s.Count
	}
	return total
}

// handleDryRun previews a campaign without sending anything.
func (h *AdminHandler) handleDryRun(c tb.Context) error {
	ctx := context.Background()

	company, medicines, tmpl, _, err := h.resolveDryRun(c, ctx)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	channel := services.ChannelSMS
	if a := args(c); len(a) > 1 {
		if channel, err = services.NormaliseChannel(a[1]); err != nil {
			return c.Send("❌ " + err.Error())
		}
	}

	report := &DryRunReport{Company: company, Channel: channel}

	// Recipients as they would be selected, then the policy applied so the
	// suppressed count is the real one rather than an estimate.
	buyers, err := h.supabase.ListBuyers(ctx, company.ID, recipientFilter(dryRunFilter(c)))
	if err != nil {
		return c.Send("Could not load recipients.")
	}
	report.Total = len(buyers)

	candidates := make([]services.CampaignMessage, 0, len(buyers))
	for _, b := range buyers {
		candidates = append(candidates, services.CampaignMessage{
			PhoneNumber: b.Phone,
			BuyerID:     b.ID,
		})
	}

	policy, err := h.supabase.LoadSendPolicy(ctx, company.ID)
	if err == nil {
		filtered, ferr := h.supabase.ApplySendPolicy(ctx, policy, "", candidates, time.Now())
		if ferr == nil {
			report.Suppressed = filtered.Suppressed
			report.Total = len(filtered.Eligible)
			candidates = filtered.Eligible
		}
		report.QuietAllowed, _ = policy.WithinQuietHours(time.Now())
		if !report.QuietAllowed {
			report.ResumesAt, _ = policy.QuietWindow(time.Now())
		}
	}

	// Channel split, resolved the same way the sender would resolve it.
	tgRecipients, tgSuppressed, err := h.supabase.TelegramCampaignRecipients(ctx, company.ID, nil)
	if err == nil {
		byPhone := map[string]int64{}
		for _, t := range tgRecipients {
			byPhone[t.Phone] = t.ChatID
		}
		report.Telegram = len(byPhone)
		report.OnTelegram = len(byPhone)
		for reason, n := range tgSuppressed {
			report.Suppressed = append(report.Suppressed, services.Suppression{Reason: reason, Count: n})
		}
		_ = tgSuppressed
	}
	report.SMS = report.Total - report.OnTelegram
	if report.SMS < 0 {
		report.SMS = 0
	}

	// A few rendered samples, because "12,000 messages" says nothing about
	// whether the wording is right.
	for i, b := range buyers {
		if i >= 3 {
			break
		}
		report.Samples = append(report.Samples, renderBuyer(company, b, medicines, tmpl))
	}

	// The shared budget is what a real send would draw on, so the dry run reads
	// the same one rather than recomputing an allowance that does not exist.
	report.BudgetLeft = h.dailyBudget().Remaining()

	return c.Send(h.renderDryRun(report), tb.ModeMarkdown)
}

// dailyBudget returns the process-wide sending allowance, so a dry run reports
// what a send would actually have available.
func (h *AdminHandler) dailyBudget() *services.DailyBudget {
	return services.NewCampaignSender(h.supabase, nil, services.SenderConfig{
		PerSecond:  h.cfg.QueuePerSecond,
		PauseEvery: h.cfg.QueuePauseEvery,
		PauseFor:   time.Duration(h.cfg.QueuePauseSecs) * time.Second,
		DailyMax:   h.cfg.DailyMax,
		MaxRetries: 3,
	}).DailyBudget()
}

// resolveDryRun finds the organisation and products a dry run targets.
func (h *AdminHandler) resolveDryRun(c tb.Context, ctx context.Context) (*services.Company, []services.Medicine, *services.Template, []services.Buyer, error) {
	a := args(c)
	if len(a) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("Usage: `/dryrun <org> [channel] [all|region:<r>|tag:<t>]`")
	}

	company, err := h.supabase.ResolveCompany(ctx, a[0])
	if err != nil {
		found, searchErr := h.supabase.FindCompanies(ctx, services.CompanyQuery{
			Search: a[0], Offset: 0, Limit: 1,
		})
		if searchErr != nil || found.Empty() {
			return nil, nil, nil, nil, fmt.Errorf("no organisation matches %q", a[0])
		}
		company = &services.Company{ID: found.Items[0].ID, Name: found.Items[0].Name}
	}

	medicines, err := h.supabase.ListMedicines(ctx, company.ID, services.MaxCatalogueLoad)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(medicines) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("%s has no products to promote", company.Name)
	}

	// The first available template: a dry run has to render something, and an
	// operator previewing a catalogue is previewing its wording too.
	tmpl, err := h.supabase.TemplateForCampaign(ctx, nil, company.Name)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if tmpl == nil {
		available, _ := h.supabase.ListAllTemplates(ctx)
		if len(available) == 0 {
			return nil, nil, nil, nil, fmt.Errorf("no message template is configured")
		}
		tmpl = &available[0]
	}

	return company, medicines, tmpl, nil, nil
}

// dryRunFilter reads an optional region/tag filter from the arguments.
func dryRunFilter(c tb.Context) string {
	a := args(c)
	if len(a) < 3 {
		return ""
	}
	return strings.Join(a[2:], ",")
}

func (h *AdminHandler) renderDryRun(r *DryRunReport) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔍 *Dry run* — %s\n\n", r.Company.Name)
	fmt.Fprintf(&sb, "Channel: *%s*\n", r.Channel)
	fmt.Fprintf(&sb, "Would send: *%d*\n", r.Total)
	if r.OnTelegram > 0 {
		fmt.Fprintf(&sb, "  • Telegram: *%d*\n", r.OnTelegram)
	}
	if r.SMS > 0 {
		fmt.Fprintf(&sb, "  • SMS: *%d*\n", r.SMS)
	}

	if total := r.SuppressedTotal(); total > 0 {
		fmt.Fprintf(&sb, "\n*%d* would be held back:\n", total)
		for _, s := range r.Suppressed {
			fmt.Fprintf(&sb, "  • %d — %s\n", s.Count, s.Reason)
		}
	}

	if !r.QuietAllowed && !r.ResumesAt.IsZero() {
		fmt.Fprintf(&sb, "\n🌙 Outside sending hours. The campaign would wait until %s.",
			r.ResumesAt.Format("15:04 02 Jan"))
	}

	if r.BudgetLeft >= 0 {
		fmt.Fprintf(&sb, "\nDaily budget remaining: *%d*", r.BudgetLeft)
		if r.Total > r.BudgetLeft {
			fmt.Fprintf(&sb, "\n⚠️ More than the budget allows: the campaign would pause part-way and resume tomorrow.")
		}
	}

	if len(r.Samples) > 0 {
		sb.WriteString("\n\n*Sample messages:*\n")
		for i, sample := range r.Samples {
			if i >= 2 {
				break
			}
			fmt.Fprintf(&sb, "```\n%s\n```\n", truncate(sample, 320))
		}
	}

	sb.WriteString("\n_Nothing was sent. Use `/compose` to send._")
	return sb.String()
}
