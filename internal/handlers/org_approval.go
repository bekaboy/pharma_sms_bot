package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Approving organisations.
//
// The lifecycle actions existed but were reachable only by typing
// "/org <code> status active", which put the syntax back in front of the
// operator at the exact moment a decision needed making. Worse, a new
// organisation is created pending, so the very first thing an operator does
// after onboarding is discover they cannot approve it from the interface.
//
// A pending organisation is also the one state that blocks a customer-facing
// flow: the owner is told to wait, and "wait" is only resolved by an admin
// pressing something.

// renderPending lists organisations awaiting approval.
//
// It is reachable from the dashboard only when there is something to decide,
// so the button does not appear to have nothing behind it.
func (h *AdminHandler) renderPending(c tb.Context, ctx context.Context) error {
	return h.renderPendingWithNotice(c, ctx, "")
}

// renderPendingWithNotice leads with the decision just taken, so the operator
// sees the outcome acknowledged before the next decision.
func (h *AdminHandler) renderPendingWithNotice(c tb.Context, ctx context.Context, notice string) error {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		Status: services.CompanyPending, Limit: 50,
	})
	if err != nil {
		return Screen{
			Text:   "❌ Could not load pending organisations.",
			Markup: errorButtons(dashPending),
		}.Send(c)
	}

	if page.Empty() {
		return Screen{
			Text: "✅ *No organisations are waiting.*\n\n" +
				"Everything has been reviewed.",
			Markup: inlineRows(
				[]tb.Btn{{Text: "🏢 Organisations", Data: dashOrgs}},
				backRow(),
			),
		}.Send(c)
	}

	var body strings.Builder
	if notice != "" {
		fmt.Fprintf(&body, "%s\n\n", notice)
	}
	fmt.Fprintf(&body, "⏳ *%d waiting for approval*\n\n", len(page.Items))
	for _, o := range page.Items {
		line := fmt.Sprintf("*%s*\n   `%s`", escapeMD(o.Name), services.ShortID(o.ID))
		if o.Location != "" {
			line += " · " + escapeMD(o.Location)
		}
		line += fmt.Sprintf("\n   %d products · %d contacts", o.ProductCount, o.ContactCount)
		if !o.HasLicense {
			line += " · 📄 no licence"
		}
		body.WriteString(line + "\n\n")
	}

	return Screen{
		Text:   body.String() + "Approving lets the owner manage their catalogue and receive campaigns.",
		Markup: pendingMarkup(page.Items),
	}.Send(c)
}

func pendingMarkup(items []services.CompanySummary) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	for _, o := range items {
		short := services.ShortID(o.ID)
		inlineRow(m,
			tb.Btn{Text: "✅ " + truncateLabel(o.Name), Data: "appr:" + short},
			tb.Btn{Text: "❌ Reject", Data: "rej:" + short},
		)
	}
	inlineRow(m,
		tb.Btn{Text: "🏢 All organisations", Data: dashOrgs},
		homeButton(),
	)
	return m
}

// handleApprovalCallback applies a decision from the pending list.
func (h *AdminHandler) handleApprovalCallback(c tb.Context, data string) error {
	ctx := context.Background()

	action := "appr"
	short := strings.TrimPrefix(data, "appr:")
	if strings.HasPrefix(data, "rej:") {
		action = "rej"
		short = strings.TrimPrefix(data, "rej:")
	}

	comp, err := h.supabase.ResolveCompany(ctx, short)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{
			Text: "That organisation is no longer available", ShowAlert: true,
		})
	}

	// Rejection is reversible and the organisation stays on file, so it is not
	// confirmed twice; a single tap is enough. The status is a normal field.
	status := services.CompanyActive
	verb := "✅ Approved"
	if action == "rej" {
		status = services.CompanySuspended
		verb = "❌ Rejected"
	}

	if err := h.supabase.SetCompanyStatus(ctx, comp.ID, status, c.Sender().ID); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Respond(&tb.CallbackResponse{Text: "No such organisation", ShowAlert: true})
		}
		return c.Respond(&tb.CallbackResponse{
			Text: "Could not update: " + err.Error(), ShowAlert: true,
		})
	}

	if err := c.Respond(&tb.CallbackResponse{Text: verb, ShowAlert: true}); err != nil {
		return err
	}

	// The applicant is told, so an admin decision never leaves the owner
	// waiting with no idea what happened.
	h.notifyOwner(ctx, comp, status)

	// Return to the remaining queue rather than dumping the operator back at the
	// dashboard: approving three organisations in a row should not mean three
	// navigations.
	return h.renderPendingWithNotice(c, ctx, fmt.Sprintf("%s *%s*", verb, escapeMD(comp.Name)))
}
