package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Shared navigation for the admin screens.
//
// Every one of these used to end in a line of text telling the operator which
// command to type, or in nothing at all. A screen that cannot be left is a
// dead end, and a screen that answers a button with a command has not really
// fixed anything: the operator still has to remember syntax, which is what the
// button was supposed to replace.

// homeButton returns a caller to the dashboard.
func homeButton() tb.Btn {
	return tb.Btn{Text: "🏠 Dashboard", Data: dashHome}
}

// backRow is the single "go back" affordance, appended as its own row so it
// never crowds the screen's own actions.
func backRow() []tb.Btn {
	return []tb.Btn{homeButton()}
}

// onboardingButtons is the first-run layout: the two things worth doing when
// there is nothing on file yet.
func onboardingButtons() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "➕ New organisation", Data: dashNewOrg})
	inlineRow(m, tb.Btn{Text: "📊 Get a template", Data: dashTemplate})
	inlineRow(m, backRow()...)
	return m
}

// errorButtons is what a failed load shows, so the operator is never left
// staring at an error with nothing to press.
func errorButtons(retryData string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	if retryData != "" {
		inlineRow(m, tb.Btn{Text: "🔄 Try again", Data: retryData})
	}
	inlineRow(m, backRow()...)
	return m
}

// nextStepHint names the single most useful next action for a screen, so the
// operator is never left to work out what to do from a bare list.
func nextStepHint(label, data string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: label, Data: data})
	inlineRow(m, backRow()...)
	return m
}

// handleStaffNavCallback backs the staff screen's buttons. Adding an admin needs
// a Telegram id, which cannot be a button, so it asks for exactly that one
// value and returns to the list rather than dropping the operator back at the
// dashboard.
func (h *AdminHandler) handleStaffNavCallback(c tb.Context, data string) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	if strings.TrimSpace(data) != "staff:new" {
		return h.handleStaff(c)
	}
	return c.Send("➕ *Add an admin*\n\n"+
		"Send their Telegram id. They can find it from @userinfobot.\n\n"+
		"Send `cancel` to go back.", tb.ModeMarkdown)
}

// handleCampaignPickCallback starts composing for one organisation.
func (h *AdminHandler) handleCampaignPickCallback(c tb.Context, data string) error {
	ctx := context.Background()
	short := strings.TrimPrefix(data, "camp:")

	comp, err := h.supabase.ResolveCompany(ctx, short)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{
			Text: "That organisation is no longer available", ShowAlert: true,
		})
	}
	profile, err := h.supabase.LoadCompanyProfile(ctx, comp.ID)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Could not load it", ShowAlert: true})
	}
	if profile.ProductCount == 0 || profile.ContactCount == 0 {
		return c.Respond(&tb.CallbackResponse{
			Text:      "It has no products or no contacts yet",
			ShowAlert: true,
		})
	}

	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))
	return h.startCampaignFromReview(c, ctx)
}

// startOrgSearch opens a free-text search over organisations.
//
// The search button used to answer with "Send `/org find <name>`", so pressing
// a button produced a command to type. The query is the one thing a button
// genuinely cannot supply, so this asks for it and runs the search in the text
// router rather than restating the syntax.
func (h *AdminHandler) startOrgSearch(c tb.Context) error {
	ctx := context.Background()
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateOrgSearch, map[string]string{}, 0); err != nil {
		return c.Send("❌ Could not start the search: " + err.Error())
	}
	return c.Send("🔍 *Search organisations*\n\nSend a name, location or invite code.\n\n"+
		"Send `cancel` to stop.", keyboards.SkipKeyboard(), tb.ModeMarkdown)
}

// HandleOrgSearchText runs a search typed into the search flow.
func (h *AdminHandler) HandleOrgSearchText(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	term := strings.TrimSpace(text)
	if term == "" {
		return c.Send("Send something to search for, or `cancel`.")
	}
	if strings.EqualFold(term, "cancel") {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled.")
	}

	if err := h.fsm.ClearState(ctx, userID); err != nil {
		return c.Send("❌ " + err.Error())
	}
	return h.runOrgSearch(c, ctx, term)
}

// runOrgSearch renders the matches, or says plainly that there were none and
// what to do next, rather than leaving the operator at a blank screen.
func (h *AdminHandler) runOrgSearch(c tb.Context, ctx context.Context, term string) error {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		Search: term, Limit: 20,
	})
	if err != nil {
		return c.Send("❌ The search failed.", errorButtons(dashOrgs), tb.ModeMarkdown)
	}
	if page.Empty() {
		return c.Send(fmt.Sprintf("🔍 No organisation matches *%s*.\n\n"+
			"Check the spelling, or create it as a new organisation.",
			escapeMD(term)),
			inlineRows(
				[]tb.Btn{{Text: "➕ New organisation", Data: dashNewOrg}},
				backRow(),
			), tb.ModeMarkdown)
	}

	markup := &tb.ReplyMarkup{}
	var rows []string
	for _, o := range page.Items {
		rows = append(rows, fmt.Sprintf("*%s*\n   `%s` · %s",
			escapeMD(o.Name), services.ShortID(o.ID), o.Location))
		inlineRow(markup, tb.Btn{Text: truncateLabel(o.Name), Data: "org:" + services.ShortID(o.ID) + ":view"})
	}
	inlineRow(markup, backRow()...)

	return c.Send(fmt.Sprintf("🔍 *%d match(es) for %s*\n\n%s",
		len(page.Items), escapeMD(term), strings.Join(rows, "\n\n")),
		markup, tb.ModeMarkdown)
}
