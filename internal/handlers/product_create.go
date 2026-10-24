package handlers

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The manual product builder.
//
// A medicine is identified by generic name, brand, strength and dosage form; a
// piece of equipment by its name and specification. Both can carry a price,
// bulk terms and packaging counts. The builder asks one question at a time so
// the operator can skip what they do not have and stop when the entry is
// complete.

type productField struct {
	key     string
	label   string
	example string
	// choice restricts the answer to a fixed set, offered as inline buttons so
	// an invalid value can never reach the database CHECK constraint.
	choice []string
}

var productCreateFields = []productField{
	{key: "product_type", label: "Product type", example: "medicine",
		choice: services.ProductTypeOptions()},
	{key: "generic_name", label: "Generic name (medicines)", example: "Paracetamol"},
	{key: "equipment_name", label: "Equipment name (devices)", example: "Digital thermometer"},
	{key: "brand", label: "Brand name", example: "Panadol"},
	{key: "dosage_form", label: "Dosage form", example: "tablet", choice: services.DosageFormOptions()},
	{key: "strength", label: "Strength", example: "500mg"},
	{key: "equipment_info", label: "Equipment description", example: "Non-contact infrared"},
	{key: "expiry", label: "Expiry (YYYY-MM-DD)", example: "2027-06-30"},
	{key: "origin_country", label: "Manufactured in", example: "India"},
	{key: "price", label: "Unit price in ETB", example: "12.50"},
	{key: "bulk_price", label: "Bulk price in ETB", example: "110.00"},
	{key: "bulk_min_qty", label: "Bulk minimum quantity", example: "20"},
	{key: "units_per_box", label: "Units per box", example: "20"},
	{key: "boxes_per_carton", label: "Boxes per carton", example: "10"},
	{key: "stock", label: "Stock quantity", example: "300"},
}

// handleProductNewCommand starts the guided builder for one organisation.
func (h *AdminHandler) handleProductNewCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/product new <org>`\n\n" +
			"An org is a short id, a full id, an invite code, or a name prefix.\n" +
			"Example: `/product new acme`\n\n" +
			"The builder asks for the type, name and packaging one question at a time.")
	}
	return h.startProductCreate(c, a[0])
}

// startProductCreate is the single entry point for the builder, shared by the
// typed command and the inline buttons.
func (h *AdminHandler) startProductCreate(c tb.Context, orgRef string) error {
	return h.startProductCreateFor(c, orgRef, "")
}

// startProductCreateFor starts the shared builder with an optional promotion
// status. Importer self-service passes submitted; the admin path leaves it
// empty, which CreateProduct defaults to draft.
func (h *AdminHandler) startProductCreateFor(c tb.Context, orgRef, promotionStatus string) error {
	ctx := context.Background()
	h.clearLicenceUploadState(ctx, c.Sender().ID)
	comp, err := h.resolveCompanyForInput(ctx, orgRef)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %s", err.Error()))
	}

	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))

	data := map[string]string{
		"company_id": comp.ID,
		"org_short":  services.ShortID(comp.ID),
	}
	if promotionStatus != "" {
		data["promotion_status"] = promotionStatus
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateProductCreate, data, 0); err != nil {
		return c.Send("❌ Could not start the product builder: " + err.Error())
	}
	return c.Send(fmt.Sprintf("📦 *Create product for %s*\n\n%s",
		escapeMD(comp.Name), nextProductQuestion(0, 0)),
		productQuestionKeyboard(&services.FSMState{State: fsm.StateProductCreate, Data: data, Step: 0}),
		tb.ModeMarkdown)
}

func (h *AdminHandler) renderNewProductOrgPicker(c tb.Context, offset int) error {
	page, err := h.supabase.FindCompanies(context.Background(), services.CompanyQuery{
		Offset: offset,
		Limit:  callbackPageSize,
	})
	if err != nil {
		return Screen{Text: "❌ Could not load organisations.", Markup: errorButtons(dashNewProduct)}.Send(c)
	}
	if page.Empty() {
		return Screen{
			Text:   "📦 *No organisations yet.*\n\nCreate one first, then add products to it.",
			Markup: onboardingButtons(),
		}.Send(c)
	}

	markup := &tb.ReplyMarkup{}
	for _, o := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: orgButtonLabel(o),
			Data: "npo:" + services.ShortID(o.ID),
		})
	}

	var nav []tb.Btn
	if page.HasPrev() {
		prev := page.Offset - page.Limit
		if prev < 0 {
			prev = 0
		}
		nav = append(nav, tb.Btn{Text: "◀️", Data: fmt.Sprintf("np:%d", prev)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "▶️", Data: fmt.Sprintf("np:%d", page.NextOffset())})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup, backRow()...)

	return Screen{
		Text: fmt.Sprintf("📦 *New product* — %s\n\nWhich organisation is the product for?",
			PageHint(page)),
		Markup: markup,
	}.Send(c)
}

func (h *AdminHandler) handleNewProductCallback(c tb.Context, data string) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	if strings.HasPrefix(data, "npo:") {
		return h.startProductCreate(c, strings.TrimPrefix(data, "npo:"))
	}
	offset := services.ParseIntDefault(strings.TrimPrefix(data, "np:"), 0)
	return h.renderNewProductOrgPicker(c, offset)
}

// handleProductCancelCallback returns the builder to the organisation's product
// section instead of the dashboard. The callback carries the short id because
// the FSM state is cleared before the organisation is resolved.
func (h *AdminHandler) handleProductCancelCallback(c tb.Context, data string) error {
	short := strings.TrimPrefix(data, "prodcancel:")
	ctx := context.Background()
	h.fsm.ClearState(ctx, c.Sender().ID)
	if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
		return err
	}
	if short == "" {
		return h.renderDashboard(c)
	}
	comp, err := h.supabase.ResolveCompany(ctx, short)
	if err != nil {
		return h.renderDashboard(c)
	}
	return h.showOrgProductsMenu(c, comp)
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

	trimmed := strings.TrimSpace(text)
	if strings.EqualFold(trimmed, "cancel") {
		return h.cancelProductCreate(c, ctx, userID, state)
	}

	step := state.Step
	if step < 0 || step >= len(productCreateFields) {
		return h.finishProductCreate(c, ctx, userID)
	}
	field := productCreateFields[step]

	if strings.EqualFold(trimmed, "done") {
		if !productHasIdentity(state.Data) {
			return h.promptProductIdentity(c, ctx, userID, state)
		}
		return h.finishProductCreate(c, ctx, userID)
	}

	if isSkipToken(trimmed) {
		// A skip leaves no value but still moves on: the builder is a way to
		// fill what is known, not a form that refuses a partial entry.
	} else {
		value, err := validateProductField(field, trimmed)
		if err != nil {
			keyboard := productQuestionKeyboard(state)
			return c.Send("❌ "+err.Error(), keyboard, tb.ModeMarkdown)
		}
		state.Data[field.key] = value
	}

	return h.advanceProductCreate(c, ctx, userID, state, step)
}

func (h *AdminHandler) cancelProductCreate(c tb.Context, ctx context.Context, userID int64, state *services.FSMState) error {
	orgShort := ""
	if state != nil {
		orgShort = state.Data["org_short"]
	}
	h.fsm.ClearState(ctx, userID)
	if orgShort == "" {
		return c.Send("Cancelled. No product was created.")
	}
	comp, err := h.supabase.ResolveCompany(ctx, orgShort)
	if err != nil {
		return c.Send("Cancelled. No product was created.")
	}
	return h.showOrgProductsMenu(c, comp)
}

// advanceProductCreate is the single place that moves the manual builder on.
// Typed answers, choice buttons and Skip all use it, so their behaviour cannot
// drift apart.
func (h *AdminHandler) advanceProductCreate(c tb.Context, ctx context.Context, userID int64, state *services.FSMState, step int) error {
	if step >= 0 && step < len(productCreateFields) && productCreateFields[step].key == "product_type" {
		state.Data["product_type"] = normalizeProductCreateType(state.Data["product_type"])
	}
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductCreate, state.Data, step+1); err != nil {
		return c.Send("❌ Could not save your progress: " + err.Error())
	}
	if step+1 >= len(productCreateFields) {
		return h.finishProductCreate(c, ctx, userID)
	}
	next := &services.FSMState{State: fsm.StateProductCreate, Data: state.Data, Step: step + 1}
	return c.Send(nextProductQuestion(step+1, step+1), productQuestionKeyboard(next), tb.ModeMarkdown)
}

// finishProductCreate turns the collected answers into one product.
func (h *AdminHandler) finishProductCreate(c tb.Context, ctx context.Context, userID int64) error {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The product session expired before it could be saved.")
	}
	d := state.Data

	if !productHasIdentity(d) {
		return h.promptProductIdentity(c, ctx, userID, state)
	}

	productType := normalizeProductCreateType(d["product_type"])

	var expiry *time.Time
	if raw := strings.TrimSpace(d["expiry"]); raw != "" {
		parsed, err := services.ParseDate(raw)
		if err != nil {
			return c.Send("❌ Expiry must be a date like 2027-06-30.")
		}
		expiry = &parsed
	}

	in := services.NewProduct{
		CompanyID:       d["company_id"],
		ProductType:     productType,
		GenericName:     d["generic_name"],
		EquipmentName:   d["equipment_name"],
		Brand:           d["brand"],
		Strength:        d["strength"],
		DosageForm:      strings.ToLower(d["dosage_form"]),
		EquipmentInfo:   d["equipment_info"],
		OriginCountry:   d["origin_country"],
		ExpiryDate:      expiry,
		Price:           services.ParsePrice(d["price"]),
		BulkPrice:       services.ParsePrice(d["bulk_price"]),
		BulkMinQty:      services.ParseIntDefault(d["bulk_min_qty"], 0),
		UnitsPerBox:     services.ParseIntDefault(d["units_per_box"], 0),
		BoxesPerCarton:  services.ParseIntDefault(d["boxes_per_carton"], 0),
		StockQty:        services.ParseIntDefault(d["stock"], 0),
		PromotionStatus: d["promotion_status"],
	}

	created, err := h.supabase.CreateProduct(ctx, in, userID)
	if err != nil {
		return c.Send("❌ Could not create the product: " + err.Error())
	}

	orgShort := d["org_short"]
	productShort := services.ShortID(created.ID)
	_ = h.fsm.SetActiveOrg(ctx, userID, orgShort)
	_ = h.fsm.SetActiveProduct(ctx, userID, productShort)

	d["product_short"] = productShort
	d["product_name"] = created.Name
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductImage, d, 0); err != nil {
		return h.sendProductCreated(c, created, orgShort)
	}
	return h.promptProductImage(c, created.Name)
}

// promptProductIdentity gives a product with no name-producing field a direct
// way back to one of them instead of leaving the builder at a dead end.
func (h *AdminHandler) promptProductIdentity(c tb.Context, ctx context.Context, userID int64, state *services.FSMState) error {
	markup := &tb.ReplyMarkup{}
	for _, key := range []string{"generic_name", "equipment_name", "brand"} {
		step := productFieldIndex(key)
		if step < 0 {
			continue
		}
		inlineRow(markup, tb.Btn{
			Text: productCreateFields[step].label,
			Data: fmt.Sprintf("prodjump:%d", step),
		})
	}
	inlineRow(markup, tb.Btn{Text: "❌ Cancel", Data: productCancelData(state)})
	return c.Send("❌ This product needs at least one name.\n\nWhich do you have?", markup, tb.ModeMarkdown)
}

// handleProductJumpCallback moves the builder back to an identity field after
// the all-empty identity check.
func (h *AdminHandler) handleProductJumpCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	step := services.ParseIntDefault(strings.TrimPrefix(data, "prodjump:"), -1)
	if step < 0 || step >= len(productCreateFields) {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer available.", ShowAlert: true})
	}
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductCreate {
		return c.Respond(&tb.CallbackResponse{Text: "That product session has expired.", ShowAlert: true})
	}
	if key := productCreateFields[step].key; key != "generic_name" && key != "equipment_name" && key != "brand" {
		return c.Respond(&tb.CallbackResponse{Text: "That is not an identity field.", ShowAlert: true})
	}
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductCreate, state.Data, step); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Could not save", ShowAlert: true})
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	next := &services.FSMState{State: fsm.StateProductCreate, Data: state.Data, Step: step}
	return c.Send(nextProductQuestion(step, step), productQuestionKeyboard(next), tb.ModeMarkdown)
}

// promptProductImage asks for the optional final picture. The product row has
// already been created; Skip is therefore a completion, not a cancellation.
func (h *AdminHandler) promptProductImage(c tb.Context, productName string) error {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "⏭️ Done", Data: "prodimg:skip"})
	return c.Send(fmt.Sprintf("📷 *Product image — %s*\n\nAttach a JPG or PNG, or tap Done.",
		escapeMD(productName)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) handleProductImageText(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductImage {
		return c.Send("That product image step has expired. Open the product and use Add product image.")
	}
	if isSkipToken(strings.TrimSpace(text)) {
		return h.finishProductImage(c, ctx, userID)
	}
	return h.promptProductImage(c, state.Data["product_name"])
}

func (h *AdminHandler) handleProductImageSkipCallback(c tb.Context) error {
	if err := c.Respond(&tb.CallbackResponse{Text: "Done"}); err != nil {
		return err
	}
	return h.finishProductImage(c, context.Background(), c.Sender().ID)
}

// finishProductImage clears the final step and shows the product that was
// created, whether an image was attached or skipped.
func (h *AdminHandler) finishProductImage(c tb.Context, ctx context.Context, userID int64) error {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductImage {
		return c.Send("That product image step has expired. Open the product from Edit products.")
	}
	productShort := state.Data["product_short"]
	orgShort := state.Data["org_short"]
	h.fsm.ClearState(ctx, userID)

	product, err := h.supabase.ProductByShortID(ctx, productShort)
	if err != nil {
		return c.Send("✅ Product saved. Open Products to finish editing it.",
			nextStepHint("📦 Products", "orgp:"+orgShort), tb.ModeMarkdown)
	}
	return h.sendProductCreated(c, product, orgShort)
}

func (h *AdminHandler) sendProductCreated(c tb.Context, created *services.MedicineListItem, orgShort string) error {
	productShort := services.ShortID(created.ID)
	if h.importer != nil {
		if profile, err := h.supabase.FindImporterForChat(context.Background(), c.Sender().ID); err == nil &&
			profile != nil && profile.ID == created.CompanyID {
			h.notifyAdminPromotion(fmt.Sprintf("📨 *%s* submitted *%s* for promotion.",
				escapeMD(profile.Name), escapeMD(created.Name)), productShort)
			if err := c.Send("✅ Submitted for review: *"+escapeMD(created.Name)+"*", tb.ModeMarkdown); err != nil {
				return err
			}
			return h.importer.showProduct(c, profile, productShort)
		}
	}
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "➕ Add another", Data: "orgpc:" + orgShort},
		tb.Btn{Text: "📷 Add product image", Data: "prd:" + productShort + ":img"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📦 Products", Data: "orgp:" + orgShort},
		homeButton(),
	)

	var sb strings.Builder
	fmt.Fprintf(&sb, "✅ Created *%s*\nID: `%s`\nType: %s",
		escapeMD(created.Name), productShort, services.ProductTypeLabel(created.ProductType))
	for _, r := range []struct{ label, value string }{
		{"Generic", created.GenericName},
		{"Equipment", created.EquipmentName},
		{"Brand", created.Brand},
		{"Strength", created.Strength},
		{"Form", created.DosageForm},
		{"Info", created.EquipmentInfo},
		{"Origin", created.OriginCountry},
		{"Price", services.PriceText(created.Price)},
		{"Stock", services.StockText(created.StockQty)},
	} {
		if v := strings.TrimSpace(r.value); v != "" {
			fmt.Fprintf(&sb, "\n%s: %s", r.label, escapeMD(v))
		}
	}
	if created.BulkPrice > 0 || created.BulkMinQty > 0 {
		fmt.Fprintf(&sb, "\nBulk: %s for %d+", services.PriceText(created.BulkPrice), created.BulkMinQty)
	}
	if created.UnitsPerBox > 0 || created.BoxesPerCarton > 0 {
		fmt.Fprintf(&sb, "\nPackaging: %d per box · %d boxes per carton",
			created.UnitsPerBox, created.BoxesPerCarton)
	}
	if created.ExpiryDate != nil {
		fmt.Fprintf(&sb, "\nExpiry: %s", created.ExpiryDate.Format("2006-01-02"))
	}
	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

func normalizeProductCreateType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || !services.ValidProductType(value) {
		return services.ProductTypeGeneral
	}
	return value
}

func productFieldIndex(key string) int {
	for i, f := range productCreateFields {
		if f.key == key {
			return i
		}
	}
	return -1
}

// productHasIdentity reports whether enough has been collected for
// ComposeProductName to produce a name.
func productHasIdentity(d map[string]string) bool {
	for _, key := range []string{"generic_name", "equipment_name", "brand"} {
		if strings.TrimSpace(d[key]) != "" {
			return true
		}
	}
	return false
}

func nextProductQuestion(n, step int) string {
	f := productCreateFields[step]
	head := fmt.Sprintf("*%d/%d* — %s", step+1, len(productCreateFields), f.label)
	if f.example != "" {
		head += fmt.Sprintf("\n\nExample: `%s`", f.example)
	}
	switch {
	case f.key == "product_type":
		return head + "\n\nTap an option below, type it, or tap Skip (no type)."
	case len(f.choice) > 0:
		return head + "\n\nTap an option below, type it, or tap Skip."
	case f.key == "expiry":
		return head + "\n\nSend `-` to skip."
	case f.key == "generic_name":
		return head + "\n\nSend `-` to skip (for equipment)."
	case f.key == "equipment_name":
		return head + "\n\nSend `-` to skip (for medicines)."
	}
	return head + "\n\nSend `-` to skip, or `done` to finish now."
}

// productQuestionKeyboard offers the choices for the current question. It
// returns a skip keyboard for free-text questions, so "skip" is always one tap
// away.
func productQuestionKeyboard(state *services.FSMState) *tb.ReplyMarkup {
	if state == nil || state.Step < 0 || state.Step >= len(productCreateFields) {
		return adminPromptKeyboard("")
	}
	field := productCreateFields[state.Step]
	if len(field.choice) == 0 {
		return productPromptKeyboard(state, fmt.Sprintf("prodskip:%d", state.Step))
	}

	markup := &tb.ReplyMarkup{}
	row := make([]tb.Btn, 0, 3)
	for _, opt := range field.choice {
		data := fmt.Sprintf("prodform:%s:%d", opt, state.Step)
		if field.key == "product_type" {
			data = fmt.Sprintf("ptype:%s:%d", opt, state.Step)
		}
		row = append(row, tb.Btn{Text: productChoiceLabel(field.key, opt), Data: data})
		if len(row) == 3 {
			inlineRow(markup, row...)
			row = row[:0]
		}
	}
	if len(row) > 0 {
		inlineRow(markup, row...)
	}
	inlineRow(markup,
		tb.Btn{Text: "⏭️ Skip", Data: fmt.Sprintf("prodskip:%d", state.Step)},
		tb.Btn{Text: "❌ Cancel", Data: productCancelData(state)},
	)
	return markup
}

func productCancelData(state *services.FSMState) string {
	if state != nil && state.Data["org_short"] != "" {
		return "prodcancel:" + state.Data["org_short"]
	}
	return cbAdminCancel
}

func productPromptKeyboard(state *services.FSMState, skipData string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	row := make([]tb.Btn, 0, 2)
	if skipData != "" {
		row = append(row, tb.Btn{Text: "⏭️ Skip", Data: skipData})
	}
	row = append(row, tb.Btn{Text: "❌ Cancel", Data: productCancelData(state)})
	inlineRow(m, row...)
	return m
}

func productChoiceLabel(key, value string) string {
	if key == "product_type" {
		return services.ProductTypeLabel(value)
	}
	return value
}

// dosageFormKeyboard keeps the old entry point working for callers that only
// have the options and the step.
func dosageFormKeyboard(options []string, step int) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	row := make([]tb.Btn, 0, 3)
	for _, opt := range options {
		row = append(row, tb.Btn{Text: opt, Data: fmt.Sprintf("prodform:%s:%d", opt, step)})
		if len(row) == 3 {
			inlineRow(markup, row...)
			row = row[:0]
		}
	}
	if len(row) > 0 {
		inlineRow(markup, row...)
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
	case "product_type":
		lower := strings.ToLower(v)
		if services.ValidProductType(lower) {
			return lower, nil
		}
		return "", fmt.Errorf("%q is not a valid product type; use medicine, equipment or general", v)
	case "price", "bulk_price":
		if _, ok := parseStrictNumber(v); !ok {
			return "", fmt.Errorf("%s %q is not a number", f.label, v)
		}
		return v, nil
	case "stock", "bulk_min_qty", "units_per_box", "boxes_per_carton":
		n, ok := parseStrictNumber(v)
		if !ok || n < 0 || n != float64(int(n)) {
			return "", fmt.Errorf("%s must be a whole number, got %q", f.label, v)
		}
		return strconv.Itoa(int(n)), nil
	case "expiry":
		if _, err := services.ParseDate(v); err != nil {
			return "", fmt.Errorf("expiry must be a date like 2027-06-30, got %q", v)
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
	return h.startProductCreate(c, strings.TrimPrefix(data, "pnew:"))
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

	field := productCreateFields[step]
	value, err := validateProductField(field, form)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: err.Error(), ShowAlert: true})
	}
	state.Data[field.key] = value
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.advanceProductCreate(c, ctx, userID, state, step)
}

// handleProductSkipCallback advances a choice question without storing a value.
func (h *AdminHandler) handleProductSkipCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	step := services.ParseIntDefault(strings.TrimPrefix(data, "prodskip:"), -1)
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductCreate || state.Step != step {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
	}
	if step < 0 || step >= len(productCreateFields) {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
	}
	if err := c.Respond(&tb.CallbackResponse{Text: "Skipped"}); err != nil {
		return err
	}
	return h.advanceProductCreate(c, ctx, userID, state, step)
}

// handleProductTypeCallback applies a tapped product type in either the builder
// or the edit screen.
func (h *AdminHandler) handleProductTypeCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	parts := strings.Split(strings.TrimPrefix(data, "ptype:"), ":")
	productType := strings.ToLower(parts[0])
	if !services.ValidProductType(productType) {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown product type", ShowAlert: true})
	}
	step := -1
	if len(parts) > 1 {
		step = services.ParseIntDefault(parts[1], -1)
	}

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
	}

	switch state.State {
	case fsm.StateProductCreate:
		if state.Step >= 0 && state.Step < len(productCreateFields) &&
			productCreateFields[state.Step].key == "product_type" {
			step = state.Step
		}
		if step < 0 || step >= len(productCreateFields) ||
			productCreateFields[step].key != "product_type" {
			return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
		}
		state.Data["product_type"] = productType
		if err := c.Respond(&tb.CallbackResponse{Text: services.ProductTypeLabel(productType)}); err != nil {
			return err
		}
		return h.advanceProductCreate(c, ctx, userID, state, step)

	case fsm.StateProductEditField:
		if state.Data["field"] != "product_type" {
			return c.Respond(&tb.CallbackResponse{Text: "That field is not open.", ShowAlert: true})
		}
		if err := h.applyProductEdit(ctx, userID, state, "product_type", productType); err != nil {
			return c.Respond(&tb.CallbackResponse{Text: "❌ " + err.Error()})
		}
		if err := c.Respond(&tb.CallbackResponse{Text: "Type updated"}); err != nil {
			return err
		}
		product, err := h.supabase.ProductByShortID(ctx, state.Data["product_short"])
		if err != nil {
			return c.Send("✅ Type updated.")
		}
		return h.showProductEditMenu(c, product)
	}

	return c.Respond(&tb.CallbackResponse{Text: "Nothing to update", ShowAlert: true})
}
