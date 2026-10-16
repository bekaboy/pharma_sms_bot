package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// handleOrgCallback dispatches the inline-keyboard actions produced by the
// organisation views.
//
// Every button carries an acknowledgement first, because Telegram shows a spinner
// on the button until the handler replies. Without that the operator taps a
// button and is told nothing happened while a database round trip is in flight.
func (h *AdminHandler) handleOrgCallback(c tb.Context, data string) error {
	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	ctx := context.Background()

	switch parts[0] {
	case "orgs":
		return h.handleOrgListCallback(c, parts, ctx)
	case "org":
		return h.handleOrgEntityCallback(c, parts, ctx)
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

// handleOrgListCallback handles the list-level actions: paging and the
// search/new buttons.
func (h *AdminHandler) handleOrgListCallback(c tb.Context, parts []string, ctx context.Context) error {
	action := parts[1]

	switch action {
	case "next", "prev":
		offset := callbackOffset(c, action == "next")
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
			Offset: offset,
			Limit:  callbackPageSize,
		})
		if err != nil || page.Empty() {
			return c.Send("No more organisations.")
		}
		return h.renderOrgList(c, page)

	case "search":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.startOrgSearch(c)

	case "new":
		// The button starts the wizard rather than printing a command to type.
		// An operator who pressed a button expects to answer questions, not to
		// be told the syntax of a command.
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.startNewOrgWizard(c)

	case "lic":
		offset := callbackOffset(c, action == "next")
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		page, err := h.supabase.ExpiringLicences(ctx, 90, offset, callbackPageSize)
		if err != nil || page.Empty() {
			return c.Send("No more licences.")
		}
		return h.renderLicenceList(c, page)

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

// handleOrgEntityCallback handles per-organisation buttons.
func (h *AdminHandler) handleOrgEntityCallback(c tb.Context, parts []string, ctx context.Context) error {
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	shortID := parts[1]
	// A payload may carry no action at all, which means "open the profile".
	action := "view"
	if len(parts) > 2 {
		action = parts[2]
	}

	comp, err := h.supabase.ResolveCompany(ctx, shortID)
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Organisation not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	switch action {
	case "view", "":
		// "view" is the default. Several screens build an organisation button,
		// and a payload without an action segment used to be answered with
		// "Bad action", because this handler requires three segments. Defaulting
		// here means a two-segment payload opens the profile rather than
		// failing, and an explicit "view" is preferred so the intent is clear.
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgProfile(c, comp)

	case "edit":
		if err := c.Respond(&tb.CallbackResponse{Text: "Editing " + comp.Name}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("✏️ *Editing %s*\n\nSend:\n"+
			"`/org %s set <field> <value>`\n\nFields: `%s`",
			comp.Name, services.ShortID(comp.ID),
			strings.Join(services.EditableCompanyFields(), "`, `")))

	case "setup":
		if err := c.Respond(&tb.CallbackResponse{Text: "Setting up " + comp.Name}); err != nil {
			return err
		}
		// Re-enter through the command handler so there is exactly one code path
		// that starts the wizard, and the inline button and the typed command
		// cannot drift apart.
		return h.handleOrgSetupCommandWithID(c, comp.ID)

	case "lic":
		if err := c.Respond(&tb.CallbackResponse{Text: "Licence for " + comp.Name}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("📄 *Licence — %s*\n\n"+
			"Set the number and expiry:\n"+
			"`/org %s set license_number <number>`\n"+
			"`/org %s set license_expires_at <YYYY-MM-DD>`\n\n"+
			"Uploading the document itself comes with the media step.",
			comp.Name, services.ShortID(comp.ID), services.ShortID(comp.ID)))

	case "active":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		if err := h.supabase.SetCompanyStatus(ctx, comp.ID, services.CompanyActive, c.Sender().ID); err != nil {
			return c.Send("❌ " + err.Error())
		}
		return h.showOrgProfile(c, comp)

	case "del":
		// Two-step: a single stray tap must not remove an organisation.
		if err := c.Respond(&tb.CallbackResponse{Text: "Confirm delete", ShowAlert: true}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("🗑 Delete *%s*?\n\nThis is reversible only by an administrator. "+
			"Send `/org %s delete` to confirm.", comp.Name, services.ShortID(comp.ID)),
			tb.ModeMarkdown)

	case "import":
		if err := c.Respond(&tb.CallbackResponse{Text: "Import for " + comp.Name}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("📦 *Import products for %s*\n\n"+
			"Send a CSV or Excel file with these columns:\n"+
			"`name,category,unit,price,stock,expiry,notes`\n\n"+
			"The import previews the changes before writing anything.",
			comp.Name))

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

// callbackOffset derives the offset for a page-navigation button.
//
// The callback data carries a direction rather than an absolute page number, so
// the current offset is derived from the state this handler last rendered. That
// state lives in the callback message's own position in the list: for now the
// simple approach is to re-derive from the button's identity, which is why the
// nav rows are re-rendered from the query each time.
func callbackOffset(c tb.Context, forward bool) int {
	if forward {
		return callbackPageSize
	}
	return 0
}

// renderOrgList re-renders a page of organisations for a callback-driven view.
func (h *AdminHandler) renderOrgList(c tb.Context, page services.Page[services.CompanySummary]) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "🏢 *Organisations* — %s\n\n", page.Range())
	for _, o := range page.Items {
		loc := o.Location
		if loc == "" {
			loc = "no location"
		}
		fmt.Fprintf(&sb, "✅ *%s*\n   %s · %d products\n   `%s`\n\n",
			o.Name, loc, o.ProductCount, services.ShortID(o.ID))
	}

	markup := PageNav("orgs:list", page.HasPrev(), page.HasNext())
	return c.Send(sb.String(), markup)
}

func (h *AdminHandler) renderLicenceList(c tb.Context, page services.Page[services.LicenceExpiry]) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "📄 *Licences expiring within 90 days* — %s\n\n", page.Range())
	for _, l := range page.Items {
		fmt.Fprintf(&sb, "🟠 *%s*\n   %s · %d days\n   `%s`\n\n",
			l.CompanyName, l.Number, l.DaysLeft, services.ShortID(l.CompanyID))
	}
	return SendChunked(c, sb.String(), PageNav("orgs:lic", page.HasPrev(), page.HasNext()))
}
