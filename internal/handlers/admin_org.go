package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Organisation CRUD, driven entirely by the admin.
//
// The bot is admin-only: the owner-facing flows (invite codes, /register, the
// company menu) are left in place but dormant. Everything here therefore
// assumes one operator working through a catalogue of hundreds of
// organisations, which is why every list is paged and every detail is reachable
// from an inline button rather than by typing an index.

// registerOrgRoutes wires the organisation commands. Every one goes through the
// admin guard, matching the existing RegisterRoutes discipline where there is no
// way to add an admin command that skips authorisation.
func (h *AdminHandler) registerOrgRoutes(g tb.MiddlewareFunc) {
	h.bot.Handle("/orgs", g(h.handleOrgsPaged))
	h.bot.Handle("/org", g(h.handleOrgCommand))
	h.bot.Handle("/org/new", g(h.handleOrgNewCommand))
	h.bot.Handle("/org/find", g(h.handleOrgFind))
	h.bot.Handle("/org/setup", g(h.handleOrgSetupCommand))
	h.bot.Handle("/licenses", g(h.handleLicenses))
}

// handleOrgsPaged lists organisations with pagination and search.
//
// The legacy handleOrgs loaded up to 100 rows, printed the first 20 and reported
// "…and N more", which made every organisation past the twentieth unreachable.
func (h *AdminHandler) handleOrgsPaged(c tb.Context) error {
	ctx := context.Background()
	a := args(c)

	filter := ""
	for _, word := range a {
		if word == "" {
			continue
		}
		if strings.EqualFold(word, services.CompanyPending) ||
			strings.EqualFold(word, services.CompanyActive) ||
			strings.EqualFold(word, services.CompanySuspended) {
			filter = strings.ToLower(word)
			continue
		}
	}

	// A trailing bare number is the page number; anything else unrecognised is
	// treated as a search term so /orgs acme just works.
	search := ""
	paging := services.ParsePaging(nil)
	var pageWords []string
	for _, word := range a {
		if word == filter {
			continue
		}
		if _, err := strconv.Atoi(word); err == nil && pageWords == nil && search == "" {
			paging = services.ParsePaging([]string{word})
			continue
		}
		if search == "" {
			search = word
			continue
		}
		pageWords = append(pageWords, word)
	}
	if search != "" && len(pageWords) > 0 {
		search = strings.Join(append([]string{search}, pageWords...), " ")
	}

	if filter != "" && len(a) > 0 && search == "" && paging.Offset == 0 {
		return c.Send("Filter must be one of: pending, active, suspended.")
	}

	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		Search: search,
		Status: filter,
		Offset: paging.Offset,
		Limit:  paging.Limit,
	})
	if err != nil {
		return c.Send("Could not load organisations.")
	}
	if page.Empty() {
		if search != "" {
			return c.Send(fmt.Sprintf("No organisation matches %q.", search))
		}
		return c.Send("🏢 *No organisations yet.*\n\n"+
			"Create the first one and I will walk you through its details, "+
			"then help you add products and contacts.", onboardingButtons(), tb.ModeMarkdown)
	}

	title := "🏢 *Organisations*"
	if search != "" {
		title += fmt.Sprintf(" — %q", search)
	}
	if filter != "" {
		title += " — " + filter
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%s — %s\n\n", title, page.Range())
	for _, o := range page.Items {
		mark := "✅"
		switch o.Status {
		case services.CompanyPending:
			mark = "⏳"
		case services.CompanySuspended:
			mark = "⏸"
		}

		badges := []string{}
		if o.Location != "" {
			badges = append(badges, o.Location)
		}
		badges = append(badges, fmt.Sprintf("%d products", o.ProductCount))
		badges = append(badges, fmt.Sprintf("%d contacts", o.ContactCount))
		if !o.HasLicense {
			badges = append(badges, "📄 no licence")
		}

		fmt.Fprintf(&sb, "%s *%s*\n   `%s`\n   %s\n\n",
			mark, o.Name, services.ShortID(o.ID), strings.Join(badges, " · "))
	}

	markup := PageNav("orgs:list", page.HasPrev(), page.HasNext())

	// One button per organisation. The list previously offered only Search and
	// New, so the only way to open one was to type its short id, which is the
	// exact thing the list exists to avoid.
	for _, o := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: orgButtonLabel(o),
			Data: "org:" + services.ShortID(o.ID) + ":view",
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "🔍 Search", Data: "orgs:search"},
		tb.Btn{Text: "➕ New", Data: "orgs:new"},
	)
	inlineRow(markup, homeButton())
	return SendChunked(c, sb.String(), markup)
}

func (h *AdminHandler) handleOrgFind(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: /org find <name>")
	}
	return h.searchOrgs(c, strings.Join(a, " "))
}

func (h *AdminHandler) searchOrgs(c tb.Context, search string) error {
	ctx := context.Background()

	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		Search: search,
		Offset: 0,
		Limit:  services.DefaultPageSize,
	})
	if err != nil {
		return c.Send("Search failed.")
	}
	if page.Empty() {
		return c.Send(fmt.Sprintf("No organisation matches %q.", search))
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "🔍 *%q* — %s\n\n", search, page.Range())
	for _, o := range page.Items {
		loc := o.Location
		if loc == "" {
			loc = "no location"
		}
		fmt.Fprintf(&sb, "*%s* · %s\n   `%s`\n\n", o.Name, loc, services.ShortID(o.ID))
	}

	markup := PageNav("orgs:find", page.HasPrev(), page.HasNext())
	return SendChunked(c, sb.String(), markup)
}

// handleOrgCommand dispatches /org <ref> <verb> [value].
func (h *AdminHandler) handleOrgCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage:\n" +
			"`/org <id>` — details\n" +
			"`/org new <name> [location]` — create\n" +
			"`/org <id> set <field> <value>` — edit a field\n" +
			"`/org <id> status <pending|active|suspended>` — change status\n" +
			"`/org <id> products` — browse the catalogue\n" +
			"`/org <id> delete` — soft delete\n\n" +
			"An id is the 12-character code shown in listings.")
	}

	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, a[0])
	if errors.Is(err, services.ErrNotFound) {
		return c.Send(fmt.Sprintf("No organisation matches %q.", a[0]))
	}
	if err != nil {
		return c.Send("Could not load that organisation.")
	}

	verb := "show"
	if len(a) > 1 {
		verb = strings.ToLower(a[1])
	}

	switch verb {
	case "show":
		return h.showOrgProfile(c, comp)
	case "set", "edit":
		return h.orgSetField(c, comp, a[2:])
	case "status":
		return h.orgSetStatus(c, comp, a[2:])
	case "delete":
		return h.orgDelete(c, comp)
	case "license", "licence":
		return h.showOrgLicences(c, comp)
	case "products":
		return c.Send(fmt.Sprintf("Use `/products %s` to browse that catalogue.",
			services.ShortID(comp.ID)))
	default:
		return c.Send(fmt.Sprintf("Unknown action %q.\nUse: /org <id> set|status|delete", verb))
	}
}

func (h *AdminHandler) orgSetField(c tb.Context, comp *services.Company, rest []string) error {
	ctx := context.Background()

	if len(rest) < 2 {
		return c.Send("Usage: `/org <id> set <field> <value>`\n\nFields: " +
			"`" + strings.Join(services.EditableCompanyFields(), "`, `") + "`")
	}

	field := strings.ToLower(rest[0])
	// Join the remainder so a value containing spaces is preserved.
	value := strings.TrimSpace(strings.Join(rest[1:], " "))

	if _, err := h.supabase.UpdateCompanyProfile(ctx, comp.ID, c.Sender().ID,
		map[string]string{field: value}); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("That organisation no longer exists.")
		}
		return c.Send("❌ " + err.Error())
	}
	return h.showOrgProfile(c, comp)
}

func (h *AdminHandler) orgSetStatus(c tb.Context, comp *services.Company, rest []string) error {
	ctx := context.Background()
	if len(rest) == 0 {
		return c.Send("Usage: `/org <id> status pending|active|suspended`")
	}

	status := strings.ToLower(rest[0])
	if err := h.supabase.SetCompanyStatus(ctx, comp.ID, status, c.Sender().ID); err != nil {
		return c.Send("❌ " + err.Error())
	}
	return h.showOrgProfile(c, comp)
}

func (h *AdminHandler) orgDelete(c tb.Context, comp *services.Company) error {
	ctx := context.Background()
	if err := h.supabase.SoftDeleteCompany(ctx, comp.ID, c.Sender().ID); err != nil {
		return c.Send("❌ " + err.Error())
	}
	return c.Send(fmt.Sprintf("🗑 *%s* deleted.\n\nIts products and contacts are retained for campaign history. "+
		"This is a soft delete; the record is not destroyed.", comp.Name))
}

func (h *AdminHandler) showOrgProfile(c tb.Context, comp *services.Company) error {
	ctx := context.Background()

	// Remember this organisation so a file the operator attaches next lands on
	// it without having to restate which one they meant.
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))

	p, err := h.supabase.LoadCompanyProfile(ctx, comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "🏢 *%s*\n", p.Name)
	fmt.Fprintf(&sb, "ID: `%s`\n", services.ShortID(p.ID))
	fmt.Fprintf(&sb, "Status: %s\n", p.Status)

	if p.Location != "" {
		fmt.Fprintf(&sb, "Location: %s\n", p.Location)
	}
	if p.Address != "" {
		fmt.Fprintf(&sb, "Address: %s\n", p.Address)
	}
	if p.Phone != "" {
		fmt.Fprintf(&sb, "Phone: %s\n", p.Phone)
	}
	if p.Email != "" {
		fmt.Fprintf(&sb, "Email: %s\n", p.Email)
	}
	if p.Website != "" {
		fmt.Fprintf(&sb, "Website: %s\n", p.Website)
	}

	sb.WriteString("\n")
	switch {
	case p.LicenseNumber == "":
		sb.WriteString("📄 Licence: *not recorded*\n")
	default:
		expiry := "—"
		if p.LicenseExpiresAt != nil {
			expiry = p.LicenseExpiresAt.Format("2006-01-02")
			if days := daysUntil(*p.LicenseExpiresAt); days < 90 {
				expiry += fmt.Sprintf(" (⚠️ %d days)", days)
			}
		}
		fmt.Fprintf(&sb, "📄 Licence: %s · expires %s\n", p.LicenseNumber, expiry)
	}

	fmt.Fprintf(&sb, "\n📦 Products: *%d*\n", p.ProductCount)
	fmt.Fprintf(&sb, "👥 Contacts: *%d*\n", p.ContactCount)
	fmt.Fprintf(&sb, "📨 Campaigns: *%d*\n", p.CampaignCount)

	if p.Description != "" {
		fmt.Fprintf(&sb, "\n%s\n", p.Description)
	}

	short := services.ShortID(p.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✏️ Edit", Data: "org:" + short + ":edit"},
		tb.Btn{Text: "📄 Licence", Data: "org:" + short + ":lic"},
	)
	inlineRow(markup,
		tb.Btn{Text: "✅ Activate", Data: "org:" + short + ":active"},
		tb.Btn{Text: "🗑 Delete", Data: "org:" + short + ":del"},
	)
	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

// handleOrgNewCommand creates an organisation.
//
// Two forms, because the operator works at both scales: a one-liner for bulk
// entry and a guided flow when they only have a name to hand.
func (h *AdminHandler) handleOrgNewCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/org new <name> [location]`\n\n" +
			"Example: `/org new Acme Pharma Addis Ababa`")
	}

	ctx := context.Background()
	name := a[0]
	location := strings.Join(a[1:], " ")

	comp, err := h.supabase.CreateCompanyForAdmin(ctx, name, location, c.Sender().ID)
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return c.Send("❌ " + err.Error())
		}
		return c.Send("❌ Could not create the organisation: " + err.Error())
	}

	msg := fmt.Sprintf("✅ Created *%s*", comp.Name) +
		fmt.Sprintf("\nID: `%s`", services.ShortID(comp.ID))
	if location != "" {
		msg += fmt.Sprintf("\nLocation: %s", location)
	}
	msg += fmt.Sprintf("\nStatus: %s", services.CompanyPending)

	// Licence number and expiry are the first two things worth entering, so they
	// are offered rather than left as a field the operator has to discover.
	short := services.ShortID(comp.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "🏢 Company info", Data: "org:" + short + ":setup"},
		tb.Btn{Text: "📄 Add licence", Data: "org:" + short + ":lic"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📦 Add products", Data: "org:" + short + ":import"},
	)
	msg += "\n\nNext: \"🏢 Company info\" to enter contact and licence details, " +
		"or \"/product new\" to add the catalogue."
	return c.Send(msg, markup)
}

// handleLicenses reports organisations whose licence expires soon, or is
// missing. A lapsed import permit means the organisation cannot legally trade,
// which makes this one of the highest-value daily views.
func (h *AdminHandler) handleLicenses(c tb.Context) error {
	ctx := context.Background()

	days := 90
	var offset, limit int
	if a := args(c); len(a) > 0 {
		days = services.ParseIntDefault(a[0], 90)
		if days <= 0 {
			days = 90
		}
		paging := services.ParsePaging(a[1:])
		offset, limit = paging.Offset, paging.Limit
	}

	page, err := h.supabase.ExpiringLicences(ctx, days, offset, limit)
	if err != nil {
		return c.Send("❌ Could not load licences.", errorButtons(dashLicences), tb.ModeMarkdown)
	}
	if page.Empty() {
		return c.Send(fmt.Sprintf("✅ *No licences expiring within %d days.*\n\n"+
			"Licences are recorded when an organisation is created.", days),
			nextStepHint("➕ New organisation", dashNewOrg), tb.ModeMarkdown)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📄 *Licences expiring within %d days* — %s\n\n", days, page.Range())
	for _, l := range page.Items {
		icon := "🟢"
		switch {
		case l.DaysLeft < 0:
			icon = "🔴"
		case l.DaysLeft <= 30:
			icon = "🟠"
		case l.DaysLeft <= 60:
			icon = "🟡"
		}
		fmt.Fprintf(&sb, "%s *%s*\n   %s · expires %s (%d days)\n   `%s`\n\n",
			icon, l.CompanyName, l.Number,
			l.ExpiresAt.Format("2006-01-02"), l.DaysLeft,
			services.ShortID(l.CompanyID))
	}

	return SendChunked(c, sb.String(),
		PageNav("orgs:lic", page.HasPrev(), page.HasNext()),
		keyboards.RemoveKeyboard())
}

func daysUntil(t time.Time) int {
	return int(time.Until(t).Hours() / 24)
}

// showOrgLicences lists the licence documents on file for an organisation.
//
// Links are signed on demand and expire, so this view never hands out a
// permanent URL for a distributor's import permit.
func (h *AdminHandler) showOrgLicences(c tb.Context, comp *services.Company) error {
	ctx := context.Background()

	docs, err := h.supabase.LicencesForCompany(ctx, comp.ID)
	if err != nil {
		return c.Send("Could not load licences.")
	}

	profile, err := h.supabase.LoadCompanyProfile(ctx, comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📄 *Licences — %s*\n", profile.Name)

	switch {
	case profile.LicenseNumber != "":
		expiry := "—"
		if profile.LicenseExpiresAt != nil {
			expiry = profile.LicenseExpiresAt.Format("2006-01-02")
			if days := daysUntil(*profile.LicenseExpiresAt); days < 90 {
				expiry += fmt.Sprintf(" (⚠️ %d days)", days)
			}
		}
		fmt.Fprintf(&sb, "Permit %s · expires %s\n", profile.LicenseNumber, expiry)
	case len(docs) > 0:
		sb.WriteString("A document is on file but no permit number is recorded.\n")
	default:
		sb.WriteString("Nothing on file yet.\n")
	}

	if len(docs) == 0 {
		sb.WriteString("\nAttach a PDF or a photograph and it is stored here.\n")
		return c.Send(sb.String(), tb.ModeMarkdown)
	}

	sb.WriteString("\n")
	for _, d := range docs {
		fmt.Fprintf(&sb, "• %s (%s, %s)\n", d.FileName, humanSize(d.SizeBytes), d.CreatedAt.Format("02 Jan 2006"))
		if url, err := h.supabase.MediaURL(ctx, h.r2, &d); err == nil {
			fmt.Fprintf(&sb, "  [Open](%s) _expires in %d min_\n", url, int(services.PresignExpiry.Minutes()))
		}
	}

	return c.Send(sb.String(), tb.ModeMarkdown)
}

// orgButtonLabel names a button for an organisation, disambiguating by status
// and location so two organisations in the same city are still tellable apart.
func orgButtonLabel(o services.CompanySummary) string {
	mark := "✅"
	switch o.Status {
	case services.CompanyPending:
		mark = "⏳"
	case services.CompanySuspended:
		mark = "⏸"
	}
	label := mark + " " + truncateLabel(o.Name)
	if o.Location != "" {
		label += " · " + truncateLabel(o.Location)
	}
	return label
}
