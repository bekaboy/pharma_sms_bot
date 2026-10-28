package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The admin dashboard. It replaces a plain-text list of commands, which made
// the operator read a cheat sheet and type a command with arguments rather than
// press a button. Every cell here routes to a handler that already existed, so
// the buttons and the commands cannot drift apart.

const (
	dashNewOrg         = "dash:neworg"
	dashOrgs           = "dash:orgs"
	dashImport         = "dash:import"
	dashCampaign       = "dash:campaign"
	dashStaff          = "dash:staff"
	dashLicences       = "dash:licences"
	dashLicenceView    = "dash:lic:view"
	dashLicenceMissing = "dash:lic:missing"
	dashTemplate       = "dash:template"
	dashResume         = "dash:resume"
	dashHome           = "dash:home"
	dashPending        = "dash:pending"
	dashProducts       = "dash:products"
	dashChannel        = "dash:channel"
	dashReport         = "dash:report"
	dashLeads          = "dash:leads"

	dashNewProduct    = "dash:newproduct"
	dashProductSearch = "dash:productsearch"

	cbAdminCancel = "admcancel"
)

func (h *AdminHandler) renderDashboard(c tb.Context) error {
	ctx := context.Background()
	h.clearLicenceUploadState(ctx, c.Sender().ID)

	counts, err := h.supabase.CountCompaniesByStatus(ctx)
	if err != nil {
		return c.Send("Could not load the dashboard. Try again shortly.")
	}
	staff, _ := h.supabase.ListStaff(ctx)

	var lines []string
	lines = append(lines, "🛠 *Admin*", "")
	lines = append(lines, fmt.Sprintf("Organisations: %d active · %d pending · %d suspended",
		counts[services.CompanyActive], counts[services.CompanyPending], counts[services.CompanySuspended]))
	lines = append(lines, fmt.Sprintf("Admins: %d", len(staff)))

	// The pending queue is the one thing that needs a decision and is otherwise
	// invisible, because nothing else in the system is blocked while it waits.
	pending, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		Status: services.CompanyPending, Limit: 50,
	})
	if err == nil && !pending.Empty() {
		lines = append(lines, "", fmt.Sprintf("⏳ *%d waiting for approval*", pending.Total))
	}

	// A half-finished session is invisible otherwise, and the operator is left
	// guessing whether their last answer was saved. The database check covers
	// the case where Redis lost the cursor but the organisation still exists.
	resuming := h.inOnboarding(c) || h.hasIncompleteProfile(ctx)
	if resuming {
		lines = append(lines, "", "⏳ *You have an unfinished setup.*")
	}

	markup := dashboardMarkup(resuming, !pending.Empty())

	// No RemoveKeyboard here. Telegram resolves a reply_markup carrying both
	// remove_keyboard and inline_keyboard in favour of removing the keyboard,
	// and the buttons are then silently dropped: the operator sees a bare text
	// message and concludes the dashboard has no buttons. The leftover promoter
	// keyboard is handled by redirecting an admin who taps one of its buttons.
	return c.Send(strings.Join(lines, "\n"), markup, tb.ModeMarkdown)
}

// inOnboarding reports whether the sender is mid-wizard.
//
// The state is cleared by cancel, so this is genuinely "is there something to
// come back to" rather than a stale flag.
func (h *AdminHandler) inOnboarding(c tb.Context) bool {
	state, err := h.fsm.GetCurrentState(context.Background(), c.Sender().ID)
	if err != nil {
		return false
	}
	switch state {
	case fsm.StateCompanySetup, fsm.StateProductCreate, fsm.StateProductImage, fsm.StateContacts,
		fsm.StateProductPaste, fsm.StateProductRawEdit, fsm.StateProductReview,
		fsm.StateOrgEditField, fsm.StateProductEditField, fsm.StateOrgLicenceUpload:
		return true
	}
	return false
}

// hasIncompleteProfile reports whether any organisation was created but never
// finished, even when the Redis cursor is gone. It backs Continue setup.
func (h *AdminHandler) hasIncompleteProfile(ctx context.Context) bool {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		ProfileIncomplete: true,
		IncludeSuspended:  true,
		Limit:             1,
	})
	return err == nil && !page.Empty()
}

// handleDashboardCell routes a dashboard button to the existing handler for that
// area, so the dashboard is a menu rather than a second implementation.
func (h *AdminHandler) handleDashboardCell(c tb.Context, data string) error {
	ctx := context.Background()

	// Every branch answers the callback first: Telegram shows a spinner on the
	// button until it is answered, and an unanswered button looks broken.
	respond := func() error { return c.Respond(&tb.CallbackResponse{}) }

	switch data {
	case dashNewOrg:
		if err := respond(); err != nil {
			return err
		}
		return h.startNewOrgWizard(c)
	case dashOrgs:
		if err := respond(); err != nil {
			return err
		}
		return h.handleOrgsPaged(c)
	case dashImport:
		if err := respond(); err != nil {
			return err
		}
		return h.handleImportHelp(c)
	case dashCampaign:
		if err := respond(); err != nil {
			return err
		}
		return h.renderCampaignPicker(c, ctx)
	case dashStaff:
		if err := respond(); err != nil {
			return err
		}
		return h.handleStaff(c)
	case dashLicences:
		if err := respond(); err != nil {
			return err
		}
		return h.renderLicenceMenu(c)
	case dashLicenceView:
		if err := respond(); err != nil {
			return err
		}
		return h.renderLicenceList(c, 0, true)
	case dashLicenceMissing:
		if err := respond(); err != nil {
			return err
		}
		return h.renderLicenceList(c, 0, false)
	case dashTemplate:
		if err := respond(); err != nil {
			return err
		}
		return h.renderTemplateChooser(c)
	case dashProducts:
		if err := respond(); err != nil {
			return err
		}
		return h.renderProductsEntry(c, ctx)
	case dashNewProduct:
		if err := respond(); err != nil {
			return err
		}
		return h.renderNewProductOrgPicker(c, 0)
	case dashProductSearch:
		if err := respond(); err != nil {
			return err
		}
		return h.startProductSearch(c)
	case dashChannel:
		if err := respond(); err != nil {
			return err
		}
		return h.handleChannelCommand(c)
	case dashReport:
		if err := respond(); err != nil {
			return err
		}
		return h.renderOrgReportPicker(c, 0)
	case dashLeads:
		return h.handleDashboardLeads(c)

	case dashPending:
		if err := respond(); err != nil {
			return err
		}
		return h.renderPending(c, ctx)
	case dashHome:
		if err := respond(); err != nil {
			return err
		}
		return h.renderDashboard(c)
	case dashResume:
		if err := respond(); err != nil {
			return err
		}
		return h.resumeOnboarding(c, ctx)
	case cbAdminCancel:
		if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
			return err
		}
		h.fsm.ClearState(ctx, c.Sender().ID)
		return h.renderDashboard(c)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown action", ShowAlert: true})
}

func (h *AdminHandler) renderTemplateChooser(c tb.Context) error {
	return Screen{
		Text: "📊 *Templates*\n\n" +
			"Download a template, fill it in, and send the file back.\n" +
			"Everything is previewed before it is written.",
		Markup: templateChooserMarkup(),
	}.Send(c)
}

func templateChooserMarkup() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "📦 Products", Data: "tplhelp:products"},
		tb.Btn{Text: "👥 Contacts", Data: "tplhelp:contacts"},
	)
	inlineRow(m, backRow()...)
	return m
}

// handleDashboard is the /admin entry point: a menu, not a cheat sheet.
func (h *AdminHandler) handleDashboard(c tb.Context) error {
	return h.renderDashboard(c)
}

// adminPromptKeyboard is the inline pair used by the builders: Skip is only
// offered where the current question can be left blank. A reply keyboard here
// would send its label as text and collide with the owner-flow handlers that
// own the same button labels.
func adminPromptKeyboard(skipData string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	row := make([]tb.Btn, 0, 2)
	if skipData != "" {
		row = append(row, tb.Btn{Text: "⏭️ Skip", Data: skipData})
	}
	row = append(row, tb.Btn{Text: "❌ Cancel", Data: cbAdminCancel})
	inlineRow(m, row...)
	return m
}

// dashboardMarkup builds the button grid.
//
// It is separated from rendering so a test can assert the dashboard actually
// carries buttons, which is otherwise impossible without a live Telegram
// context. The rows are appended with inlineRow rather than built with
// ReplyMarkup.Inline, which assigns instead of appending and would keep only
// the last row.
func dashboardMarkup(resuming, hasPending bool) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}

	inlineRow(m,
		tb.Btn{Text: "➕ New organisation", Data: dashNewOrg},
		tb.Btn{Text: "📊 Report", Data: dashReport},
	)
	inlineRow(m,
		tb.Btn{Text: "📥 Import", Data: dashImport},
		tb.Btn{Text: "📦 New product", Data: dashNewProduct},
	)
	inlineRow(m,
		tb.Btn{Text: "📣 Channel", Data: dashChannel},
		tb.Btn{Text: "🏢 Organisations", Data: dashOrgs},
	)
	inlineRow(m,
		tb.Btn{Text: "📄 License", Data: dashLicences},
		tb.Btn{Text: "🔍 Product search", Data: dashProductSearch},
	)

	if resuming || hasPending {
		var row []tb.Btn
		if resuming {
			row = append(row, tb.Btn{Text: "⏯ Continue setup", Data: dashResume})
		}
		if hasPending {
			row = append(row, tb.Btn{Text: "⏳ Approve organisations", Data: dashPending})
		}
		inlineRow(m, row...)
	}
	return m
}

// renderCampaignPicker lists the organisations a campaign could actually be
// sent to, rather than naming a command.
//
// The button used to answer with "Start one with: /compose <org>", which is
// the exact thing the dashboard exists to remove. It also cannot simply offer
// every organisation: one with no products has nothing to promote and one with
// no contacts has nobody to promote it to, so both are called out with the
// missing piece rather than failing later inside the compose flow.
func (h *AdminHandler) renderCampaignPicker(c tb.Context, ctx context.Context) error {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{Limit: 50})
	if err != nil {
		return c.Send("❌ Could not load organisations.", errorButtons(dashCampaign), tb.ModeMarkdown)
	}
	if page.Empty() {
		return c.Send("📨 *No campaigns yet.*\n\n"+
			"Create an organisation first, then add products and contacts to it.",
			onboardingButtons(), tb.ModeMarkdown)
	}

	// CompanySummary already carries the product and contact counts, so there
	// is no need for a second query per organisation to decide readiness.
	type candidate struct {
		summary services.CompanySummary
		ready   bool
	}

	var (
		rows   []string
		ready  []candidate
		notYet []candidate
	)
	for _, item := range page.Items {
		cand := candidate{
			summary: item,
			ready:   item.ProductCount > 0 && item.ContactCount > 0,
		}
		if cand.ready {
			ready = append(ready, cand)
			rows = append(rows, fmt.Sprintf("✅ *%s* — %d products · %d contacts",
				escapeMD(item.Name), item.ProductCount, item.ContactCount))
		} else {
			notYet = append(notYet, cand)
		}
	}

	markup := &tb.ReplyMarkup{}
	if len(ready) > 0 {
		for _, cand := range ready {
			inlineRow(markup, tb.Btn{
				Text: truncateLabel(cand.summary.Name),
				Data: "camp:" + services.ShortID(cand.summary.ID),
			})
		}
	}

	body := "📨 *Campaigns*\n\n"
	if len(ready) > 0 {
		body += "*Ready to send*\n" + strings.Join(rows, "\n") + "\n\n"
	}
	if len(notYet) > 0 {
		body += "*Not ready yet*\n"
		for _, cand := range notYet {
			var missing []string
			if cand.summary.ProductCount == 0 {
				missing = append(missing, "no products")
			}
			if cand.summary.ContactCount == 0 {
				missing = append(missing, "no contacts")
			}
			body += fmt.Sprintf("⏸ *%s* — %s\n",
				escapeMD(cand.summary.Name), strings.Join(missing, ", "))
			// Sends them to the product template, which is the step that
			// unblocks most of these, rather than to a screen explaining why
			// nothing can be sent.
			inlineRow(markup, tb.Btn{
				Text: "➕ " + truncateLabel(cand.summary.Name),
				Data: "choice:tpl:" + string(templateProducts),
			})
		}
		body += "\n"
	}
	inlineRow(markup, backRow()...)

	return c.Send(body+"Press an organisation to start a campaign with it.", markup, tb.ModeMarkdown)
}

// renderProductsEntry is the dashboard's Products button.
//
// The organisation is resolved from whatever the operator last opened, so the
// common case is a single tap. With nothing active it offers a picker rather
// than silently choosing one, because products landing in the wrong catalogue
// are worse than an extra tap.
func (h *AdminHandler) renderProductsEntry(c tb.Context, ctx context.Context) error {
	if org, ok := h.orgFor(ctx, c); ok {
		return h.renderProductChoice(c, org)
	}
	return h.renderProductOrgPicker(c, ctx)
}
