package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/keyboards"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The admin dashboard. It replaces a plain-text list of commands, which made
// the operator read a cheat sheet and type a command with arguments rather than
// press a button. Every cell here routes to a handler that already existed, so
// the buttons and the commands cannot drift apart.

const (
	dashNewOrg   = "dash:neworg"
	dashOrgs     = "dash:orgs"
	dashImport   = "dash:import"
	dashCampaign = "dash:campaign"
	dashStaff    = "dash:staff"
	dashLicences = "dash:licences"
	dashTemplate = "dash:template"
	dashResume   = "dash:resume"
)

func (h *AdminHandler) renderDashboard(c tb.Context) error {
	ctx := context.Background()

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

	// A half-finished session is invisible otherwise, and the operator is left
	// guessing whether their last answer was saved.
	if h.inOnboarding(c) {
		lines = append(lines, "", "⏳ *You have an unfinished setup.*")
	}

	markup := &tb.ReplyMarkup{}
	row1 := []tb.Btn{{Text: "➕ New organisation", Data: dashNewOrg}}
	if h.inOnboarding(c) {
		row1 = []tb.Btn{{Text: "⏯ Continue setup", Data: dashResume}}
	}
	markup.Inline(markup.Row(row1...))
	markup.Inline(markup.Row(
		tb.Btn{Text: "📋 Organisations", Data: dashOrgs},
		tb.Btn{Text: "📄 Licences", Data: dashLicences},
	))
	markup.Inline(markup.Row(
		tb.Btn{Text: "📥 Import", Data: dashImport},
		tb.Btn{Text: "📊 Templates", Data: dashTemplate},
	))
	markup.Inline(markup.Row(
		tb.Btn{Text: "📨 Campaigns", Data: dashCampaign},
		tb.Btn{Text: "👥 Staff", Data: dashStaff},
	))

	// The promoter menu is a reply keyboard, and Telegram keeps its buttons
	// until the keyboard is explicitly removed. Without this an operator still
	// sees the old menu under the dashboard and taps it.
	markup.RemoveKeyboard = true
	return c.Send(strings.Join(lines, "\n"), markup)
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
	case fsm.StateCompanySetup, fsm.StateProductCreate, fsm.StateContacts:
		return true
	}
	return false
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
		return c.Send("📨 *Campaigns*\n\nStart one with:\n`/compose <org>`\n\n"+
			"Or open an organisation and use *Start a campaign*.",
			keyboards.RemoveKeyboard(), tb.ModeMarkdown)
	case dashStaff:
		if err := respond(); err != nil {
			return err
		}
		return h.handleStaff(c)
	case dashLicences:
		if err := respond(); err != nil {
			return err
		}
		return h.handleLicenses(c)
	case dashTemplate:
		if err := respond(); err != nil {
			return err
		}
		return h.renderTemplateChooser(c)
	case dashResume:
		if err := respond(); err != nil {
			return err
		}
		return h.resumeOnboarding(c, ctx)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown action", ShowAlert: true})
}

func (h *AdminHandler) renderTemplateChooser(c tb.Context) error {
	markup := &tb.ReplyMarkup{}
	markup.Inline(markup.Row(
		tb.Btn{Text: "📦 Products", Data: "tplhelp:products"},
		tb.Btn{Text: "👥 Contacts", Data: "tplhelp:contacts"},
	))
	return c.Send("📊 *Templates*\n\n"+
		"Download a template, fill it in, and send the file back.\n"+
		"Everything is previewed before it is written.", markup, tb.ModeMarkdown)
}

// handleDashboard is the /admin entry point: a menu, not a cheat sheet.
func (h *AdminHandler) handleDashboard(c tb.Context) error {
	return h.renderDashboard(c)
}
