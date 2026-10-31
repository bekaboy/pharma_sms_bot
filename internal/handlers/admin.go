package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/httpsms/telegram-bot/internal/authz"
	"github.com/httpsms/telegram-bot/internal/config"
	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// AdminHandler exposes organisation, product, import and channel administration.
//
// Every route is registered through Authorizer.GuardAdmin, so there is no way
// to add an admin command that skips the check.
type AdminHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
	authz    *authz.Authorizer
	// r2 serves licence and product-photo links. May be nil, in which case the
	// views report that storage is unavailable rather than failing opaquely.
	r2 *services.R2Client
	// cfg carries the send pacing, so a dry run reports the same budget a real
	// send would draw on rather than a recomputed one that does not exist.
	cfg config.Config
	// telegram is the direct-message sender.
	telegram *services.TelegramSender
	// buyers renders the wholesaler menu after a self-link. Optional: without it
	// the link still succeeds and the contact gets the static confirmation.
	buyers *BuyerHandler
	// importer renders the importer's own catalogue after the shared product
	// builder finishes. Optional: the admin builder works without it.
	importer *ImporterHandler
	// httpsms sends the importer invite by SMS. Optional: without it the link is
	// still generated and can be forwarded by hand.
	httpsms *services.HTTPSMSClient
	// bulkCSV reads and updates the saved contact library through the API.
	// Optional: without it the Customer contacts screen reports that the
	// service is not configured.
	bulkCSV *services.BulkCSVClient
}

// WithBulkCSVClient attaches the contact-library API client without changing
// every existing test constructor.
func (h *AdminHandler) WithBulkCSVClient(client *services.BulkCSVClient) *AdminHandler {
	h.bulkCSV = client
	return h
}

// WithBuyerHandler lets the self-link flow continue straight into the
// wholesaler menu instead of asking the contact to send /start again.
func (h *AdminHandler) WithBuyerHandler(buyers *BuyerHandler) *AdminHandler {
	h.buyers = buyers
	return h
}

// handleImporterCallback is the public entry point for the own: namespace.
func (h *AdminHandler) handleImporterCallback(c tb.Context, data string) error {
	if h.importer == nil {
		return c.Respond(&tb.CallbackResponse{Text: "Importer menu unavailable", ShowAlert: true})
	}
	return h.importer.HandleCallback(c, data)
}

// WithImporterHandler closes the loop for the shared product builder: after an
// importer adds or edits a product, the next screen must be the importer's
// catalogue, not the admin edit grid.
func (h *AdminHandler) WithImporterHandler(i *ImporterHandler) *AdminHandler {
	h.importer = i
	return h
}

func NewAdminHandler(bot *tb.Bot, supabase *services.SupabaseClient, manager *fsm.Manager, az *authz.Authorizer, r2 *services.R2Client, cfg config.Config, telegram *services.TelegramSender, httpsms *services.HTTPSMSClient) *AdminHandler {
	return &AdminHandler{
		bot: bot, supabase: supabase, fsm: manager, authz: az, r2: r2,
		cfg: cfg, telegram: telegram, httpsms: httpsms,
	}
}

func (h *AdminHandler) RegisterRoutes() {
	g := h.authz.GuardAdmin

	// Organisation CRUD is registered separately (admin_org.go) because it
	// replaced the older /orgs, /org, /org/new, /org/approve, /org/suspend,
	// /org/restore and /org/delete handlers, which could only load the first
	// page of organisations and could not edit them at all.
	h.registerOrgRoutes(g)
	h.registerProductRoutes(g)
	h.registerImportRoutes(g)

	// /start is deliberately NOT registered here. telebot keys handlers by
	// event name, so registering it again here replaced CompanyHandler's
	// handler outright: registration stopped working entirely, and because
	// this one sits behind GuardAdmin a contact could never self-link. The
	// single /start handler in CompanyHandler routes deep-link payloads to
	// handleSelfLink instead.
	h.bot.Handle("/admin", g(h.handleDashboard))
	h.bot.Handle("/submissions", g(h.handleSubmissions))
	h.bot.Handle("/submission", g(h.handleSubmission))
	h.bot.Handle("/import/template", g(h.handleTemplateCommand))
	h.bot.Handle("/help", g(h.handleHelp))
	h.bot.Handle("/staff", g(h.handleStaff))
	h.bot.Handle("/staff/add", g(h.handleStaffAdd))
	h.bot.Handle("/staff/remove", g(h.handleStaffRemove))
	h.bot.Handle("/staff/role", g(h.handleStaffRole))
	h.bot.Handle("/channel", g(h.handleChannelCommand))
	// Registration is not a command: the bot must see the update when an admin
	// adds it to a channel/group, and the handler itself checks the sender.
	h.bot.Handle(tb.OnMyChatMember, h.handleMyChatMember)
	h.bot.Handle("/report", g(h.handleReportCommand))
	h.bot.Handle("/importer", g(h.handleImporterCommand))
	h.bot.Handle("/leads", g(h.handleLeads))
	h.bot.Handle("/digest", g(h.handleDigestCommand))
}

// args returns the words after the command, e.g. /org approve CODE -> ["approve","CODE"]
// args returns the words after the command.
//
// A callback carries no command arguments, and this returns nothing for one.
// It used to read c.Text() unconditionally, and for a callback query telebot
// resolves that to the text of the message the button is attached to. So
// pressing a dashboard button ran the handler with the whole dashboard as its
// argument: "Organisations" searched for "Admin Organisations: 1 active ..."
// and reported that no organisation matched. Any handler that parses arguments
// and is reachable from a button was affected, not just this one.
func args(c tb.Context) []string {
	if c.Callback() != nil {
		return nil
	}
	fields := strings.Fields(c.Text())
	if len(fields) < 2 {
		return nil
	}
	return fields[1:]
}

func (h *AdminHandler) changeStatus(c tb.Context, status, success string) error {
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /org " + strings.TrimPrefix(c.Text(), "/") + " <invite code>")
	}
	code := strings.ToUpper(strings.TrimSpace(a[0]))

	org, err := h.findOrg(c, code)
	if err != nil {
		return c.Send(err.Error())
	}

	ctx := context.Background()
	if err := h.supabase.SetCompanyStatus(ctx, org.ID, status, c.Sender().ID); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("No such organisation.")
		}
		return c.Send("Could not update: " + err.Error())
	}

	// Tell the applicant. An admin decision that only the admin can see leaves
	// the owner waiting indefinitely with no idea what happened.
	h.notifyOwner(ctx, org, status)

	return c.Send(fmt.Sprintf("%s *%s*", success, org.Name))
}

// notifyOwner sends the applicant a Telegram message about a status decision.
// Failures are logged, never surfaced: the admin action already succeeded and
// must not be reported as failed because a notification could not be delivered.
func (h *AdminHandler) notifyOwner(ctx context.Context, org *services.Company, status string) {
	if org == nil || org.TelegramChatID == 0 {
		return
	}

	var text string
	switch status {
	case services.CompanyActive:
		text = fmt.Sprintf("✅ *%s* has been approved by an administrator.\n\nYou now have access to the catalogue.\nSend /products to get started.",
			org.Name)
	case services.CompanySuspended:
		text = fmt.Sprintf("⏸ *%s* has been suspended.\n\nPlease contact the administrator.", org.Name)
	default:
		text = fmt.Sprintf("ℹ️ *%s* status changed to `%s`.", org.Name, status)
	}

	_, err := h.bot.Send(&tb.User{ID: org.TelegramChatID}, text, tb.ModeMarkdown)
	if err != nil {
		log.Printf("could not notify owner of %s (chat %d): %v", org.Name, org.TelegramChatID, err)
		return
	}
	log.Printf("notified owner of %s about status %s", org.Name, status)
}

func (h *AdminHandler) findOrg(c tb.Context, code string) (*services.Company, error) {
	orgs, err := h.supabase.ListCompaniesByStatus(context.Background(), "")
	if err != nil {
		return nil, fmt.Errorf("could not load organisations")
	}
	for i := range orgs {
		if strings.EqualFold(orgs[i].InviteCode, code) {
			return &orgs[i], nil
		}
	}
	return nil, fmt.Errorf("no organisation with that invite code")
}

// ===================== Product review =====================

func (h *AdminHandler) handleSubmissions(c tb.Context) error {
	ctx := context.Background()

	companyFilter := ""
	if a := args(c); len(a) > 0 {
		orgs, err := h.supabase.ListCompaniesByStatus(ctx, "")
		if err != nil {
			return c.Send("Could not load organisations.")
		}
		want := strings.ToUpper(strings.TrimSpace(a[0]))
		for i := range orgs {
			if strings.EqualFold(orgs[i].InviteCode, want) {
				companyFilter = orgs[i].ID
				break
			}
		}
		if companyFilter == "" {
			return c.Send("No organisation with that invite code.")
		}
	}

	items, err := h.supabase.ListSubmissions(ctx, companyFilter, 25)
	if err != nil {
		return c.Send("Could not load submissions.")
	}

	total, _ := h.supabase.CountSubmissions(ctx)
	if len(items) == 0 {
		return c.Send("✅ No products are waiting for review.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📥 *%d awaiting review*\n\n", total)
	for i, m := range items {
		if i >= 15 {
			fmt.Fprintf(&sb, "\n…and %d more\n", len(items)-15)
			break
		}
		price := ""
		if m.Price > 0 {
			price = fmt.Sprintf(" — %.2f", m.Price)
		}
		fmt.Fprintf(&sb, "%d. *%s* (%s)%s\n   id `%s`\n", i+1, m.Name, m.CompanyName, price, m.ID)
	}
	sb.WriteString("\nApprove or reject:\n  /submission approve <id>\n  /submission reject <id> <reason>")

	return c.Send(sb.String(), keyboards.AdminMenu(), tb.ModeMarkdown)
}

func (h *AdminHandler) handleSubmission(c tb.Context) error {
	a := args(c)
	if len(a) < 2 {
		return c.Send("Usage:\n  /submission approve <id>\n  /submission reject <id> <reason>")
	}

	verb := strings.ToLower(a[0])
	id := strings.TrimSpace(a[1])

	var reason string
	if len(a) > 2 {
		reason = strings.Join(a[2:], " ")
	}

	var approve bool
	switch verb {
	case "approve", "a":
		approve = true
	case "reject", "r":
		approve = false
		if reason == "" {
			return c.Send("A rejection needs a reason the company can act on.")
		}
	default:
		return c.Send("Use /submission approve <id> or /submission reject <id> <reason>")
	}

	if err := h.supabase.ReviewMedicine(context.Background(), id, approve, reason, c.Sender().ID); err != nil {
		return c.Send("Could not review: " + err.Error())
	}

	if approve {
		return c.Send("✅ Approved for promotion.")
	}
	return c.Send("❌ Rejected: " + reason)
}

// ===================== Staff =====================

func (h *AdminHandler) handleStaff(c tb.Context) error {
	staff, err := h.supabase.ListStaff(context.Background())
	if err != nil {
		return c.Send("❌ Could not load admins.", errorButtons(dashStaff), tb.ModeMarkdown)
	}

	markup := &tb.ReplyMarkup{}

	if len(staff) == 0 {
		// Previously this answered "/staff/add <telegram id>", which put the
		// syntax back in front of the operator right after they asked for a
		// button.
		inlineRow(markup, tb.Btn{Text: "➕ Add an admin", Data: "staff:new"})
		inlineRow(markup, backRow()...)
		return c.Send("👥 *No admins configured.*\n\n"+
			"Add yourself so you can manage organisations and products.",
			markup, tb.ModeMarkdown)
	}

	var sb strings.Builder
	sb.WriteString("👥 *Admins*\n\n")
	for _, s := range staff {
		// The id used to be printed twice: once as the name when none was set,
		// and again in the trailing backticks. The name is now used when there
		// is one, and a telegram account with no name is described rather than
		// shown as a bare number twice.
		if s.Name != "" {
			fmt.Fprintf(&sb, "• *%s* — %s\n", escapeMD(s.Name), s.Role)
		} else {
			fmt.Fprintf(&sb, "• Telegram `%d` — %s *(no name set)*\n", s.TelegramID, s.Role)
		}
		inlineRow(markup, tb.Btn{
			Text: "⚙️ " + staffLabel(s),
			Data: fmt.Sprintf("staff:view:%d", s.TelegramID),
		})
	}
	inlineRow(markup, tb.Btn{Text: "➕ Add an admin", Data: "staff:new"})
	inlineRow(markup, backRow()...)
	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

// HandleStaffAddText consumes the Telegram id requested by the staff screen's
// Add button. Without this state the prompt was a dead end: the next text fell
// through to the owner handlers, which know nothing about admins.
func (h *AdminHandler) HandleStaffAddText(c tb.Context, text string) error {
	ctx := context.Background()
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 {
		return c.Send("Send a Telegram id, or `cancel`.", adminPromptKeyboard(""), tb.ModeMarkdown)
	}
	if strings.EqualFold(fields[0], "cancel") {
		h.fsm.ClearState(ctx, c.Sender().ID)
		return h.handleStaff(c)
	}

	ids := authz.ParseIDList(fields[0])
	if len(ids) != 1 {
		return c.Send("That is not a single valid Telegram user ID.", adminPromptKeyboard(""), tb.ModeMarkdown)
	}

	role := "admin"
	if len(fields) > 1 {
		role = strings.ToLower(fields[1])
	}
	if !staffRoleValid(role) {
		return c.Send("Role must be `admin`, `operator`, or `viewer`.", adminPromptKeyboard(""), tb.ModeMarkdown)
	}

	if err := h.supabase.AddStaff(ctx, ids[0], role); err != nil {
		return c.Send("❌ Could not add admin: "+err.Error(), adminPromptKeyboard(""), tb.ModeMarkdown)
	}
	h.fsm.ClearState(ctx, c.Sender().ID)
	h.authz.Refresh(ctx)
	if err := c.Send(fmt.Sprintf("✅ Added admin `%d` as *%s*.", ids[0], escapeMD(role)), tb.ModeMarkdown); err != nil {
		return err
	}
	return h.handleStaff(c)
}

func (h *AdminHandler) handleStaffAdd(c tb.Context) error {
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /staff/add <telegram id> [role]")
	}

	ids := authz.ParseIDList(a[0])
	if len(ids) == 0 {
		return c.Send("That is not a valid Telegram user ID.")
	}
	role := "admin"
	if len(a) > 1 {
		role = strings.ToLower(a[1])
	}
	if !staffRoleValid(role) {
		return c.Send("Role must be admin, operator, or viewer.")
	}

	ctx := context.Background()
	for _, id := range ids {
		if err := h.supabase.AddStaff(ctx, id, role); err != nil {
			return c.Send("Could not add admin: " + err.Error())
		}
	}
	h.authz.Refresh(ctx)

	return c.Send(fmt.Sprintf("✅ Added %d admin(s).", len(ids)))
}

func (h *AdminHandler) handleStaffRemove(c tb.Context) error {
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /staff/remove <telegram id>")
	}
	ids := authz.ParseIDList(a[0])
	if len(ids) == 0 {
		return c.Send("That is not a valid Telegram user ID.")
	}

	// Refuse to remove the last admin, which would lock everyone out.
	ctx := context.Background()
	staff, _ := h.supabase.ListStaff(ctx)
	for _, id := range ids {
		if lastAdminBlocked(staff, id, "") {
			return c.Send("That is the last admin. Add another before removing this one.")
		}
	}

	for _, id := range ids {
		if err := h.supabase.SetStaffActive(ctx, id, false); err != nil {
			return c.Send("Could not remove: " + err.Error())
		}
	}
	h.authz.Refresh(ctx)

	return c.Send(fmt.Sprintf("✅ Removed %d admin(s).", len(ids)))
}

func (h *AdminHandler) handleStaffRole(c tb.Context) error {
	a := args(c)
	if len(a) < 2 {
		return c.Send("Usage: /staff/role <telegram id> <admin|operator|viewer>")
	}
	ids := authz.ParseIDList(a[0])
	if len(ids) != 1 {
		return c.Send("Provide exactly one Telegram user ID.")
	}

	role := strings.ToLower(a[1])
	if !staffRoleValid(role) {
		return c.Send("Role must be admin, operator, or viewer.")
	}
	ctx := context.Background()
	staff, _ := h.supabase.ListStaff(ctx)
	if lastAdminBlocked(staff, ids[0], role) {
		return c.Send("That is the last admin. Add another before changing this role.")
	}
	if err := h.supabase.SetStaffRole(ctx, ids[0], role); err != nil {
		return c.Send("Could not set role: " + err.Error())
	}
	h.authz.Refresh(ctx)

	return c.Send("✅ Role updated.")
}
