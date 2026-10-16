package handlers

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// /product add takes a name, an optional price and an optional stock count on
// one line. That is fine for a quick entry and useless for a pharmaceutical
// catalogue, where the fields that make a product identifiable to a pharmacist
// are brand, generic name, strength, dosage form, manufacturer and pack size.
//
// This is the guided builder for those fields. It collects them one question at
// a time, then creates the product in a single write at the end.

type productField struct {
	key      string
	label    string
	example  string
	required bool
	// choice restricts the answer to a fixed set, offered as inline buttons so
	// an invalid dosage form can never reach the database CHECK constraint.
	choice []string
}

var productCreateFields = []productField{
	{key: "name", label: "Product name", example: "Paracetamol 500mg Tablets", required: true},
	{key: "brand", label: "Brand name", example: "Panadol"},
	{key: "generic_name", label: "Generic name", example: "Paracetamol"},
	{key: "strength", label: "Strength", example: "500mg"},
	{key: "dosage_form", label: "Dosage form", example: "tablet", choice: services.DosageFormOptions()},
	{key: "manufacturer", label: "Manufacturer", example: "Acme Pharmaceuticals"},
	{key: "pack_size", label: "Pack size", example: "20 tablets x 10 strips"},
	{key: "price", label: "Price in ETB", example: "12.50"},
	{key: "stock", label: "Stock quantity", example: "300"},
	{key: "category", label: "Category", example: "Analgesic"},
}

// handleProductNewCommand starts the guided builder for one organisation.
func (h *AdminHandler) handleProductNewCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/product new <org> [name]`\n\n" +
			"An org is a short id, a full id, an invite code, or a name prefix.\n" +
			"Example: `/product new acme Paracetamol 500mg`")
	}

	return h.startProductCreate(c, a[0], strings.Join(a[1:], " "))
}

// startProductCreate is the single entry point for the builder, shared by the
// typed command and the inline buttons.
func (h *AdminHandler) startProductCreate(c tb.Context, orgRef, name string) error {
	ctx := context.Background()
	comp, err := h.resolveCompanyForInput(ctx, orgRef)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %s", err.Error()))
	}

	data := map[string]string{
		"company_id": comp.ID,
		"org_short":  services.ShortID(comp.ID),
	}
	step := 0
	// A name typed on the command line is the field the operator most often
	// already knows, so taking it saves the first round trip.
	if name = strings.TrimSpace(name); name != "" {
		if _, err := validateProductField(productCreateFields[0], name); err != nil {
			return c.Send("❌ " + err.Error())
		}
		data["name"] = name
		step = 1
	}

	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateProductCreate, data, step); err != nil {
		return c.Send("❌ Could not start the product builder: " + err.Error())
	}

	if step >= len(productCreateFields) {
		return h.finishProductCreate(c, ctx, c.Sender().ID)
	}
	return c.Send(nextProductQuestion(0, step))
}

// handleProductCreateStep consumes one answer and asks the next question.
func (h *AdminHandler) handleProductCreateStep(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The product session expired. Send `/product new <org>` to start again.")
	}

	companyID := state.Data["company_id"]
	if companyID == "" {
		h.fsm.ClearState(ctx, userID)
		return c.Send("❌ This session has no organisation attached. Start again with `/product new <org>`.")
	}

	if strings.EqualFold(strings.TrimSpace(text), "cancel") {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled. No product was created.")
	}

	if isSkipToken(text) {
		// Only the name is worth blocking on; everything else is optional and a
		// half-filled catalogue entry is still findable.
		if !hasAnyInput(state.Data) {
			return c.Send("A product needs at least a name. Send the product name, or `cancel` to stop.")
		}
		if strings.EqualFold(strings.TrimSpace(text), "done") ||
			(state.Step >= len(productCreateFields)-1 && state.Step > 0) {
			return h.finishProductCreate(c, ctx, userID)
		}
	}

	step := state.Step
	if step < 0 || step >= len(productCreateFields) {
		return h.finishProductCreate(c, ctx, userID)
	}
	field := productCreateFields[step]

	if !isSkipToken(text) {
		value, err := validateProductField(field, text)
		if err != nil {
			if len(field.choice) > 0 {
				return c.Send("❌ "+err.Error(), dosageFormKeyboard(field.choice, step))
			}
			return c.Send("❌ " + err.Error())
		}
		state.Data[field.key] = value
	} else if field.required {
		return c.Send("❌ " + field.label + " is required.")
	}

	if err := h.fsm.SetState(ctx, userID, fsm.StateProductCreate, state.Data, step+1); err != nil {
		return c.Send("❌ Could not save your progress: " + err.Error())
	}

	if step+1 >= len(productCreateFields) {
		return h.finishProductCreate(c, ctx, userID)
	}
	return c.Send(nextProductQuestion(step+1, step+1))
}

// finishProductCreate turns the collected answers into one product.
func (h *AdminHandler) finishProductCreate(c tb.Context, ctx context.Context, userID int64) error {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The product session expired before it could be saved.")
	}
	h.fsm.ClearState(ctx, userID)

	d := state.Data
	name := strings.TrimSpace(d["name"])
	if name == "" {
		return c.Send("❌ No product name was given, so nothing was created.")
	}

	in := services.NewProduct{
		CompanyID:    d["company_id"],
		Name:         name,
		Brand:        d["brand"],
		GenericName:  d["generic_name"],
		Strength:     d["strength"],
		DosageForm:   strings.ToLower(d["dosage_form"]),
		Manufacturer: d["manufacturer"],
		PackSize:     d["pack_size"],
		Price:        services.ParsePrice(d["price"]),
		StockQty:     services.ParseIntDefault(d["stock"], 0),
		Category:     d["category"],
	}

	created, err := h.supabase.CreateProduct(ctx, in, userID)
	if err != nil {
		return c.Send("❌ Could not create the product: " + err.Error())
	}

	markup := &tb.ReplyMarkup{}
	markup.Inline(markup.Row(
		tb.Btn{Text: "➕ Add another", Data: "pnew:" + d["org_short"]},
		tb.Btn{Text: "📷 Add photo", Data: "prod:" + services.ShortID(created.ID) + ":img"},
	))
	markup.Inline(markup.Row(
		tb.Btn{Text: "✅ Done with products", Data: "choice:contacts:"},
	))

	msg := fmt.Sprintf("✅ Created *%s*", escapeMD(created.Name)) +
		fmt.Sprintf("\nID: `%s`", services.ShortID(created.ID))
	for _, r := range []struct{ label, value string }{
		{"Brand", created.Brand},
		{"Generic", created.GenericName},
		{"Strength", created.Strength},
		{"Form", created.DosageForm},
		{"Pack", created.PackSize},
		{"Price", services.PriceText(created.Price)},
		{"Stock", services.StockText(created.StockQty)},
	} {
		if v := strings.TrimSpace(r.value); v != "" {
			msg += fmt.Sprintf("\n%s: %s", r.label, escapeMD(v))
		}
	}
	msg += "\n\nAdd another field later with `/product <id> <field> <value>`."
	return c.Send(msg, markup)
}

func nextProductQuestion(n, step int) string {
	f := productCreateFields[step]
	head := fmt.Sprintf("*%d/%d* — %s\n\nExample: `%s`", step+1, len(productCreateFields), f.label, f.example)
	if len(f.choice) > 0 {
		return head + "\n\nUse the buttons below or type one of: " + strings.Join(f.choice, ", ")
	}
	return head + "\n\nSend `-` to skip."
}

func dosageFormKeyboard(options []string, step int) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	row := make([]tb.Btn, 0, 3)
	for _, opt := range options {
		row = append(row, tb.Btn{Text: opt, Data: fmt.Sprintf("prodform:%s:%d", opt, step)})
		if len(row) == 3 {
			markup.Inline(markup.Row(row...))
			row = row[:0]
		}
	}
	if len(row) > 0 {
		markup.Inline(markup.Row(row...))
	}
	return markup
}

// validateProductField returns the normalised value to store.
func validateProductField(f productField, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", fmt.Errorf("%s cannot be empty", f.label)
	}
	if len(v) > 300 {
		return "", fmt.Errorf("%s is too long (max 300 characters)", f.label)
	}

	switch f.key {
	case "price":
		// ParsePrice returns 0 for anything it cannot read, so testing the
		// parsed value would accept "free" or "call" as a price of zero. The
		// string itself has to parse.
		if _, ok := parseStrictNumber(v); !ok {
			return "", fmt.Errorf("price %q is not a number", v)
		}
		return v, nil
	case "stock":
		if _, ok := parseStrictNumber(v); !ok {
			return "", fmt.Errorf("stock %q is not a number", v)
		}
		return v, nil
	case "dosage_form":
		lower := strings.ToLower(v)
		for _, opt := range f.choice {
			if lower == opt {
				return lower, nil
			}
		}
		return "", fmt.Errorf("%q is not a valid dosage form; use one of: %s",
			v, strings.Join(f.choice, ", "))
	}
	return v, nil
}

// parseStrictNumber reports whether s is a number, tolerating the same currency
// prefix and thousands separator ParsePrice strips. It is deliberately separate
// from ParsePrice: that one returns 0 for unparseable input because its callers
// use it to clamp, which is the wrong behaviour when the operator is about to
// store the result.
func parseStrictNumber(s string) (float64, bool) {
	v := strings.TrimSpace(s)
	for _, p := range []string{"ETB", "etb", "ETB ", "Br", "br"} {
		v = strings.TrimPrefix(v, p)
	}
	v = strings.ReplaceAll(strings.TrimSpace(v), ",", "")
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func hasAnyInput(data map[string]string) bool {
	for k, v := range data {
		if k == "company_id" || k == "org_short" {
			continue
		}
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// resolveCompanyForInput accepts whatever identifier the operator has and gives
// a message that says what to type instead of a bare error.
func (h *AdminHandler) resolveCompanyForInput(ctx context.Context, ref string) (*services.Company, error) {
	comp, err := h.supabase.ResolveCompany(ctx, ref)
	if err == nil {
		return comp, nil
	}
	if ref == "" {
		return nil, fmt.Errorf("no organisation given")
	}

	// Fall back to a name search, since typing a 12-character id for a quick
	// entry is friction the operator does not need.
	found, searchErr := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		Search: ref, Offset: 0, Limit: 1,
	})
	if searchErr != nil || found.Empty() {
		return nil, fmt.Errorf("no organisation matches %q. Use `/orgs` to see them.", ref)
	}
	return &services.Company{ID: found.Items[0].ID, Name: found.Items[0].Name}, nil
}

// escapeMD escapes the inline markdown that would otherwise break a field
// value. An ampersand or an underscore is extremely common in a company name or
// a product title, and an unescaped one makes the rest of the message render as
// emphasis or vanish entirely.
func escapeMD(s string) string {
	r := strings.NewReplacer("_", "\\_", "*", "\\*", "`", "\\`", "[", "\\[")
	return r.Replace(s)
}

// handleProductNewCallback starts the builder from the "➕ Another product"
// button, where the organisation is already known and only its short id was
// carried in the payload.
func (h *AdminHandler) handleProductNewCallback(c tb.Context, data string) error {
	return h.startProductCreate(c, strings.TrimPrefix(data, "pnew:"), "")
}

// handleDosageFormCallback applies a dosage form chosen from the inline buttons.
func (h *AdminHandler) handleDosageFormCallback(c tb.Context, data string) error {
	ctx := context.Background()
	parts := strings.Split(strings.TrimPrefix(data, "prodform:"), ":")
	if len(parts) != 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad request", ShowAlert: true})
	}
	form, step := parts[0], services.ParseIntDefault(parts[1], -1)

	// A stale button from an abandoned session must not resurrect it, so the
	// step is checked against the live state rather than trusted from the
	// payload, where anyone could edit it.
	userID := c.Sender().ID
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductCreate || state.Step != step {
		return c.Respond(&tb.CallbackResponse{
			Text: "That question is no longer active. Send the next answer as text.", ShowAlert: true,
		})
	}

	state.Data["dosage_form"] = form
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductCreate, state.Data, step+1); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Could not save", ShowAlert: true})
	}

	if step+1 >= len(productCreateFields) {
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.finishProductCreate(c, ctx, userID)
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return c.Send(nextProductQuestion(step+1, step+1))
}
