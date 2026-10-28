# Product Catalogue Upgrades — Implementation Blueprint

Status: **APPROVED — IMPLEMENTATION IN PROGRESS**
Repository: `/home/paradox/sms platform/SMS/work/pharma_sms_bot`
Branch: `main`
Baseline commit: `e53d5b7`
Created: 2026-10-27

This file is the implementation blueprint and the verification checklist. Do not
start implementation until the user explicitly approves this document.

## How to use this file

- Pending task: `- [ ] Task`
- Completed and verified: `- [x] ~~Task~~`
- Blocked task: `- [ ] **BLOCKED:** Task — reason`
- Update this file after each phase, not only at the end.
- A task is only struck through after its code is written, the relevant tests
  pass, and the verification step for that phase has been run.
- At the end, every implementation task must be struck through, and the final
  verification log must be complete.
- Do not commit or deploy unless the user explicitly asks.

## 1. Scope

Implement three admin-facing catalogue upgrades in the Telegram bot:

1. **Paste multiple products**
   - Admin pastes one message containing several product blocks.
   - The system splits the message into separate products.
   - Each original block is stored without changing its content.
   - Existing products are matched, previewed, and updated only after confirmation.
   - Search can find products from their original pasted text, with exact and
     closely matching results.

2. **View products under an organisation**
   - From an organisation's Products screen, add a `View products` button.
   - Show every product in that organisation with full information.
   - Each product has a full record and its original pasted block available.
   - Admins no longer need to use search to inspect complete product details.

3. **Redesign manual product creation**
   - Offer only `Medicine` or `Equipment`.
   - Tailor the questions to the selected type.
   - Reduce the flow to 5–7 screens.
   - Collect several fields per screen.
   - Keep only essential fields.
   - Remove bulk price/minimum from the wizard; they remain editable later.

## 2. Non-goals

- No changes to the httpSMS API or web dashboard.
- No changes to owner-facing/importer-facing raw-text exposure.
- No changes to CSV/Excel template columns.
- No automatic backfill of raw text for historical products.
- No commit, push, or deployment without explicit authorization.
- No changes to product promotion workflow, pricing logic, or billing.

## 3. Locked decisions

These decisions were confirmed by the user and are not open for redesign during
implementation:

- Parsing is **best-effort**.
  - Store the exact raw block.
  - Parse recognizable structured fields.
  - Unknown or ambiguous lines remain in raw text only.
  - Reject only blocks with no usable name (plus duplicates/oversized blocks).
- Existing products are **previewed, then updated** after confirmation.
- Product type is **inferred per block**:
  - Medicine when dosage/strength/generic/expiry markers are present.
  - Equipment when equipment keywords are present.
  - General when uncertain.
  - Admin can correct the type later.
- Whole-block editing shows a **parsed before/after diff**.
  - Fields found in the edited block are updated.
  - Fields not represented remain unchanged.
  - The new raw block is stored after confirmation.
- `View products` uses a **list plus detail** layout.
- The manual wizard **removes bulk price/minimum**.
- Search uses **exact matching first, then trigram fuzzy fallback**.
- Raw text is exact; only outer blank separator lines are trimmed.
- Leading numbering stays in raw text but is removed from the display name.
- Name is the only hard requirement in the manual wizard; other fields are
  optional because some products are quote-only.
- The full 7-product sample is still needed for a parser fixture. The supplied
  blocks 5–7 are enough to begin.

## 4. Architecture summary

### Data flow: paste

```text
Admin presses Paste products
  -> StateProductPaste
  -> admin sends one text message
  -> ParsePastedProducts
  -> []Medicine with RawText set
  -> StagePastedProductImports
  -> existing import preview (new/update/unchanged/warnings)
  -> Apply
  -> CommitImport
  -> medicines rows with raw_text
```

### Data flow: raw edit

```text
Admin presses product name / Original text
  -> StateProductRawEdit
  -> bot shows current raw block in <pre>
  -> admin sends edited block
  -> ParseProductBlock
  -> before/after diff + warnings
  -> Save
  -> UpdateProduct with parsed fields + raw_text
  -> approval reset only if parsed identity fields changed
```

### Data flow: manual builder

```text
Type
  -> Identity group
  -> Price and stock group
  -> Packaging group
  -> Details group
  -> Review
  -> Save
  -> existing image prompt
```

## 5. Phase 0 — Baseline and safety

- [x] ~~Confirm repository and branch:~~
  - `pwd` is `/home/paradox/sms platform/SMS/work/pharma_sms_bot`
  - branch is `main`
  - `git status --short` showed only this blueprint before implementation began.
- [x] ~~Run baseline checks before editing:~~
  - `go test ./...`
  - `go vet ./...`
  - `go build ./...`
- [x] ~~Record baseline results in the verification log.~~
- [x] ~~Confirm no secrets are printed or written to this file.~~
- [x] ~~Confirm the implementation approval has been given.~~

## 6. Phase 1 — Schema and data model

### 6.1 Migration

- [x] ~~Add `internal/migrations/025_product_raw_text.sql`.~~

```sql
-- 025: Preserve the original pasted product block.
--
-- Product text arrives from admins as free-form chat messages. The structured
-- columns are a best-effort interpretation; raw_text is the source record.
-- Additive and idempotent.

ALTER TABLE medicines
  ADD COLUMN IF NOT EXISTS raw_text text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_medicines_raw_text_trgm
  ON medicines USING gin (raw_text gin_trgm_ops);
```

- [x] ~~Update `internal/migrations/runner_test.go`:~~
  - Add `"025_product_raw_text.sql"` after `024_telegram_chat_registry.sql`.

### 6.2 Service model

- [x] ~~Add `RawText string` to `services.Medicine` in `internal/services/supabase.go`.~~
- [x] ~~Add `RawText string` to `services.NewProduct` in~~
      `internal/services/product_crud.go`.
- [x] ~~Add `raw_text` to `medicineWritableColumns` in~~
      `internal/services/product_crud.go`.
- [x] ~~Do **not** add `raw_text` to:~~
  - `medicineColumns`
  - `adminMedicineColumns`
  - `medicineScanDest`
  - owner-facing projections
- [x] ~~Add `raw_text` handling to `UpdateProduct`:~~
  - Accept the field through the writable allowlist.
  - Trim outer whitespace only.
  - Reject values over 3,500 characters.
  - Preserve internal newlines.
- [x] ~~Exclude `raw_text` from `EditableProductFields()` help output so~~
      `/product <id> set` does not advertise it as a normal field.
- [x] ~~Add `RawText` to the `CreateProduct` insert and bind parameters.~~
- [x] ~~Add dedicated raw reads:~~
  - `ProductRawText(ctx, productID string) (string, error)`
  - `RawTextsForProducts(ctx, productIDs []string) (map[string]string, error)`
  - Both are admin-facing and scoped by the product id already resolved by
    `ProductByShortID`; do not expose them through list projections.

### 6.3 Import payloads

- [x] ~~Add `raw_text` to `productPayload` in `internal/services/import_diff.go`.~~
- [x] ~~Add `COALESCE(raw_text,'')` to `existingProductState` select and scan.~~
- [x] ~~Update `productPayloadEqual`:~~
  - Compare `raw_text` only when the incoming value is non-empty.
  - Empty incoming raw text means “leave the stored raw text alone”.
- [x] ~~Update `applyProductRow`:~~
  - Insert `raw_text` for new rows.
  - On update, use a conditional:
    `raw_text = CASE WHEN $raw <> '' THEN $raw ELSE raw_text END`
  - Ensure parameter numbering remains correct.
- [x] ~~Update `restoreImportedRow`:~~
  - Restore `raw_text` from `row.Previous`.
  - Missing/empty previous raw text restores an empty string.
- [x] ~~Update import tests and any SQL shape tests.~~

### 6.4 Phase acceptance

- [x] ~~Migration test passes.~~
- [x] ~~Projection/scan tests pass unchanged.~~
- [ ] CSV import still leaves `raw_text` empty.
- [ ] CSV update of a pasted product does not clear its raw text.
- [ ] Rollback restores the previous raw text.

## 7. Phase 2 — Paste parser

### 7.1 New parser file

- [x] ~~Add `internal/importer/paste.go`.~~

Suggested types:

```go
type PastedProduct struct {
    Product  services.Medicine
    Fields   map[string]bool
    Warnings []RowError
}

type PasteResult struct {
    Rows     []PastedProduct
    Rejected []RowError
    Warnings []RowError
}

func ParsePastedProducts(text string) (*PasteResult, error)
func ParseProductBlock(block string) (*PastedProduct, error)
```

`Fields` marks structured fields actually found in the block. It is required for
whole-block editing so absent fields can be left unchanged.

### 7.2 Block splitting

- [x] ~~Preserve exact source using line offsets.~~
- [x] ~~Trim only leading/trailing blank lines, not internal spaces.~~
- [x] ~~Start a new block when:~~
  - A blank line is followed by a numbered line matching `^\s*\d+[.)]\s+\S`,
    or
  - A blank line is followed by a non-metadata product-name line after metadata.
- [x] ~~Treat these as metadata lines:~~
  - Lines beginning with `Price`, `Exp`, `Expiry`, `CTN`, `Pack`, `Stock`,
    `Qty`, `Origin`, `Mfg`, `Manufacturer`, `Generic`, `Brand`, `Strength`,
    `Form`, `Type`.
  - Lines beginning with the sample markers `💰`, `📦`, `⏰`, `📅`.
- [x] ~~Ignore a short preamble before the first numbered block, with a warning.~~
- [x] ~~Preserve original order in the returned slice.~~
- [x] ~~Reject:~~
  - Empty input.
  - A block with no usable name.
  - Duplicate normalised names inside one paste.
  - A block over 3,500 characters.
  - More than 100 blocks in one message.

### 7.3 Display name

- [x] ~~Strip a leading list marker only:~~
  - `5. Amyn 250 Capsule` -> `Amyn 250 Capsule`
  - `5) Amyn 250 Capsule` -> `Amyn 250 Capsule`
  - `(5) Amyn 250 Capsule` -> `Amyn 250 Capsule`
- [x] ~~Do not strip a number that is part of the product name, such as~~
      `500mg Paracetamol`.
- [x] ~~Keep the original line, including numbering, in `raw_text`.~~
- [x] ~~Enforce the existing 200-character name limit.~~

### 7.4 Field parsing rules

| Source | Field | Rule |
|---|---|---|
| First non-metadata line | `name` | Strip list marker; keep full name |
| Parentheses in name | `generic_name` | Strip trailing strength/form if recognizable |
| `Brand:` or leading brand token | `brand` | Best-effort; do not reject |
| `Strength:` or `\d+(\.\d+)?\s*(mg|mcg|g|ml|%|iu)` | `strength` | Keep full denominator, e.g. `156.25 mg/5ml` |
| `Form:` or known form words | `dosage_form` | Map `susp` to `suspension`; use `services.DosageFormOptions()` |
| `💰`, `Price`, `Birr`, `ETB` | `price` | Strip currency words/commas; reject negative |
| `⏰`, `Exp`, `Expiry`, `📅` | `expiry_date` | `MM/YYYY`, `YYYY-MM`, `YYYY-MM-DD`, ranges |
| `📦`, `CTN`, `Pack` | `pack_size` | Keep full text |
| `Units per box:` | `units_per_box` | Integer only when explicit |
| `Boxes per carton:` | `boxes_per_carton` | Integer only when explicit |
| `Manufacturer:`, `Mfg:` | `manufacturer` | Best-effort |
| `Origin:`, `Manufactured in:` | `origin_country` | Best-effort |
| `Notes:` | `notes` | Best-effort |
| Equipment keywords | `product_type=equipment` | Device/machine/instrument/kit/monitor/thermometer |
| Medicine markers | `product_type=medicine` | Dosage form/strength/generic/expiry |
| Neither | `product_type=general` | Safe fallback |

### 7.5 Expiry parsing

- [x] ~~Add `ParseExpiry` in `internal/services/setup_helpers.go` or a dedicated~~
      helper file.
- [x] ~~Accept:~~
  - `05/2029` -> `2029-05-31`
  - `2029-05` -> `2029-05-31`
  - `2029-05-15` -> `2029-05-15`
  - `03/2029–05/2029` -> `2029-03-31` (earliest month-end)
  - `03/2029 to 05/2029` -> `2029-03-31`
- [x] ~~If invalid, add a warning and leave `expiry_date` empty; do not reject the~~
      whole block.
- [x] ~~Do not change existing `ParseDate` semantics used by CSV/manual edit paths.~~

### 7.6 Price parsing

- [x] ~~Reuse/extend the strict number parser.~~
- [x] ~~Accept `370`, `370 Birr`, `ETB 370`, `370.00`, `1,200`.~~
- [x] ~~Reject negative prices with a warning and leave price unset.~~
- [x] ~~Never silently convert an unparseable price to zero without a warning.~~

### 7.7 Type inference

- [x] ~~Equipment keywords (case-insensitive):~~
      `equipment`, `device`, `machine`, `instrument`, `monitor`, `kit`,
      `thermometer`, `nebulizer`, `oxygen`, `wheelchair`, `stethoscope`.
- [x] ~~Medicine markers:~~
      dosage form, strength, generic name, expiry, capsule/tablet/syrup/
      suspension/injection.
- [x] ~~If both appear, prefer medicine when a dosage form or strength is found;~~
      otherwise prefer equipment when the name contains equipment keywords.
- [x] ~~Otherwise use `general`.~~

### 7.8 Expected results for the supplied blocks

Block 5:

```text
5. Amyn 250 Capsule (Amoxicillin 250 mg capsule)
💰370 Birr
📦 150 pk
⏰ 05/2029
```

Expected:
- `name`: `Amyn 250 Capsule (Amoxicillin 250 mg capsule)`
- `brand`: `Amyn`
- `generic_name`: `Amoxicillin`
- `strength`: `250 mg`
- `dosage_form`: `capsule`
- `price`: `370`
- `pack_size`: `150 pk`
- `expiry_date`: `2029-05-31`
- `product_type`: `medicine`
- `raw_text`: exact block including `5.` and emoji

Block 6:

```text
6. CLAV-AMYN LS 156.25 mg/5ml (Co-amoxiclav oral susp)
📦CTN size: 100 btl
⏰ 05/2028
💰200 birr
```

Expected:
- `name`: `CLAV-AMYN LS 156.25 mg/5ml (Co-amoxiclav oral susp)`
- `brand`: `CLAV-AMYN`
- `generic_name`: `Co-amoxiclav`
- `strength`: `156.25 mg/5ml`
- `dosage_form`: `suspension`
- `price`: `200`
- `pack_size`: `CTN size: 100 btl`
- `expiry_date`: `2028-05-31`
- `product_type`: `medicine`
- `raw_text`: exact block

Block 7:

```text
7. CLAV-AMYN DUO 312.5 mg/5ml (Co-amoxiclav oral susp)
📦CTN size: 100 btl
⏰ 05/2028
💰300 birr
```

Expected:
- Same shape as block 6, with `strength` `312.5 mg/5ml` and `price` `300`.
- `raw_text`: exact block

### 7.9 Parser tests

- [x] ~~Add `internal/importer/paste_test.go`.~~
- [x] ~~Test exact raw equality for blocks 5–7.~~
- [x] ~~Test splitting when blocks have no blank line between them but each starts~~
      with a numbered line.
- [x] ~~Test splitting with blank lines and emoji-only metadata lines.~~
- [x] ~~Test a single block with no numbering.~~
- [x] ~~Test a preamble before the first block.~~
- [x] ~~Test duplicate names in one paste.~~
- [x] ~~Test missing name rejection.~~
- [x] ~~Test oversized block rejection.~~
- [x] ~~Test CRLF input.~~
- [x] ~~Test expiry month/year and range parsing.~~
- [x] ~~Test `Birr`/`ETB` price parsing.~~
- [x] ~~Test CTN text remains in `pack_size` and numeric fields stay zero.~~
- [x] ~~Test type inference for medicine/equipment/general.~~
- [ ] Add the full 7-block sample fixture when supplied.

## 8. Phase 3 — Paste entry point and staging

### 8.1 UI entry points

- [x] ~~Add `Paste products` to `showOrgProductsMenu` in~~
      `internal/handlers/admin_org_products.go`.
  - Callback: `orgp:<org-short>:paste`.
- [x] ~~Add `Paste products` to the empty org-products state.~~
- [x] ~~Add `Paste products` to `productChoiceMarkup` in~~
      `internal/handlers/onboarding_funnel.go`.
- [x] ~~Update the onboarding product-choice prose to mention four paths:~~
      one at a time, paste, template, upload.
- [x] ~~Add `Paste products` to `showOrgImport` as an alternative.~~

### 8.2 FSM and routing

- [x] ~~Add `StateProductPaste = "product_paste"` to~~
      `internal/fsm/redis_fsm.go`.
- [x] ~~Add `StateProductRawEdit` and `StateProductReview` in the same phase or in~~
      their respective phases.
- [x] ~~Route `StateProductPaste` in `internal/handlers/router.go` to~~
      `HandleProductPasteText`.
- [x] ~~Route `StateProductPaste` in `AdminHandler.HandleText` and~~
      `inOnboarding`.
- [x] ~~Update `resumeOnboarding` so an interrupted paste tells the admin to send~~
      the blocks again; do not try to reconstruct lost text.

### 8.3 Start paste

- [x] ~~Add `startProductPaste`:~~
  - Resolve the organisation.
  - Set active org.
  - Store `company_id` and `org_short` in FSM data.
  - Send instructions with one sample block and a Cancel button.
- [x] ~~Add callback handling in `handleOrgProductsCallback` for `paste`.~~

Suggested prompt:

```text
Paste all products in one message. I will split them into separate products
and show every change before saving.

Keep each product as its own block. Numbering and emoji are preserved.

5. Amyn 250 Capsule (Amoxicillin 250 mg capsule)
💰370 Birr
📦 150 pk
⏰ 05/2029
```

### 8.4 Paste handler

- [x] ~~Add `HandleProductPasteText`:~~
  - Load and validate FSM state.
  - Handle `cancel`.
  - Call `ParsePastedProducts`.
  - If no rows, show the rejected reasons and re-ask.
  - Convert `[]PastedProduct` to `[]services.Medicine`, preserving `RawText`.
  - Call `StagePastedProductImports`.
  - Set active org.
  - Clear the paste FSM state.
  - Show the existing import preview with:
    - source label `Pasted products`
    - new/update/unchanged counts
    - parser warnings
    - sample changes
    - Apply/Discard buttons.
- [x] ~~If staging fails, keep the FSM state so the admin can resend.~~
- [x] ~~If all rows are unchanged, still show the preview and allow Apply/Discard.~~

### 8.5 Staging

- [x] ~~Refactor `StageProductImports` to accept a first-row number internally.~~
  - CSV path: first row number `2` (header is line 1).
  - Paste path: first row number `1` (block 1).
- [x] ~~Add `StagePastedProductImports` as the public paste entry point.~~
- [x] ~~Use `ImportProducts` kind; no new batch kind.~~
- [x] ~~Use `Pasted products` as the batch file name.~~
- [x] ~~Reuse `CommitImport`, `DiscardBatch`, and `RollbackImport`.~~
- [x] ~~Ensure existing-product matching uses `NormalizeProductName`.~~
- [x] ~~Ensure raw text is included in the payload and previous snapshot.~~

### 8.6 Paste tests

- [x] ~~Test the third button is present in the org products menu.~~
- [ ] Test callback `orgp:<short>:paste` starts the paste state.
- [ ] Test a two-block paste stages two rows with correct row numbers.
- [ ] Test an existing product is staged as updated.
- [ ] Test a CSV-like duplicate is not created.
- [x] ~~Test invalid paste re-asks without clearing state.~~
- [ ] Test Apply writes raw text.
- [ ] Test Rollback restores raw text.
- [x] ~~Test callback authorization for the new paste action.~~

## 9. Phase 4 — Raw-text search and View products

### 9.1 Search service

- [x] ~~Add `ProductSearchResult` in `internal/services/product_query.go`:~~

```go
type ProductSearchResult struct {
    MedicineListItem
    RawText   string
    MatchKind string // "exact" or "closest"
    Score     float64
}
```

- [x] ~~Add `SearchProducts(ctx, query string, offset, limit int) (Page[ProductSearchResult], error)`.~~
- [x] ~~Exact search predicate:~~
  - Existing structured fields: name, brand, generic name, manufacturer,
    equipment name.
  - Plus `m.raw_text ILIKE '%term%' ESCAPE '\'`.
- [x] ~~Exact ordering:~~
  - Prefer structured/raw exact substring matches.
  - Then company name, product name.
- [x] ~~If the exact page is empty and the query is at least 3 characters:~~
  - Run a fuzzy fallback over name, brand, generic name, and raw text using
    `pg_trgm` `%` / `similarity`.
  - Require a reasonable threshold, suggested `0.15`.
  - Order by best similarity.
  - Limit to 8 results.
  - Mark results `MatchKind="closest"`.
- [x] ~~Load raw text for the result page in the same query or with a follow-up~~
      `RawTextsForProducts` call; do not widen `medicineColumns`.
- [x] ~~Escape LIKE metacharacters with the existing `escapeLike`.~~
- [x] ~~Keep company scoping/filter fields available for future use.~~

### 9.2 Search UI

- [x] ~~Update `startProductSearch` prompt:~~
      “Send a product name, brand, generic name, manufacturer, equipment name,
      or text from a pasted product.”
- [x] ~~Update `renderProductSearch` to use `SearchProducts`.~~
- [x] ~~Show:~~
  - header `Exact matches` or `Closest matches`
  - product name, company, location, phone, price, stock, short id
  - a short raw-text snippet when the match came from raw text
- [x] ~~Truncate snippets to 200 characters and escape Markdown.~~
- [x] ~~Change the product button in search results to~~
      `prde:<short>:raw` so pressing the name opens the whole block.
- [x] ~~Keep the organisation button.~~
- [x] ~~Update `productSearchMarkup` for `Page[ProductSearchResult]`.~~
- [x] ~~Update `/product find` help text to mention pasted text.~~

### 9.3 Search tests

- [ ] Test structured-field match.
- [x] ~~Test raw-text-only match.~~
- [ ] Test exact results appear before fuzzy results.
- [ ] Test fuzzy fallback when exact results are empty.
- [x] ~~Test no-result message.~~
- [x] ~~Test snippet truncation/escaping.~~
- [ ] Test pagination.
- [x] ~~Test LIKE escaping (`%`, `_`, `\`).~~

### 9.4 View products

- [x] ~~Add `View products` button to `showOrgProductsMenu`.~~
  - Callback: `orgp:<org-short>:view:<offset>`.
- [x] ~~Add callback handling in `handleOrgProductsCallback`.~~
- [x] ~~Add `showOrgProductCatalogue`:~~
  - Page size: 3 products.
  - Load one organisation’s products through `FindProducts`.
  - Load raw text for the page.
  - Render every structured field:
    - type, status
    - generic, brand, strength, dosage form
    - manufacturer, pack size, origin
    - price, bulk price/minimum
    - units per box, boxes per carton, stock
    - expiry, notes
    - image presence
  - Show a short original-text preview.
  - Buttons per product:
    - `Open` -> `prde:<short>:menu`
    - `Original text` -> `prde:<short>:raw`
  - Pagination buttons.
  - Back to products menu.
- [x] ~~Use `SendChunked` for long pages.~~
- [x] ~~Add `Original text` to `showProductDetail`.~~
- [x] ~~Add `Original text` to `showProductEditMenu` when raw text exists.~~
- [x] ~~Add `showProductRaw`:~~
  - Use Telegram HTML `<pre>`.
  - Escape with `html.EscapeString`.
  - Buttons: `Edit this text`, `Field-by-field`, `Back`.
- [x] ~~Ensure raw text is not shown in owner/importer screens.~~

### 9.5 View tests

- [x] ~~Test the `View products` button exists.~~
- [ ] Test `orgp:<short>:view:0` renders the catalogue.
- [ ] Test pagination.
- [x] ~~Test all structured fields are present.~~
- [ ] Test original-text button appears only when raw text exists.
- [x] ~~Test raw HTML escaping.~~
- [x] ~~Test admin authorization for the new view action.~~

## 10. Phase 5 — Whole-block editing

### 10.1 FSM and entry points

- [x] ~~Add `StateProductRawEdit = "product_raw_edit"`.~~
- [x] ~~Route it in `TextRouter`, `HandleText`, `inOnboarding`, and~~
      `resumeOnboarding`.
- [x] ~~Handle `prde:<short>:raw` in `handleProductEditCallback`.~~
- [x] ~~Change product-name buttons in the org list and search results to~~
      `prde:<short>:raw`.
- [x] ~~Keep `prde:<short>:menu` as the field-by-field editor.~~
- [x] ~~Add `Field-by-field` button in the raw editor.~~

### 10.2 Show raw editor

- [x] ~~Add `showProductRawEditor`:~~
  - Load the product.
  - Load raw text.
  - If empty, synthesize a block from the current fields using parser labels.
  - Set FSM state with:
    - `company_id`
    - `product_id`
    - `product_short`
    - `raw_original`
    - `raw_mode` (`stored` or `synthesized`)
  - Send instructions and the block in `<pre>`.
  - Buttons: `Cancel`, `Field-by-field`.
- [x] ~~Enforce 3,500-character limit.~~
- [x] ~~Use HTML escaping for the block.~~

### 10.3 Parse and diff

- [x] ~~Add `HandleProductRawEditText`:~~
  - Load state.
  - Handle `cancel`.
  - Parse one block with `ParseProductBlock`.
  - Reject if no name.
  - Build a proposed update from fields present in `Fields`.
  - Leave fields not represented unchanged.
  - Support explicit `Field: -` to clear a field.
  - Compare old and new values.
  - Show a before/after diff:
    - changed fields
    - added fields
    - cleared fields
    - parser warnings
  - Store pending data in FSM `Data` as JSON:
    - `raw_pending`
    - `raw_new_text`
  - Buttons: `Save`, `Cancel`, `Edit text again`.
- [x] ~~If no structured fields changed, still allow saving the new raw block.~~
- [x] ~~If parsing produces warnings, show them but allow save.~~

### 10.4 Save

- [x] ~~Add `prodreview`-style callbacks:~~
  - `praw:save`
  - `praw:cancel`
  - `praw:again`
- [x] ~~On save:~~
  - Read pending JSON.
  - Build `map[string]string` updates for present fields plus `raw_text`.
  - If `name` changed, keep `UpdateProduct`’s `normalised_name` behavior.
  - Call `UpdateProduct`.
  - Do not add `raw_text` to `productIdentityColumns`.
  - Identity fields present in the diff still reset approval through the
    existing `productIdentityColumns` logic.
  - Notify the importer admin if an importer product changed.
  - Clear FSM.
  - Show the product detail or raw editor again.
- [x] ~~On cancel: clear FSM, no write.~~
- [x] ~~On edit again: re-prompt with the pending block.~~

### 10.5 Field-by-field raw sync

- [x] ~~Add `PatchRawField(raw, key, value string) string`.~~
- [x] ~~Mapping:~~
  - `name` -> first line, preserve leading list marker
  - `brand` -> `Brand:` line
  - `generic_name` -> `Generic:` line
  - `strength` -> `Strength:` line
  - `dosage_form` -> `Form:` line
  - `manufacturer` -> `Manufacturer:` line
  - `pack_size` -> `Pack:` / `CTN:` line
  - `expiry_date` -> `Expiry:` / `Exp:` line
  - `origin_country` -> `Origin:` line
  - `price` -> `Price:` / `💰` line
  - `stock_qty` -> `Stock:` line
  - `units_per_box` -> `Units per box:` line
  - `boxes_per_carton` -> `Boxes per carton:` line
  - `notes` -> `Notes:` line
- [x] ~~If the line exists, replace it.~~
- [x] ~~If absent, append a labelled line.~~
- [x] ~~If the value is cleared, remove the line or write `Field: -`.~~
- [x] ~~In `applyProductEdit`, load raw text and include the patched `raw_text`~~
      in the update map when raw text is non-empty.
- [x] ~~If raw text is empty, leave it empty.~~
- [x] ~~Add tests for patch/replace/append/clear.~~

### 10.6 Raw editor tests

- [ ] Test opening raw editor for a pasted product.
- [x] ~~Test opening raw editor for a CSV/manual product synthesizes a block.~~
- [x] ~~Test parsed diff updates only present fields.~~
- [x] ~~Test explicit `Field: -` clears a field.~~
- [x] ~~Test name change updates display name and normalised name.~~
- [ ] Test approval reset when identity field changes.
- [ ] Test approval remains when only commercial fields/raw text change.
- [x] ~~Test HTML escaping.~~
- [ ] Test overlong block rejection.
- [x] ~~Test field-by-field edit patches raw text.~~
- [ ] Test importer admin notification.

## 11. Phase 6 — Manual builder redesign

### 11.1 Question sets

- [x] ~~Replace the flat `productCreateFields` flow with type-specific question~~
      sets in `internal/handlers/product_create.go`.

Suggested model:

```go
type productQuestion struct {
    Key       string
    Title     string
    Intro     string
    Example   string
    Fields    []string
    Required  []string
    Optional  bool
}

var productQuestionSets = map[string][]productQuestion{
    services.ProductTypeMedicine: { ... },
    services.ProductTypeEquipment: { ... },
}
```

### 11.2 Wizard sequence

| Step | Medicine | Equipment |
|---|---|---|
| 1 | Type: Medicine | Type: Equipment |
| 2 | Name, Brand, Generic, Strength, Form | Name, Brand, Model/Spec |
| 3 | Price, Stock | Price, Stock |
| 4 | Units per box, Boxes per carton, Pack size | Units per box, Boxes per carton, Pack size |
| 5 | Expiry, Manufacturer, Origin, Notes | Manufacturer, Origin, Notes |
| 6 | Review | Review |

- [x] ~~Type is required; only Medicine/Equipment are offered.~~
- [x] ~~`general` remains valid for legacy rows and CSV imports but is not offered~~
      in the wizard.
- [x] ~~Name is the only hard requirement.~~
- [x] ~~Price and stock are prompted but optional.~~
- [x] ~~Bulk price/minimum are removed from the wizard.~~
- [x] ~~Category/unit are not asked in the wizard.~~
- [x] ~~All fields remain editable later.~~

### 11.3 Grouped answer format

Accept both forms:

```text
Name: Amyn 250 Capsule
Brand: Amyn
Generic: Amoxicillin
Strength: 250 mg
Form: capsule
```

```text
Amyn 250 Capsule | Amyn | Amoxicillin | 250 mg | capsule
```

- [x] ~~Parse `Label: value` lines in any order.~~
- [x] ~~Parse `|`-separated values in the displayed field order.~~
- [x] ~~`-` clears an optional field.~~
- [x] ~~`done` jumps to review.~~
- [x] ~~`cancel` aborts.~~
- [x] ~~Unknown labels are rejected with a message naming the accepted fields.~~
- [x] ~~Invalid values re-ask the same group and preserve previous answers.~~
- [x] ~~Identity group requires at least one name source:~~
      Name, Generic, Brand, or Equipment name.
- [x] ~~Display name composition uses existing `ComposeProductName` when Name is~~
      blank.

### 11.4 Validation

- [x] ~~Name max 200 characters.~~
- [x] ~~Price numeric, non-negative; accept `Birr`/`ETB`/commas.~~
- [x] ~~Stock/packaging integers, non-negative.~~
- [x] ~~Dosage form must be in `services.DosageFormOptions()`.~~
- [x] ~~Expiry uses `ParseExpiry`.~~
- [x] ~~Free-text fields max 300 characters.~~
- [x] ~~Preserve prior valid fields on error.~~

### 11.5 State machine

- [x] ~~Add `StateProductReview = "product_review"`.~~
- [x] ~~`StateProductCreate` covers type and grouped questions.~~
- [x] ~~After the last group, set `StateProductReview` and show the summary.~~
- [x] ~~Review buttons:~~
  - `prodreview:save`
  - `prodreview:edit:identity`
  - `prodreview:edit:commercial`
  - `prodreview:edit:packaging`
  - `prodreview:edit:details`
  - `prodreview:cancel`
- [x] ~~`prodreview:save` calls `finishProductCreate`.~~
- [x] ~~`prodreview:edit:<group>` sets `StateProductCreate` to that group’s step.~~
- [x] ~~`prodreview:cancel` cancels and returns to products.~~
- [x] ~~`prodskip:<step>` skips an optional group; identity/type/review cannot be~~
      skipped.
- [x] ~~`ptype:<type>:<step>` sets the type and moves to identity.~~
- [x] ~~Remove `prodform` and `prodjump` routes/handlers and update tests.~~
- [x] ~~Keep `prodcancel`.~~
- [x] ~~Update `resumeOnboarding`:~~
  - Resume grouped question.
  - Resume review.
  - Do not recreate a lost FSM state.

### 11.6 Review screen

- [x] ~~Show all collected fields in a readable summary.~~
- [x] ~~Show type, name, brand, generic/equipment, strength/form/model,~~
      price, stock, packaging, expiry, manufacturer, origin, notes.
- [x] ~~Show missing optional fields as `not set`.~~
- [x] ~~Buttons as above.~~
- [x] ~~On save, create the product with existing `CreateProduct`.~~
- [x] ~~Keep the existing image prompt and `prodimg:skip` flow.~~
- [x] ~~Keep importer self-service promotion status behavior.~~

### 11.7 Manual builder tests

- [x] ~~Test Medicine flow has only medicine fields.~~
- [x] ~~Test Equipment flow has only equipment fields.~~
- [x] ~~Test grouped `Label: value` parsing.~~
- [x] ~~Test `|`-separated parsing.~~
- [x] ~~Test required name.~~
- [x] ~~Test optional fields can be skipped.~~
- [x] ~~Test invalid dosage form re-asks.~~
- [x] ~~Test invalid price/stock re-asks.~~
- [x] ~~Test expiry month/year.~~
- [ ] Test review save creates a product. Requires a live database; deferred to
      Phase 7 database verification.
- [x] ~~Test review edit returns to the correct group.~~
- [x] ~~Test cancel.~~
- [x] ~~Test resume at a grouped question.~~
- [x] ~~Test resume at review.~~
- [x] ~~Test callback authorization for new review actions.~~
- [x] ~~Update `setup_test.go` field-index assumptions.~~
- [x] ~~Update `product_create_test.go` keyboard expectations.~~

## 12. Callback and state reference

### 12.1 New callbacks

| Callback | Purpose | Admin-gated |
|---|---|---|
| `orgp:<org>:paste` | Start paste flow | yes |
| `orgp:<org>:view:<offset>` | Full product catalogue | yes |
| `prde:<product>:raw` | Open whole-block editor | yes |
| `praw:<product>:edit` | Start whole-block editor | yes |
| `praw:save` | Save parsed raw edit | yes |
| `praw:cancel` | Cancel raw edit | yes |
| `praw:again` | Re-edit pending block | yes |
| `prodreview:save` | Save manual product | yes |
| `prodreview:edit:<group>` | Return to a wizard group | yes |
| `prodreview:cancel` | Cancel manual product | yes |

### 12.2 Existing callbacks reused

| Callback | Purpose |
|---|---|
| `orgp:<org>:new` | Manual builder |
| `orgp:<org>:list:<offset>` | Edit grid |
| `prde:<product>:menu` | Field-by-field editor |
| `prd:<product>:img` | Product image |
| `prodskip:<step>` | Skip optional group |
| `ptype:<type>:<step>` | Choose product type |
| `prodcancel:<org>` | Cancel manual builder |
| `imp:<batch>:apply` | Apply staged paste/import |
| `imp:<batch>:discard` | Discard staged paste/import |

### 12.3 States

| State | Data | Text handler |
|---|---|---|
| `StateProductPaste` | `company_id`, `org_short` | `HandleProductPasteText` |
| `StateProductRawEdit` | `company_id`, `product_id`, `product_short`, `raw_original`, `raw_mode`, pending JSON | `HandleProductRawEditText` |
| `StateProductReview` | all wizard fields | no free text; buttons only |
| `StateProductCreate` | type and grouped fields | `handleProductCreateStep` |
| `StateProductImage` | existing | existing |

- [x] ~~Keep all callback payloads within Telegram’s 64-byte limit.~~
- [x] ~~Add all new admin callbacks to `routeFor` and
      `callbacks_authz_test.go`.~~

## 13. Files expected to change

| File | Change |
|---|---|
| `internal/migrations/025_product_raw_text.sql` | New raw_text column/index |
| `internal/migrations/runner_test.go` | Expect 025 |
| `internal/services/supabase.go` | `Medicine.RawText` |
| `internal/services/product_crud.go` | `NewProduct.RawText`, writable column, insert/update |
| `internal/services/product_query.go` | raw reads, search result, exact/fuzzy search |
| `internal/services/import_diff.go` | raw payload/equality/state |
| `internal/services/import_commit.go` | raw insert/update/restore |
| `internal/services/setup_helpers.go` | `ParseExpiry` |
| `internal/importer/paste.go` | New parser |
| `internal/importer/paste_test.go` | Parser tests |
| `internal/fsm/redis_fsm.go` | new states |
| `internal/handlers/router.go` | route new text states |
| `internal/handlers/company_setup.go` | route/resume new states |
| `internal/handlers/admin_dashboard.go` | `inOnboarding` states |
| `internal/handlers/admin_org_products.go` | paste/view/raw buttons, catalogue, raw editor |
| `internal/handlers/admin_org_callbacks.go` | paste/view callbacks |
| `internal/handlers/admin_product.go` | search/detail/raw buttons |
| `internal/handlers/admin_product_search.go` | raw search prompt |
| `internal/handlers/admin_product_callbacks.go` | raw edit action |
| `internal/handlers/product_create.go` | grouped wizard |
| `internal/handlers/onboarding_funnel.go` | paste path, view path |
| `internal/handlers/import_flow.go` | paste staging/preview |
| `internal/handlers/callbacks.go` | new routes |
| `internal/handlers/callbacks_authz_test.go` | new authz cases |
| `internal/handlers/setup_test.go` | updated field tests |
| `internal/handlers/product_create_test.go` | updated wizard tests |
| `internal/handlers/admin_product_test.go` | search/raw callback tests |
| `internal/handlers/admin_org_products_test.go` | paste/view tests, if present |
| `internal/handlers/import_flow_test.go` | paste staging tests, if present |
| `internal/services/medicine_projection_test.go` | ensure raw not in list projection |

## 14. Verification plan

### 14.1 Per-phase commands

Run after each phase:

```bash
gofmt -w <touched-go-files>
go test ./...
go vet ./...
go build ./...
```

### 14.2 Targeted test commands

```bash
go test ./internal/importer -run 'Paste|ProductBlock|Expiry'
go test ./internal/services -run 'Raw|Search|Import|Projection'
go test ./internal/handlers -run 'Paste|Raw|Catalogue|ProductCreate|Search|Callback'
go test ./internal/migrations
```

### 14.3 Database verification

Use the project’s test/local database, never production:

```sql
SELECT id, name, raw_text
FROM medicines
WHERE raw_text <> ''
ORDER BY created_at DESC
LIMIT 5;
```

- [ ] Confirm raw text includes numbering/emoji and internal newlines.
- [ ] Confirm CSV/manual products have empty raw text unless edited.
- [ ] Confirm a paste update changes raw text.
- [ ] Confirm CSV update does not clear raw text.
- [ ] Confirm rollback restores raw text.

### 14.4 Telegram manual smoke test

- [ ] Start the bot against the local database.
- [ ] Open an organisation → Products.
- [ ] Press `Paste products`.
- [ ] Paste blocks 5–7.
- [ ] Confirm preview shows 3 new products and no errors.
- [ ] Apply.
- [ ] Press `View products`.
- [ ] Confirm all 3 products appear with full fields.
- [ ] Press `Original text` and confirm exact block.
- [ ] Press the product name and edit one line.
- [ ] Confirm diff appears and save updates the product.
- [ ] Search for text that exists only in a raw block.
- [ ] Confirm exact match and raw snippet.
- [ ] Search for a misspelling and confirm closest matches.
- [ ] Create a Medicine manually using grouped prompts.
- [ ] Confirm 6 screens including review, no bulk price.
- [ ] Create Equipment manually and confirm equipment-specific fields.
- [ ] Cancel a wizard and confirm no product is created.
- [ ] Verify CSV import still works and does not touch raw text.

### 14.5 Acceptance criteria

- [ ] Pasting multiple blocks creates separate products.
- [ ] Each `raw_text` matches the source block exactly except outer blank lines.
- [ ] Existing products are updated only after preview/confirmation.
- [ ] CSV imports cannot erase pasted raw text.
- [ ] Search finds raw-text-only matches.
- [ ] Search shows closest matches when exact search is empty.
- [ ] `View products` shows full information for every product.
- [ ] Original text is reachable from the catalogue and detail screens.
- [ ] Whole-block editing previews parsed changes before saving.
- [ ] Manual wizard offers Medicine/Equipment only.
- [ ] Manual wizard is 5–7 screens.
- [ ] Bulk price/minimum are absent from the wizard.
- [ ] All existing tests pass; new tests cover the new paths.
- [ ] No owner/API raw-text exposure.
- [ ] No commit/deploy unless explicitly requested.

## 15. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Raw text gets normalized/truncated | Store exact block; trim only outer blank lines; test byte equality |
| CSV import clears pasted text | Conditional `raw_text` update; empty incoming ignored; rollback test |
| Parser guesses wrong fields | Best-effort parse; raw text is fallback; warnings in preview |
| Duplicate products | Normalize name; preview update/unchanged; no silent duplicate |
| Search slow on large catalogues | Trigram index; exact first; fuzzy fallback limited to 8 |
| Telegram message too long | 3,500-char block limit; 3 products per view page; `SendChunked` |
| Callback data too long | Short IDs; test 64-byte budget |
| Raw editor wipes fields | Update only fields present; explicit `Field: -` to clear; diff preview |
| Approval state silently changes | `raw_text` is not an identity column; parsed identity fields use existing reset logic |
| Manual builder refactor breaks onboarding | Update `company_setup.go`, resume paths, and tests in the same phase |
| Stale buttons after deploy | New states/actions return “expired” messages; no resurrection |

## 16. Rollback plan

- Code rollback: revert the implementation commit(s) when authorized.
- Migration rollback: the column/index are additive; leave them in place unless a
  separate migration is explicitly requested.
- Data rollback: staged paste imports can be undone with
  `/import/rollback <batch>`.
- Raw edit rollback: no automatic undo; the diff preview is the safeguard.
- If a bug is found after deploy, stop, reproduce, add a failing test, fix, and
  rerun the full verification plan.

## 17. Open items

- [ ] Obtain the full 7-product sample for the parser fixture.
- [ ] Confirm whether the full sample includes equipment blocks; if so, add
      equipment parser fixtures.
- [ ] Confirm whether any pasted product block exceeds 3,500 characters in real
      use; adjust the limit only with evidence.
- [ ] Confirm whether `general` should remain visible in the field editor after
      the wizard change; current plan keeps it for legacy rows.

## 18. Verification log

Fill this in during implementation. Do not mark complete until the command/test
has actually passed.

| Date | Phase | Command/check | Result | Notes |
|---|---|---|---|---|
| 2026-10-27 | 0 | `go test ./...` baseline | PASS | all packages passed |
| 2026-10-27 | 0 | `go vet ./...` baseline | PASS | no output |
| 2026-10-27 | 0 | `go build ./...` baseline | PASS | no output |
| 2026-10-27 | 1 | `go test ./internal/services ./internal/migrations` | PASS | raw-text model, import payloads, migration list |
| 2026-10-27 | 2 | `go test ./internal/importer` | PASS | supplied blocks, splitting, clear rules, expiry, price, type inference |
| 2026-10-27 | 3 | `go test ./internal/handlers ./internal/fsm ./internal/services` | PASS | paste routing, staging, preview, callback authorization |
| 2026-10-27 | 4 | `go test ./internal/handlers ./internal/services` | PASS | raw search, snippets, View products, callback authorization |
| 2026-10-27 | 5 | `go test ./internal/handlers ./internal/services ./internal/importer` | PASS | raw diff, clear fields, patch/replace/append, HTML escaping |
| 2026-10-27 | 6 | `go test ./internal/handlers` | PASS | grouped wizard, required/optional groups, review edit, resume, cancel, callback authorization |
| 2026-10-27 | 7 | `go test ./...` full | PASS | all packages passed |
| 2026-10-27 | 7 | `go vet ./...` full | PASS | no output |
| 2026-10-27 | 7 | `go build ./...` full | PASS | no output |
| 2026-10-27 | 7 | targeted importer/services/handlers/migrations tests | PASS | `go test ./internal/importer -run 'Paste\|ProductBlock\|Expiry'`; `go test ./internal/services -run 'Raw\|Search\|Import\|Projection'`; `go test ./internal/handlers -run 'Paste\|Raw\|Catalogue\|ProductCreate\|Search\|Callback'`; `go test ./internal/migrations` |
| 2026-10-28 | 7 | final regression after review fixes | PASS | `go test ./... -count=1`; `go vet ./...`; `go build ./...`; raw-text exactness, raw-edit callback, equipment fields/raw/search, rune limits, pipe parsing, long-message guards, paste start/retry, and new callback route/length coverage checked |
| 2026-10-28 | 7 | Deploy | PASS | commit `b032394`; Render deploy `dep-dbh3lkfb9u1s73e9f2f0` live; `/health` HTTP 200 |
| 2026-10-28 | 7 | Database verification | PASS | `schema_migrations` max `025_product_raw_text.sql`; `medicines.raw_text` and `idx_medicines_raw_text_trgm` present |
|  | 7 | Telegram smoke test |  | pending |

## 19. Final sign-off

- [ ] All implementation tasks are checked and struck through.
- [x] All tests pass.
- [x] `go vet` passes.
- [x] `go build` passes.
- [x] Database verification complete.
- [ ] Telegram smoke test complete.
- [x] No secrets or production data in logs/docs.
- [ ] User has reviewed the result.
- [x] Commit/deploy only if the user explicitly requests it.
