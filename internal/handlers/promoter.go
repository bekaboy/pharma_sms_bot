package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/config"
	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	"github.com/httpsms/telegram-bot/internal/templates"
	tb "gopkg.in/telebot.v4"
)

type PromoterHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
	httpsms  *services.HTTPSMSClient
	allowed  map[int64]bool
	cfg      config.Config
	// telegram and r2 enable the direct-message channel: the sender delivers
	// them, and r2 supplies the public base for product images.
	telegram *services.TelegramSender
	r2       *services.R2Client
	// admin renders the dashboard instead, so an operator who taps a leftover
	// promoter button lands somewhere useful rather than in a flow that is not
	// theirs. telebot keeps one handler per button text, so this cannot be done
	// by registering the button twice.
	admin *AdminHandler
}

// WithAdminHandler attaches the dashboard used to redirect operators.
func (h *PromoterHandler) WithAdminHandler(a *AdminHandler) *PromoterHandler {
	h.admin = a
	return h
}

// Sender exposes the configured campaign sender so the admin composer uses
// exactly the same pacing, channel routing and billing behaviour as /compose.
func (h *PromoterHandler) Sender() *services.CampaignSender {
	return h.newSender()
}

func NewPromoterHandler(bot *tb.Bot, supabase *services.SupabaseClient, fsm *fsm.Manager, httpsms *services.HTTPSMSClient, allowed map[int64]bool, cfg config.Config, telegram *services.TelegramSender, r2 *services.R2Client) *PromoterHandler {
	return &PromoterHandler{
		bot:      bot,
		supabase: supabase,
		fsm:      fsm,
		httpsms:  httpsms,
		allowed:  allowed,
		cfg:      cfg,
		telegram: telegram,
		r2:       r2,
	}
}

func (h *PromoterHandler) RegisterRoutes() {
	h.bot.Handle("/compose", h.guard(h.handleCompose))
	h.bot.Handle("/campaigns", h.guard(h.handleCampaigns))
	h.bot.Handle("/campaign", h.guard(h.handleCampaignStatus))
	h.bot.Handle("/companies", h.guard(h.handleCompanies))
	h.bot.Handle("/stats", h.guard(h.handleStats))
	h.bot.Handle("/broadcast", h.guard(h.handleBroadcast))
	h.bot.Handle(&tb.ReplyButton{Text: "📝 Compose Campaign"}, h.guard(h.handleCompose))
	h.bot.Handle(&tb.ReplyButton{Text: "📋 Campaigns"}, h.guard(h.handleCampaigns))
	h.bot.Handle(&tb.ReplyButton{Text: "📊 Stats"}, h.guard(h.handleStats))
	h.bot.Handle(&tb.ReplyButton{Text: "🏢 Companies"}, h.guard(h.handleCompanies))
	h.bot.Handle(&tb.ReplyButton{Text: "📢 Broadcast"}, h.guard(h.handleBroadcast))
	h.bot.Handle(&tb.ReplyButton{Text: "❓ Help"}, h.guard(h.handleHelp))
	h.bot.Handle(&tb.ReplyButton{Text: "❌ Cancel"}, h.guard(h.handleCancel))
}

// guard wraps every promoter handler with authorization. Promoter commands can
// message every customer, so an empty allowlist denies everyone rather than
// defaulting to open access.
//
// An operator is redirected to the dashboard first. The promoter menu is a
// reply keyboard, and Telegram keeps those buttons on screen until the
// keyboard is explicitly removed, so an admin who signed in before the
// dashboard existed still has them. Tapping one landed them in a campaign flow
// that says "no companies registered" while the dashboard sat one command away.
func (h *PromoterHandler) guard(next tb.HandlerFunc) tb.HandlerFunc {
	return func(c tb.Context) error {
		if h.admin != nil && h.admin.authz.IsAdmin(context.Background(), c.Sender().ID) {
			return h.admin.renderDashboard(c)
		}
		if len(h.allowed) == 0 {
			return c.Send("⛔️ Promoter access is not configured. Set PROMOTER_TELEGRAM_IDS on the server.")
		}
		if !h.allowed[c.Sender().ID] {
			return c.Send("⛔️ You are not authorised to use promoter commands.")
		}
		return next(c)
	}
}

// HandleText drives the multi-step compose flow. The router in main.go sends
// text here whenever the user is inside a promoter FSM flow.
func (h *PromoterHandler) HandleText(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	if !h.allowed[userID] {
		h.fsm.ClearState(ctx, userID)
		return c.Send("⛔️ You are not authorised to use promoter commands.")
	}

	state, _ := h.fsm.GetCurrentState(ctx, userID)
	if !strings.HasPrefix(state, "compose_") {
		return nil
	}

	prompt, err := h.fsm.HandleComposeStep(ctx, userID, c.Text())
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Something went wrong. Cancelled.")
	}

	switch prompt {
	case "__PREVIEW__":
		return h.showPreview(c)
	case "__CONFIRM__":
		return h.showConfirm(c)
	case "__COMPLETE__":
		return h.sendCampaign(c)
	default:
		return c.Send(prompt)
	}
}

func (h *PromoterHandler) handleCompose(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return c.Send("Error loading companies.")
	}
	if len(companies) == 0 {
		return c.Send("No companies registered yet.")
	}

	if err := h.fsm.StartComposeCampaign(ctx, userID); err != nil {
		return c.Send("Could not start a campaign. Try again.")
	}

	var sb strings.Builder
	sb.WriteString("📝 *Compose Campaign*\n\nSelect company:\n")
	for i, comp := range companies {
		mark := "❌"
		if comp.TelegramChatID != 0 {
			mark = "✅"
		}
		sb.WriteString(fmt.Sprintf("%d. %s %s\n", i+1, mark, comp.Name))
	}
	sb.WriteString("\nEnter the company number:")

	return c.Send(sb.String(), keyboards.CancelKeyboard())
}

// resolveCompose loads the company, medicines, template and recipients chosen
// during the flow and returns them ready for rendering/sending.
func (h *PromoterHandler) resolveCompose(ctx context.Context, userID int64) (*services.Company, []services.Medicine, *services.Template, []services.Buyer, error) {
	data, err := h.fsm.GetComposeData(ctx, userID)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("no campaign in progress")
	}

	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(companies) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("no companies registered")
	}

	var company *services.Company
	if id := strings.TrimSpace(data["company_id"]); id != "" {
		// Accept either the 1-based list position or the company id.
		if n, convErr := parseIndex(id); convErr == nil && n >= 1 && n <= len(companies) {
			company = &companies[n-1]
		} else {
			for i := range companies {
				if companies[i].ID == id {
					company = &companies[i]
					break
				}
			}
		}
	}
	if company == nil {
		return nil, nil, nil, nil, fmt.Errorf("company %q not found", data["company_id"])
	}

	medicines, err := h.supabase.ListMedicines(ctx, company.ID, services.MaxCatalogueLoad)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	selected := selectMedicines(medicines, data["medicine_ids"])
	if len(selected) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("company %s has no medicines to promote", company.Name)
	}

	tmpl, err := h.supabase.GetTemplate(ctx, strings.TrimSpace(data["template"]))
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("template %q not found", data["template"])
	}

	buyers, err := h.supabase.ListBuyers(ctx, company.ID, recipientFilter(data["recipients"]))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(buyers) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("no recipients matched %q", data["recipients"])
	}

	return company, selected, tmpl, buyers, nil
}

func (h *PromoterHandler) showPreview(c tb.Context) error {
	ctx := context.Background()
	company, medicines, tmpl, buyers, err := h.resolveCompose(ctx, c.Sender().ID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	body := renderPreview(company, medicines, tmpl)
	if len(body) > 3400 {
		body = body[:3400] + "…"
	}

	return c.Send(fmt.Sprintf(
		"👁 *Preview* — %s\nRecipients: %d\n\n```\n%s\n```\n\nReply *yes* to continue or *no* to cancel.",
		company.Name, len(buyers), body))
}

func (h *PromoterHandler) showConfirm(c tb.Context) error {
	ctx := context.Background()
	company, _, _, buyers, err := h.resolveCompose(ctx, c.Sender().ID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	return c.Send(fmt.Sprintf(
		"🚀 *Ready to send*\n\nCompany: %s\nRecipients: %d\n\nThis will send a real SMS to every recipient. Reply *yes* to send, *no* to cancel.",
		company.Name, len(buyers)),
		keyboards.ConfirmKeyboard())
}

// sendCampaign dispatches the confirmed compose flow.
//
// The dispatch itself runs in a goroutine. It used to run inline inside the
// Telegram webhook handler, and at the configured pace a large campaign holds
// the request open for tens of minutes. Telegram gives a webhook about 60
// seconds before it treats the request as failed and redelivers the update, so
// the retry used to start a second identical campaign to the same recipients --
// double the spend, and the same pharmacy texted twice.
//
// The operator gets an immediate acknowledgement here and a completion report
// when the run finishes.
func (h *PromoterHandler) sendCampaign(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID
	defer h.fsm.ClearState(ctx, userID)

	company, medicines, tmpl, buyers, err := h.resolveCompose(ctx, userID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	campaign, err := h.stageCampaign(ctx, company, tmpl, buyers)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	_ = h.applyPolicy(ctx, company, campaign.ID)

	pacing := h.pacing()
	sender := h.newSender()
	shortID := services.ShortID(campaign.ID)

	if err := c.Send(fmt.Sprintf(
		"🚀 Dispatching *%d* message(s) for *%s*\nPace: %d/sec, %ds pause every %d\n"+
			"Daily budget: %s\n\nCampaign `%s`\n\nI'll report here when it finishes. "+
			"Check progress with `/campaign %s`.",
		campaign.RecipientCount, company.Name, pacing.PerSecond, int(pacing.PauseFor/time.Second),
		pacing.PauseEvery, sender.DailyBudget(), shortID, shortID)); err != nil {
		return err
	}

	bodyFor := func(m services.CampaignMessage) string {
		return renderBuyer(company, services.Buyer{Phone: m.PhoneNumber}, medicines, tmpl)
	}

	// The background context is detached from the webhook request on purpose:
	// once the handler returns, the request context is cancelled, which would
	// abort the send half way through.
	go h.runCampaign(c, company, campaign.ID, sender, bodyFor, h.cfg.QueueWorkers)
	return nil
}

// runCampaign performs the dispatch and reports the outcome back to the chat.
func (h *PromoterHandler) runCampaign(c tb.Context, company *services.Company, campaignID string, sender *services.CampaignSender, bodyFor func(services.CampaignMessage) string, workers int) {
	ctx := context.Background()

	var outcome *services.SendOutcome
	var err error
	if workers > 1 {
		outcome, err = sender.SendCampaignConcurrent(ctx, campaignID, bodyFor, workers)
	} else {
		outcome, err = sender.SendCampaign(ctx, campaignID, bodyFor)
	}
	if err != nil {
		// A second run over the same campaign would send the same recipients
		// again, so it is refused rather than retried; the operator is told
		// which run is already at work.
		if errors.Is(err, services.ErrCampaignAlreadyRunning) {
			_ = c.Send(fmt.Sprintf(
				"⏳ Campaign `%s` is already being dispatched. "+
					"I'll report here when that run finishes.", services.ShortID(campaignID)))
			return
		}
		// A dispatch failure is infrastructure, not a verdict: the recipients
		// are still queued, so the campaign is parked for a retry rather than
		// closed as failed with the work still waiting.
		_ = h.supabase.SetCampaignStatus(ctx, campaignID, services.CampaignPaused)
		_ = c.Send("❌ Sending failed: " + err.Error() +
			"\n\nNothing was lost — the recipients are still queued. " +
			"Try again, or leave it to the dispatcher, which retries automatically.")
		return
	}

	if outcome.Deferred {
		// Quiet hours are a promise to the recipients, and the operator is told
		// when the campaign will actually go out rather than left to wonder.
		_ = c.Send(fmt.Sprintf(
			"🌙 *Campaign `%s` is outside your sending hours.*\n\n"+
				"Nothing was sent. It resumes around *%s*.\n\n"+
				"Change the window with /hours, or send again when it opens.",
			services.ShortID(campaignID),
			outcome.DeferredUntil.Format("15:04 on 02 Jan")))
		return
	}

	// Reconcile so the report reflects what httpSMS actually did rather than
	// merely what the API accepted.
	if _, err := h.supabase.ReconcileCampaignDelivery(ctx, campaignID); err != nil {
		log.Printf("campaign %s: reconcile failed: %v", campaignID, err)
	}
	progress, err := h.supabase.CampaignProgress(ctx, campaignID)
	if err != nil {
		log.Printf("campaign %s: progress read failed: %v", campaignID, err)
	}

	ledger := "the ledger could not be read"
	if progress != nil {
		ledger = progress.FormatProgress()
	}
	msg := fmt.Sprintf("✅ *Campaign finished* — %s\n\nSent: *%d*\nFailed: *%d*\nUnconfirmed: *%d*\nElapsed: %s\n\n%s",
		company.Name, outcome.Sent, outcome.Failed, outcome.Unknown,
		outcome.Elapsed.Round(time.Second), ledger)

	if outcome.Unknown > 0 {
		// Unconfirmed deliveries are the one outcome an operator has to act
		// on, so they are spelled out rather than left inside a count.
		msg += fmt.Sprintf("\n\n❓ *%d* message(s) could not be confirmed. "+
			"The API did not say whether it accepted them, so they were *not* retried. "+
			"Check the httpSMS message log before sending to those numbers again.",
			outcome.Unknown)
	}

	if outcome.BudgetHit {
		msg += fmt.Sprintf("\n\n⏸ Paused at the daily budget (%s). It resumes when the allowance resets.",
			sender.DailyBudget())
	} else if progress != nil && progress.Failed > 0 {
		msg += "\n\nFailed numbers stay in the ledger and are never retried silently."
	}
	if outcome.StoppedEarly && !outcome.BudgetHit {
		msg += "\n\n⚠️ The run stopped early. Unfinished recipients stay queued and will be picked up by the next dispatch."
	}

	_ = c.Send(msg, keyboards.PromoterMenu(), tb.ModeMarkdown)
}

// applyPolicy drops recipients who have already been messaged too often this
// week, reporting what was held back.
//
// The cap is applied after staging rather than inside it so the operator can see
// a contact being suppressed: a contact silently disappearing from a campaign is
// indistinguishable from one that was never in the list.
func (h *PromoterHandler) applyPolicy(ctx context.Context, company *services.Company, campaignID string) []services.Suppression {
	policy, err := h.supabase.LoadSendPolicy(ctx, company.ID)
	if err != nil || policy.MaxPerWeek <= 0 {
		return nil
	}

	recipients, err := h.supabase.StagedRecipientsFor(ctx, campaignID)
	if err != nil {
		return nil
	}

	filtered, err := h.supabase.ApplySendPolicy(ctx, policy, campaignID, recipients, time.Now())
	if err != nil {
		return nil
	}
	if len(filtered.Suppressed) == 0 {
		return nil
	}

	keep := make(map[string]bool, len(filtered.Eligible))
	for _, m := range filtered.Eligible {
		keep[m.PhoneNumber] = true
	}
	for _, m := range recipients {
		if keep[m.PhoneNumber] {
			continue
		}
		if err := h.supabase.SuppressRecipient(ctx, campaignID, m.PhoneNumber); err != nil {
			log.Printf("campaign %s: could not suppress %s: %v", campaignID, m.PhoneNumber, err)
		}
	}
	return filtered.Suppressed
}

// stageCampaign records a campaign and stages its recipients, or reuses the
// campaign an earlier interrupted run left behind.
//
// Reusing matters: creating a fresh campaign on every /broadcast re-stages every
// recipient from scratch, so an operator who re-ran a command after a timeout
// re-sent the whole thing. The comment on that handler used to claim otherwise.
func (h *PromoterHandler) stageCampaign(ctx context.Context, company *services.Company, tmpl *services.Template, buyers []services.Buyer) (*services.Campaign, error) {
	if existing, err := h.supabase.FindResumableCampaign(ctx, company.ID); err == nil && existing != nil {
		return existing, nil
	}

	campaign := &services.Campaign{
		CompanyID:      company.ID,
		TemplateID:     tmpl.ID,
		RecipientCount: len(buyers),
		Status:         services.CampaignQueued,
	}
	if err := h.supabase.CreateCampaign(ctx, company.ID, campaign); err != nil {
		return nil, fmt.Errorf("could not record the campaign: %w", err)
	}

	queued, err := h.supabase.EnqueueCampaignRecipients(ctx, campaign.ID, company.ID)
	if err != nil {
		return nil, fmt.Errorf("could not queue recipients: %w", err)
	}
	if queued == 0 {
		return nil, fmt.Errorf("there are no recipients with marketing consent for this company")
	}
	campaign.RecipientCount = queued
	return campaign, nil
}

// pacing resolves the effective send settings, applying the same defaults the
// sender applies internally. Without this, operator-facing messages reported the
// raw (unset) environment values -- "Pace: 0/sec, 0s pause every 0" -- while the
// sender quietly used 2/sec, 5s and 50.
func (h *PromoterHandler) pacing() services.SenderConfig {
	cfg := services.SenderConfig{
		PerSecond:  h.cfg.QueuePerSecond,
		PauseEvery: h.cfg.QueuePauseEvery,
		PauseFor:   time.Duration(h.cfg.QueuePauseSecs) * time.Second,
		DailyMax:   h.cfg.DailyMax,
		MaxRetries: 3,
		// The cooldown is a sender setting, not a composer one: it must be the
		// same whether a campaign was started from the bot or by the worker.
		InviteCooldown: h.cfg.InviteCooldown(),
	}
	if cfg.PerSecond <= 0 {
		cfg.PerSecond = 2
	}
	if cfg.PauseEvery <= 0 {
		cfg.PauseEvery = 50
	}
	if cfg.PauseFor <= 0 {
		cfg.PauseFor = 5 * time.Second
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 3
	}
	return cfg
}

// newSender builds a sender with the shared pacer and budget, plus the
// direct-message sender so a campaign targeting Telegram can use it.
func (h *PromoterHandler) newSender() *services.CampaignSender {
	return services.NewCampaignSender(h.supabase, h.httpsms, h.pacing()).
		WithTelegram(h.telegram, h.r2).
		WithSelfLink(services.SelfLinkURL(h.cfg.TelegramBotUsername))
}

func (h *PromoterHandler) handleCampaigns(c tb.Context) error {
	ctx := context.Background()

	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return c.Send("Error loading companies.")
	}
	if len(companies) == 0 {
		return c.Send("No companies yet.")
	}

	ids := make([]string, 0, len(companies))
	for _, comp := range companies {
		ids = append(ids, comp.ID)
	}

	// One query for the whole page of results. This used to call
	// ListCampaigns once per organisation inside a loop, so with hundreds of
	// organisations a single /campaigns became hundreds of sequential round
	// trips in one handler -- long enough for Telegram to time the request out.
	campaigns, err := h.supabase.ListRecentCampaigns(ctx, ids, 20)
	if err != nil {
		return c.Send("Error loading campaigns.")
	}
	if len(campaigns) == 0 {
		return c.Send("No campaigns yet. Use /compose to create one.")
	}

	var sb strings.Builder
	sb.WriteString("📋 *Recent Campaigns*\n\n")
	for _, camp := range campaigns {
		when := "in flight"
		if camp.SentAt != nil {
			when = camp.SentAt.Format("02 Jan 15:04")
		}
		// The short id is what /campaign takes, so it has to be on screen; the
		// command used to be unusable with anything the operator could see.
		line := fmt.Sprintf("*%s* — %s (`%s`)\n   %d recipients · %d delivered · %d failed · %d pending",
			camp.CompanyName, camp.Status, services.ShortID(camp.ID), camp.RecipientCount,
			camp.Delivered, camp.Failed, camp.Pending)
		if camp.Unknown > 0 {
			line += fmt.Sprintf(" · %d unknown", camp.Unknown)
		}
		fmt.Fprintf(&sb, "%s · %s\n   /campaign %s\n\n", line, when, services.ShortID(camp.ID))
	}

	return SendChunked(c, sb.String(), keyboards.PromoterMenu())
}

func (h *PromoterHandler) handleCompanies(c tb.Context) error {
	ctx := context.Background()
	paging := services.ParsePaging(args(c))

	// One paged query across every organisation. This used to concatenate every
	// company into a single message, which exceeds Telegram's 4096-character
	// limit somewhere around the fortieth -- past that point /companies simply
	// stopped replying, with no error to tell the operator why.
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		Offset: paging.Offset,
		Limit:  paging.Limit,
	})
	if err != nil {
		return c.Send("Error loading companies.")
	}
	if page.Empty() {
		return c.Send("No companies yet.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "🏢 *Organisations* — %s\n\n", page.Range())
	for _, comp := range page.Items {
		mark := "✅"
		if comp.TelegramChatID == 0 {
			mark = "⏳"
		}
		licence := ""
		if comp.HasLicense {
			licence = " · 📄 licence"
		}
		fmt.Fprintf(&sb, "%s *%s*%s\n   `%s`\n", mark, comp.Name, licence, services.ShortID(comp.ID))
	}

	return SendChunked(c, sb.String(), PageNav("cos", page.HasPrev(), page.HasNext()))
}

func (h *PromoterHandler) handleStats(c tb.Context) error {
	ctx := context.Background()

	// One aggregate query. This used to loop over every organisation calling
	// ListMedicines and CountBuyers in turn, which meant loading every medicine
	// in the entire system purely to count them -- two round trips per
	// organisation, hundreds of them, all to produce four numbers.
	stats, err := h.supabase.GetOrgStats(ctx)
	if err != nil {
		return c.Send("Error loading stats.")
	}

	msg := fmt.Sprintf(
		"📊 *System Stats*\n\n"+
			"Organisations: %d (%d active)\n"+
			"Products: %d\n"+
			"Contacts: %d\n"+
			"Licences on file: %d",
		stats.Companies, stats.CompaniesActive, stats.Medicines, stats.Contacts, stats.Licenses)

	if stats.MissingImage > 0 {
		msg += fmt.Sprintf("\n📷 %d product(s) still have no image.", stats.MissingImage)
	}
	if stats.Delivered > 0 {
		msg += fmt.Sprintf("\n📨 %d message(s) delivered.", stats.Delivered)
	}
	return c.Send(msg, keyboards.PromoterMenu(), tb.ModeMarkdown)
}

// handleBroadcast dispatches a campaign's queued recipients with pacing, a
// daily cap and retries.
//
// It resumes rather than restarts. It used to call CreateCampaign on every
// invocation, which re-staged every recipient from scratch, so re-running the
// command after a timeout re-sent the whole campaign. The comment above it used
// to claim "nothing is sent twice", which was not true.
func (h *PromoterHandler) handleBroadcast(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID
	defer h.fsm.ClearState(ctx, userID)

	company, medicines, tmpl, _, err := h.resolveCompose(ctx, userID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	campaign, err := h.stageCampaign(ctx, company, tmpl, nil)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	progress, err := h.supabase.CampaignProgress(ctx, campaign.ID)
	if err != nil {
		return c.Send("❌ Could not read the campaign ledger: " + err.Error())
	}
	if progress.Pending == 0 {
		return c.Send(fmt.Sprintf("Nothing left to send — every recipient is already dispatched.\n\n%s",
			progress.FormatProgress()))
	}

	sender := h.newSender()
	pacing := h.pacing()
	shortID := services.ShortID(campaign.ID)

	if err := c.Send(fmt.Sprintf(
		"🚀 Dispatching campaign for *%s*\nRecipients queued: *%d*\n"+
			"Pace: %d/sec, %ds pause every %d\nDaily budget: %s\n\nCampaign `%s`\n\n"+
			"I'll report here when it finishes.",
		company.Name, progress.Pending, pacing.PerSecond, int(pacing.PauseFor/time.Second),
		pacing.PauseEvery, sender.DailyBudget(), shortID)); err != nil {
		return err
	}

	bodyFor := func(m services.CampaignMessage) string {
		return renderBuyer(company, services.Buyer{Phone: m.PhoneNumber}, medicines, tmpl)
	}

	go h.runCampaign(c, company, campaign.ID, sender, bodyFor, h.cfg.QueueWorkers)
	return nil
}

func (h *PromoterHandler) handleCancel(c tb.Context) error {
	h.fsm.ClearState(context.Background(), c.Sender().ID)
	return c.Send("Cancelled.", keyboards.PromoterMenu())
}

func (h *PromoterHandler) handleHelp(c tb.Context) error {
	return c.Send(`📱 *Promoter Commands*

/compose — build and send a campaign
/campaigns — recent campaign results
/companies — registered companies and invite codes
/stats — totals across the system

*Compose flow*
1. Choose company
2. Choose medicines (or "all")
3. Choose template
4. Preview the message
5. Choose recipients
6. Confirm and send`, keyboards.PromoterMenu())
}

// handleCampaignStatus reconciles a campaign against the httpSMS message log and
// reports real delivery outcomes. Without this, a "completed" campaign only
// means the API accepted the messages, not that handsets received them.
func (h *PromoterHandler) handleCampaignStatus(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: /campaign <id> — the short id shown by /campaigns")
	}

	ctx := context.Background()

	// The operator types the short id they were shown; the ledger needs the
	// uuid behind it.
	campaignID, err := h.supabase.ResolveCampaign(ctx, a[0])
	if err != nil {
		return c.Send(fmt.Sprintf("❓ No campaign matches `%s`. /campaigns lists them.", a[0]))
	}

	changed, err := h.supabase.ReconcileCampaignDelivery(ctx, campaignID)
	if err != nil {
		return c.Send("Could not reconcile: " + err.Error())
	}

	progress, err := h.supabase.CampaignProgress(ctx, campaignID)
	if err != nil {
		return c.Send("Could not load progress: " + err.Error())
	}

	status, resumeAt, err := h.supabase.CampaignRunState(ctx, campaignID)
	if err != nil {
		status = "unknown"
	}

	msg := fmt.Sprintf("📊 *Campaign `%s`* — %s\n\n%s\n\n%d status update(s) reconciled.",
		services.ShortID(campaignID), status, progress.FormatProgress(), changed)

	if resumeAt != nil && resumeAt.After(time.Now()) {
		// A paused campaign with no explanation looks stuck. This says which
		// pause it is: quiet hours or the daily budget.
		msg += fmt.Sprintf("\n\n⏸ Waiting to resume at *%s*.", resumeAt.Format("15:04 on 02 Jan"))
	}
	if progress.Unknown > 0 {
		msg += fmt.Sprintf("\n\n❓ *%d* message(s) were never confirmed by the API and "+
			"were not retried. Check the httpSMS log before contacting those numbers again.",
			progress.Unknown)
	}
	if progress.Pending > 0 && (resumeAt == nil || !resumeAt.After(time.Now())) {
		msg += "\n\n▶️ Recipients are still queued; `/broadcast` sends them now."
	}

	return c.Send(msg, tb.ModeMarkdown)
}

// ===================== helpers =====================

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func parseIndex(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n, err
}

// selectMedicines honours an explicit comma-separated id list, or "all".
func selectMedicines(all []services.Medicine, spec string) []services.Medicine {
	spec = strings.ToLower(strings.TrimSpace(spec))
	if spec == "" || spec == "all" {
		return all
	}

	wanted := make(map[string]bool)
	for _, part := range strings.Split(spec, ",") {
		if id := strings.TrimSpace(part); id != "" {
			wanted[id] = true
		}
	}

	chosen := make([]services.Medicine, 0, len(wanted))
	for _, m := range all {
		if wanted[m.ID] {
			chosen = append(chosen, m)
		}
	}
	return chosen
}

// recipientFilter translates "all", "region:Addis" or "tag:pharmacy" into the
// filter map understood by the query layer.
func recipientFilter(spec string) map[string]string {
	filters := map[string]string{}
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" || strings.EqualFold(trimmed, "all") {
		return filters
	}
	for _, part := range strings.Split(trimmed, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), ":", 2)
		if len(kv) != 2 {
			continue
		}
		// The key is normalised but the value is preserved: region names such
		// as "Addis Ababa" are stored with their original casing.
		filters[strings.ToLower(strings.TrimSpace(kv[0]))] = strings.TrimSpace(kv[1])
	}
	return filters
}

func toTemplateData(company *services.Company, medicines []services.Medicine) templates.TemplateData {
	data := templates.TemplateData{
		CompanyName: company.Name,
		Medicines:   make([]templates.MedicineData, 0, len(medicines)),
	}
	for _, m := range medicines {
		data.Medicines = append(data.Medicines, templates.MedicineData{
			Name:     m.Name,
			Category: m.Category,
			Price:    m.Price,
			Unit:     m.Unit,
			Stock:    m.StockQty,
		})
	}
	return data
}

// renderMessage prefers the template row in the database so promoters can edit
// wording, and falls back to the built-in of the same name.
func renderMessage(company *services.Company, phone string, medicines []services.Medicine, tmpl *services.Template) (string, error) {
	data := toTemplateData(company, medicines)
	data.Phone = phone

	if tmpl != nil && strings.TrimSpace(tmpl.Content) != "" {
		if out, err := templates.RenderContent(tmpl.Name, tmpl.Content, data); err == nil {
			return out, nil
		}
	}

	if tmpl != nil && templates.HasBuiltin(tmpl.Name) {
		return templates.BuildSMSContent(company.Name, phone, data.Medicines, tmpl.Name, nil)
	}

	return "", fmt.Errorf("template %q has no usable content", tmplName(tmpl))
}

func tmplName(tmpl *services.Template) string {
	if tmpl == nil {
		return ""
	}
	return tmpl.Name
}

func renderPreview(company *services.Company, medicines []services.Medicine, tmpl *services.Template) string {
	body, err := renderMessage(company, "", medicines, tmpl)
	if err != nil {
		return "Template error: " + err.Error()
	}
	return body
}

func renderBuyer(company *services.Company, buyer services.Buyer, medicines []services.Medicine, tmpl *services.Template) string {
	body, err := renderMessage(company, buyer.Phone, medicines, tmpl)
	if err != nil {
		return fmt.Sprintf("%s: new stock available. Please contact us for details.", company.Name)
	}
	return body
}
