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

// A company is created from /org new with a name and a location, but the schema
// carries a full profile: contact details, a description, and the import permit
// that decides whether the organisation can legally trade at all. None of it
// could be entered, because the only writer was a command taking free-form
// arguments that an operator has to remember rather than be prompted for.
//
// This is the guided replacement. Each answer is written as it is given, so an
// interrupted session loses nothing, and every question can be skipped and
// revisited later.

type setupField struct {
	key     string
	label   string
	example string
	// required blocks the "finish early" shortcut, so a wizard cannot be
	// completed with the one field that makes the organisation addressable.
	required bool
}

// Order matters: identity and location first, then how to reach them, then the
// licence, because that is the order an operator is asked the same questions in
// on paper and answering out of order only makes them read ahead.
var companySetupFields = []setupField{
	{key: "name", label: "Organisation name", example: "Acme Pharmaceuticals PLC", required: true},
	{key: "location", label: "Location / city", example: "Addis Ababa"},
	{key: "address", label: "Full address", example: "Bole Sub City, Addis Ababa"},
	{key: "phone", label: "Phone", example: "+251911234567"},
	{key: "email", label: "Email", example: "info@acme.et"},
	{key: "website", label: "Website", example: "https://acme.et"},
	{key: "description", label: "One-line description", example: "Pharmaceutical distributor"},
	{key: "license_number", label: "Import licence number", example: "MED-1234"},
	{key: "license_type", label: "Licence type", example: "Wholesale"},
	{key: "license_issued_at", label: "Licence issued (YYYY-MM-DD)", example: "2025-01-15"},
	{key: "license_expires_at", label: "Licence expires (YYYY-MM-DD)", example: "2027-01-14"},
}

// skipTokens are the answers treated as "leave this blank". A dash is the
// conventional shorthand, but a phone keyboard has a dash key right next to
// space and people type "none" or "N/A" unprompted.
var skipTokens = map[string]bool{
	"-": true, "--": true, "skip": true, "none": true, "n/a": true,
	"na": true, "later": true, "no": true,
}

// handleOrgSetupCommand starts the guided profile entry for one organisation.
func (h *AdminHandler) handleOrgSetupCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/org setup <org>`\n\n" +
			"An org is a short id, a full id, an invite code, or a name prefix.\n" +
			"Example: `/org setup acme`")
	}

	ctx := context.Background()
	comp, err := h.resolveCompanyForInput(ctx, a[0])
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %s", err.Error()))
	}
	return h.startCompanySetup(c, comp.ID)
}

// startNewOrgWizard begins onboarding at step zero with no organisation in play,
// so the first answer creates it. This is the button path from the dashboard,
// and the one an operator actually uses.
//
// It reuses StateCompanySetup rather than adding a second state: the questions
// after the name are identical, and two states over one question list is how
// the two paths start disagreeing.
func (h *AdminHandler) startNewOrgWizard(c tb.Context) error {
	ctx := context.Background()

	// Abandoning a half-finished organisation to start another would leave the
	// first one pending forever with no way back, so it is refused explicitly
	// rather than silently replaced.
	if h.inOnboarding(c) {
		return c.Send("⏳ You already have an unfinished setup.\n\n"+
			"Press *Continue setup* to carry on, or send `cancel` to abandon it and start over.",
			tb.ModeMarkdown)
	}

	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateCompanySetup, map[string]string{}, 0); err != nil {
		return c.Send("❌ Could not start: " + err.Error())
	}
	return c.Send(nextSetupQuestion(0),
		keyboards.SkipKeyboard(),
		tb.ModeMarkdown)
}

// resumeOnboarding re-enters whatever wizard the sender left open, telling them
// which question they are on rather than restarting.
func (h *AdminHandler) resumeOnboarding(c tb.Context, ctx context.Context) error {
	userID := c.Sender().ID
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("There is nothing to continue. Start from *New organisation* on the dashboard.")
	}

	switch state.State {
	case fsm.StateCompanySetup:
		if state.Step >= len(companySetupFields) {
			return h.finishCompanySetup(c, ctx, userID, state.Data["company_id"], state.Data["org_short"], "")
		}
		return c.Send("⏯ Continuing organisation setup.\n\n"+nextSetupQuestion(state.Step),
			keyboards.SkipKeyboard(), tb.ModeMarkdown)

	case fsm.StateProductCreate:
		if state.Step >= len(productCreateFields) {
			return h.finishProductCreate(c, ctx, userID)
		}
		return c.Send("⏯ Continuing the product builder.\n\n"+
			nextProductQuestion(state.Step, state.Step), keyboards.SkipKeyboard(), tb.ModeMarkdown)

	case fsm.StateContacts:
		return h.continueContacts(c, ctx, userID, state)
	}
	return c.Send("There is nothing to continue.")
}

// handleOrgSetupCommandWithID starts the wizard from an inline button, where the
// organisation has already been resolved to a full id.
func (h *AdminHandler) handleOrgSetupCommandWithID(c tb.Context, companyID string) error {
	return h.startCompanySetup(c, companyID)
}

// startCompanySetup is the single entry point for the wizard, shared by the
// typed command and the inline button so the two cannot drift apart.
func (h *AdminHandler) startCompanySetup(c tb.Context, companyID string) error {
	ctx := context.Background()

	profile, err := h.supabase.LoadCompanyProfile(ctx, companyID)
	if err != nil {
		return c.Send("❌ Could not load the organisation: " + err.Error())
	}

	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateCompanySetup, map[string]string{
		"company_id": companyID,
		"org_short":  services.ShortID(companyID),
	}, 0); err != nil {
		return c.Send("❌ Could not start the setup: " + err.Error())
	}
	return c.Send(companySetupIntro(profile), keyboards.CancelKeyboard())
}

// handleOrgSetupStep consumes one answer and asks the next question.
//
// The write happens before the next prompt rather than at the end, so a dropped
// connection or a restart halfway through leaves a partial profile instead of
// nothing at all.
func (h *AdminHandler) handleOrgSetupStep(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The setup session expired. Send `/org setup <org>` to start again.")
	}

	companyID := state.Data["company_id"]
	step := state.Step
	if step < 0 || step >= len(companySetupFields) {
		return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "Setup finished.")
	}
	field := companySetupFields[step]

	// The create path has no organisation yet, so the first answer becomes the
	// name and creates it. Everything after that is the ordinary profile write.
	// Two entry points, one state, one code path from step 1 onwards.
	if companyID == "" {
		if strings.EqualFold(strings.TrimSpace(text), "cancel") {
			h.fsm.ClearState(ctx, userID)
			return c.Send("Cancelled. No organisation was created.")
		}
		if !field.required {
			return c.Send("❌ " + field.label + " is required to create an organisation.")
		}
		name := strings.TrimSpace(text)
		if err := validateSetupField(field, name); err != nil {
			return c.Send("❌ " + err.Error())
		}

		comp, err := h.supabase.CreateCompanyForAdmin(ctx, name, "", userID)
		if err != nil {
			return c.Send("❌ " + err.Error())
		}
		companyID = comp.ID
		state.Data["company_id"] = companyID
		state.Data["org_short"] = services.ShortID(companyID)
		state.Data["name"] = name

		if err := h.fsm.SetState(ctx, userID, fsm.StateCompanySetup, state.Data, step+1); err != nil {
			return c.Send("✅ Created *" + escapeMD(name) + "*\n\n❌ But progress could not be saved: " + err.Error())
		}
		return c.Send(fmt.Sprintf("✅ Created *%s*\nID: `%s`\n\n%s",
			escapeMD(name), services.ShortID(companyID), nextSetupQuestion(step+1)),
			keyboards.SkipKeyboard(), tb.ModeMarkdown)
	}

	if strings.EqualFold(strings.TrimSpace(text), "cancel") {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled. Nothing was changed since your last answer.")
	}

	// "done" is accepted at any point so a short profile does not mean ten more
	// round trips, but the location is mandatory.
	if isSkipToken(text) && len(text) <= len("skip") {
		if hasRequiredFields(state.Data) {
			return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "Location is required; enter it or `/org setup <org>` later to finish.")
		}
		return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "Setup finished early.")
	}

	if !isSkipToken(text) {
		if err := validateSetupField(field, text); err != nil {
			return c.Send("❌ " + err.Error())
		}
		value := strings.TrimSpace(text)
		if _, err := h.supabase.UpdateCompanyProfile(ctx, companyID, userID, map[string]string{
			field.key: value,
		}); err != nil {
			return c.Send("❌ Could not save " + field.label + ": " + err.Error())
		}
		state.Data[field.key] = value
	} else {
		// Record the skip so a re-run does not re-ask, but leave any value that
		// was entered by an earlier session alone.
		state.Data[field.key] = ""
	}

	if err := h.fsm.SetState(ctx, userID, fsm.StateCompanySetup, state.Data, step+1); err != nil {
		return c.Send("❌ Could not save your progress: " + err.Error())
	}

	if step+1 >= len(companySetupFields) {
		return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "")
	}
	return c.Send(nextSetupQuestion(step+1), keyboards.SkipKeyboard(), tb.ModeMarkdown)
}

// finishCompanySetup clears the session and shows what was recorded, so a
// mistake is visible immediately instead of being discovered by /licenses.
func (h *AdminHandler) finishCompanySetup(c tb.Context, ctx context.Context, userID int64, companyID, orgShort, note string) error {
	h.fsm.ClearState(ctx, userID)

	profile, err := h.supabase.LoadCompanyProfile(ctx, companyID)
	if err != nil {
		return c.Send("✅ Setup finished, but the summary could not be loaded: " + err.Error())
	}
	_ = h.supabase.MarkCompanyProfileComplete(ctx, companyID, userID)

	markup := &tb.ReplyMarkup{}
	markup.Inline(markup.Row(
		tb.Btn{Text: "📦 Add products", Data: "choice:tpl:products"},
		tb.Btn{Text: "📄 Upload licence", Data: "org:" + orgShort + ":lic"},
	))
	markup.Inline(markup.Row(
		tb.Btn{Text: "✏️ Edit details", Data: "choice:edit:"},
		tb.Btn{Text: "👥 Contacts next", Data: "choice:contacts:"},
	))

	header := "✅ *Company setup finished*" + formatNote(note)
	return c.Send(header+"\n\n"+renderCompanyProfileSummary(profile), markup)
}

func companySetupIntro(p *services.CompanyProfile) string {
	filled := countProfileFields(p)
	total := len(companySetupFields)

	return fmt.Sprintf(
		"🏢 *Setting up %s*\nID: `%s`\n\n"+
			"I will ask for %d details, one at a time.\n"+
			"Send `-` to skip any question and `done` to stop early.\n"+
			"Everything is saved as you answer, so nothing is lost if you stop.\n\n"+
			"Already recorded: %d of %d.",
		escapeMD(p.Name), services.ShortID(p.ID), total, filled, total,
	)
}

func nextSetupQuestion(step int) string {
	f := companySetupFields[step]
	return fmt.Sprintf("*%d/%d* — %s\n\nExample: `%s`\n\nSend `-` to skip or `done` to stop.",
		step+1, len(companySetupFields), f.label, f.example)
}

func formatNote(note string) string {
	if note == "" {
		return ""
	}
	return "\n" + note
}

// validateSetupField rejects input the database would refuse anyway, but with a
// message that names the field. A raw Postgres error here tells the operator
// nothing about which of ten questions they got wrong.
func validateSetupField(f setupField, raw string) error {
	v := strings.TrimSpace(raw)

	switch f.key {
	case "name":
		if v == "" {
			return fmt.Errorf("name cannot be empty")
		}
	case "email":
		if !strings.Contains(v, "@") || strings.HasPrefix(v, "@") || strings.HasSuffix(v, "@") {
			return fmt.Errorf("email %q does not look like an address", v)
		}
	case "website":
		if !strings.HasPrefix(strings.ToLower(v), "http://") && !strings.HasPrefix(strings.ToLower(v), "https://") {
			return fmt.Errorf("website must start with http:// or https://, got %q", v)
		}
	case "license_issued_at", "license_expires_at":
		if _, err := services.ParseDate(v); err != nil {
			return fmt.Errorf("%s must be YYYY-MM-DD, got %q", f.key, v)
		}
	}

	// Postgres text columns are generous; refuse only what it is not.
	if len(v) > 2000 {
		return fmt.Errorf("%s is too long (max 2000 characters)", f.key)
	}
	return nil
}

// hasRequiredFields reports whether the answers collected so far satisfy the
// mandatory fields, which is what gates the "done" shortcut.
func hasRequiredFields(data map[string]string) bool {
	for _, f := range companySetupFields {
		if f.required && strings.TrimSpace(data[f.key]) == "" {
			return false
		}
	}
	return true
}

func isSkipToken(s string) bool {
	return skipTokens[strings.ToLower(strings.TrimSpace(s))]
}

func countProfileFields(p *services.CompanyProfile) int {
	vals := []string{p.Location, p.Address, p.Phone, p.Email, p.Website,
		p.Description, p.LicenseNumber, p.LicenseType}
	n := 0
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			n++
		}
	}
	return n
}

// renderCompanyProfileSummary lists only what was actually recorded, so an empty
// row reads as "still missing" rather than as a blank line.
func renderCompanyProfileSummary(p *services.CompanyProfile) string {
	rows := []struct{ label, value string }{
		{"Location", p.Location},
		{"Address", p.Address},
		{"Phone", p.Phone},
		{"Email", p.Email},
		{"Website", p.Website},
		{"Description", p.Description},
		{"Licence no.", p.LicenseNumber},
		{"Licence type", p.LicenseType},
		{"Licence issued", services.FormatDatePtr(p.LicenseIssuedAt)},
		{"Licence expires", services.FormatDatePtr(p.LicenseExpiresAt)},
	}

	var b strings.Builder
	for _, r := range rows {
		v := strings.TrimSpace(r.value)
		if v == "" {
			v = "_missing_"
		} else {
			v = escapeMD(v)
		}
		fmt.Fprintf(&b, "%s: %s\n", r.label, v)
	}
	fmt.Fprintf(&b, "\nProducts: %d", p.ProductCount)
	if p.LicenseExpiresAt != nil {
		if days := daysUntil(*p.LicenseExpiresAt); days < 0 {
			fmt.Fprintf(&b, "\n⚠️ Licence expired %d days ago", -days)
		} else if days <= 60 {
			fmt.Fprintf(&b, "\n⚠️ Licence expires in %d days", days)
		}
	}
	return b.String()
}

// HandleText routes a free-text reply to whichever admin builder is active.
func (h *AdminHandler) HandleText(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetCurrentState(ctx, userID)
	if err != nil {
		return c.Send("Could not read the session. Try again in a moment.")
	}

	switch state {
	case fsm.StateCompanySetup:
		return h.handleOrgSetupStep(c, c.Text())
	case fsm.StateProductCreate:
		return h.handleProductCreateStep(c, c.Text())
	default:
		return nil
	}
}
