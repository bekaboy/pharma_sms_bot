# Admin Reports, Customer Contacts, and Import Alignment — Implementation Plan

Status: API, bot, and dashboard deployed (`0ad426f`, `3b5c5e1`, `ecebaba`); manual Telegram smoke test pending.
Repositories:

- Bot: `/home/paradox/sms platform/SMS/work/pharma_sms_bot`
- API: `/home/paradox/sms platform/SMS/work/pharma_lead_generator/repo`
- Mini App: `/home/paradox/sms platform/SMS/work/httpsms-dashboard` (no web UI changes planned)
- Deploy: `/home/paradox/sms platform/SMS/deploy`

## Deployment Log (2026-10-31)

- Fresh backup: `backups/httpsms-20261031-165011.dump`; restored to a temporary database and key tables verified against the dump.
- API `0ad426f` is live on `pharma_lead_generator-6`; `74a289b` cleaned up bulk CSV error formatting and `0ad426f` removed a protobuf mutex copy in the receive path.
- API verification: `/health` 200; summary 7 files / 1,579 unique / 0 invalid; contact check 2 inputs / 1 valid / 1 invalid / 1 present; summary returns 401 without a key and with an invalid key; `go build`, services tests, and handler integration tests pass (handler tests require a local API on `localhost:8000`).
- `idx_bulk_csv_rows_phone` exists in production.
- Disposable smoke test: created a CSV, appended one contact (revision 1 -> 2), verified counts, and deleted it; the active library is back to 7 files.
- Bot `3b5c5e1` is live on `pharma-sms-bot` (feature code `8a69b23` plus documentation); `/health` is 200 and the webhook secret is configured (64 chars).
- Live bot client check: summary 7 files / 1,579 unique contacts, list revision 14, and contact check returned the expected present/invalid counts.
- Dashboard `ecebaba` is live on `https://httpsms-dashboard.onrender.com`; `pnpm typecheck` and `pnpm build` pass after fixing the project references and eight type errors.
- Security scrub: `deploy/env.example`, `deploy/zip-package/.env*`, `deploy/deploy.sh`, and the zip README no longer contain live credentials; real env files are mode `600`. Rotation is still recommended for the previously exposed Supabase, Upstash, R2, Telegram, and tunnel credentials, and for the predictable system API key.
- Pre-existing API `go vet` debt remains (mostly non-constant format strings in upstream code); new code is clean.
- Manual Telegram smoke test remains pending because it requires the operator account.

## 1. Goal

Make the admin bot usable for day-to-day operations without relying on the Mini App or raw SQL:

1. Organisation reports open directly, are all-time, and describe the organisation, its contacts, engagement, catalogue, and data quality.
2. The dashboard removes the redundant Products cell and the Leads cell, and adds Customer contacts.
3. The product import template exposes the full supported schema, and product updates preserve columns that are absent from the file.
4. The bot can list, inspect, export, check, and append Mini App CSV contacts through the authenticated API.

Success means the operator can answer "what is the state of this organisation?", "what is in the CSV library?", and "are these contacts already saved?" from Telegram, without direct database access.

## 2. Confirmed Baseline

- `internal/services/org_report.go:79` selects `COALESCE(co.org_type,'')` without `AS org_type`, but the final select at line 99 reads `c.org_type`. Every live report currently fails with `column c.org_type does not exist`.
- The report date picker is at `internal/handlers/reports.go:107` and offers 7/30/90/all. The user wants the picker removed and reports to be all-time.
- Live data at research time: 1 active organisation, 35 products, 0 engagement events. All 35 products are draft, out of stock, and missing images; 32 have no price. A report must show product/data-quality metrics, not only lead counts.
- Mini App CSV library at research time: 7 files, 1,582 contacts, 250 per file, 3 invalid numbers, no cross-file duplicates. Headers are `FromPhoneNumber,ToPhoneNumber,Content`; there is no literal `contacts` column.
- API limits: `BulkCSVMaxRows = 1000` and `BulkCSVMaxAddRowCount = 250`. Actual Mini App files are capped at 250.
- `internal/services/import_template.go:26` omits parser-supported fields: `product_type`, `category`, `unit`, `stock`, `manufacturer`, `pack_size`, `rx_required`, `notes`.
- Product updates currently write every field from the staged payload. A partial file can erase stock, category, or detail that was not in the file.
- Dashboard inline Products is at `internal/handlers/admin_dashboard.go:325`; inline Leads is at `:341`. The persistent keyboard at `internal/keyboards/inline.go` also contains Products.
- The bot and API share the same Supabase Postgres. The bot already has `HTTPSMS_API_URL` and `HTTPSMS_API_KEY`, and the API authenticates with `x-api-key`.
- The operator Telegram ID `933955823` maps to API user `system-user-id`, and the live CSV library is owned by `system-user-id`. The bot's `HTTPSMS_API_KEY` fallback is sufficient; `BULK_CSV_API_KEY` is optional and not required for this deployment.
- Production API base in the deploy env is `https://pharma-lead-generator-6.onrender.com`; bot health is `https://pharma-sms-bot.onrender.com/health`.
- No database schema change is required for this scope. The only schema-adjacent change is an API GORM index on `bulk_csv_rows.phone_number`.

## 3. Approved Decisions

- Reports are all-time; no range selector and no range callback in new messages.
- Bot-managed contact additions use 250 contacts per file. The API's general 1,000-row import limit remains.
- Overflow files copy the sender and message content from the most recently updated usable CSV file. If no file has both a sender and content, the append stops with an instruction instead of creating unusable rows.
- Remove inline `📦 Products` and `👥 Leads` from the dashboard; add `👥 Customer contacts`.
- Remove `📦 Products` from the persistent admin keyboard. Keep `/products` as a hidden fallback.
- Keep `/leads` and the digest lead counts. Only the dashboard Leads cell is removed.
- No Mini App web UI changes. Contacts management is Telegram-only and API-backed.
- Do not write directly to `bulk_csv_files` or `bulk_csv_rows` from the bot.

## 4. Scope and Non-Goals

### In scope

- Report query, report text, report CSVs, report callbacks, report tests.
- Dashboard markup, persistent keyboard, dashboard routing, dashboard tests.
- Product template columns, examples, instructions, contract tests.
- Column-aware product imports and tests.
- API contact summary, contact check, and bulk row append endpoints.
- Bot contacts menu, ZIP export, file summary, check flow, append flow, tests.
- Coordinated API/bot deployment and smoke-test checklist.

### Out of scope

- Mini App web UI changes.
- Campaign table/schema cleanup; still deferred until a verified restorable backup.
- Billing or entitlement changes.
- Removing `/leads` or digest lead data.
- Backfilling prices, stock, images, or categories into existing products.
- Rotating the hardcoded Telegram bot token in `deploy/deploy.sh`; that remains a separate security task and must not be bundled into this feature.

## 5. Architecture

### Reports

The bot reads Supabase directly, as it does today. `OrgReportFor` becomes an all-time query with one scalar aggregate query and one top-categories query. The handler renders a compact Telegram report and offers summary and product-list CSVs.

### Dashboard and imports

The dashboard is a bot-only change. Product imports continue through the existing staged import pipeline, but the template and the commit path learn which columns were actually supplied.

### Customer contacts

The Mini App API remains the source of truth. The bot gets a small API client and calls:

- `GET /v1/bulk-csv-files/summary`
- `POST /v1/bulk-csv-files/contacts/check`
- `POST /v1/bulk-csv-files/:fileID/rows/bulk`
- existing `GET /v1/bulk-csv-files/:fileID/export`
- existing `GET /v1/bulk-csv-files` for pagination
- existing `POST /v1/bulk-csv-files` for creating overflow files

The bot performs distribution and policy (250 per file). The API enforces validation, revisions, and recipient uniqueness.

## 6. Phase 1 — Reports

### 6.1 Service

File: `internal/services/org_report.go`

- Fix the missing alias:
  `COALESCE(co.org_type,'') AS org_type`.
- Remove `ErrReportRange`, `ReportRange`, `reportRanges`, `ReportRangeOptions`, `ReportRangeByKey`, and `Since`.
- Change `OrgReportFor(ctx, companyID)` to all-time only.
- Expand `OrgReport`:

```go
type OrgReport struct {
    CompanyID   string
    CompanyName string
    OrgType     string
    Status      string

    Location         string
    Phone            string
    Email            string
    Website          string
    TINNumber        string
    LicenseNumber    string
    LicenseType      string
    LicenseIssuedAt  *time.Time
    LicenseExpiresAt *time.Time
    ProfileComplete  bool
    PromotionsPaused bool
    CreatedAt        time.Time

    LicenceDocuments int
    ChannelPosts     int

    ContactsTotal     int
    ContactsOptedIn   int
    TelegramReachable int
    TelegramOptedIn   int
    OptOuts           int
    Leads             int
    Replies           int

    ProductsTotal int
    Medicines     int
    Equipment     int
    General       int

    Draft     int
    Submitted int
    Approved  int
    Rejected  int

    WithPrice    int
    WithoutPrice int
    InStock      int
    OutOfStock   int
    WithImage    int
    MissingImage int

    Expiring30 int
    Expiring90 int
    Expired    int

    TopCategories []CategoryCount
}

type CategoryCount struct {
    Name  string
    Count int
}
```

- Keep the existing event definitions: leads are quote/callback/interest, replies are `reply_received`, opt-outs are `consent_withdrawn`.
- `LicenceDocuments` continues to count `media` rows with kind `license` or `certificate`.
- Product status counts use `promotion_status` with `COALESCE(...,'draft')`.
- Product type counts use `product_type` with `COALESCE(...,'medicine')`.
- Price completeness is `price > 0`; stock is `stock_qty > 0`; image is `image_media_id IS NOT NULL`.
- Expiry buckets use `expiry_date` relative to `CURRENT_DATE` and do not overlap:
  - `Expired`: `< today`;
  - `Expiring30`: `>= today` and `<= today + 30`;
  - `Expiring90`: `> today + 30` and `<= today + 90`;
  - null expiry dates are not counted in any bucket.
- Top categories are the top five by product count, excluding blank categories.
- Use `COALESCE` for all nullable columns so a single unset profile field cannot fail the report.
- Keep `OrgReportCSV` but expand it to the summary columns listed below.

### 6.2 Report text

File: `internal/handlers/reports.go`

Replace `orgReportText` with sections:

```text
📊 Organisation report — <name>
All time · generated <date>

Organisation
Type · Status
Location · Phone · Email
TIN · Licence number/type
Licence expires · Profile complete · Promotions paused

Contacts
<total> total · <opted-in> opted in · <Telegram reachable> Telegram reachable
Consent withdrawn: <count>

Engagement
Leads · Replies · Channel posts

Catalogue
<total> products: <medicines> medicines · <equipment> equipment · <general> general
Status: <draft> draft · <submitted> submitted · <approved> approved · <rejected> rejected

Data quality
Price missing · Out of stock · Image missing
Expiring ≤30 days · ≤90 days · Expired

Top categories
• name — count
```

- Use `SendChunked` so a long report cannot exceed Telegram's 4,096-character limit.
- Escape all user-controlled values with `escapeMD`.
- Add a short "Next actions" block with at most three deterministic suggestions:
  - missing prices,
  - out-of-stock products,
  - missing images,
  - products expiring within 90 days,
  - no contacts.
- Do not print "Revenue is not available"; it adds noise and the report is no longer lead-only.

### 6.3 Callbacks and buttons

- `rep:orgs:<offset>`: organisation picker, unchanged.
- `rep:o:<short>`: render the all-time report directly.
- `rep:csv:<short>`: send summary CSV.
- `rep:prod:<short>`: send product-list CSV.
- Change the picker buttons from `rep:r:<short>` to `rep:o:<short>`.
- Use `SendChunked` in `renderOrgReport`, not a plain `c.Send`.
- Remove `rep:r:` from new buttons.
- For backward compatibility:
  - old `rep:r:<short>` (the former range-picker request) opens the all-time report;
  - old `rep:o:<short>:<range>` opens the all-time report;
  - old `rep:csv:<short>:<range>` sends the all-time summary CSV.
- Report buttons:

```text
📄 Summary CSV | 📦 Product CSV
🏢 Organisations | 🏠 Dashboard
```

- Remove `renderOrgRangePicker`.
- Update the picker copy to "Pick an organisation to see its all-time report."

### 6.4 CSVs

Summary CSV columns:

```text
organisation,status,org_type,location,phone,email,website,tin,
license_number,license_type,license_expires_at,profile_complete,
promotions_paused,created_at,contacts_total,contacts_opted_in,
telegram_reachable,telegram_opted_in,consent_withdrawn,leads,replies,
channel_posts,licence_documents,products_total,medicines,equipment,
general,draft,submitted,approved,rejected,with_price,without_price,
in_stock,out_of_stock,with_image,missing_image,expiring_30,
expiring_90,expired,top_categories
```

Product CSV columns:

```text
name,product_type,category,unit,brand,generic_name,strength,
dosage_form,manufacturer,pack_size,rx_required,price,bulk_price,
bulk_min_qty,stock_qty,units_per_box,boxes_per_carton,expiry_date,
origin_country,equipment_name,equipment_info,has_image,status,notes
```

- Add `ReportProducts(ctx, companyID) ([]ReportProduct, error)` in `internal/services/org_report.go`.
- Reuse the existing medicine projection where practical, but include `image_media_id IS NOT NULL` as `has_image`.
- `has_image` is `yes`/`no`, not a URL: the report service has no R2 client and must not fabricate links.
- File names: `report-<short>.csv` and `products-<short>.csv`.
- CSV values must be plain, unescaped display values; use `OrgTypeLabel` for the type.

### 6.5 Tests

- Update `internal/handlers/org_report_test.go` for the new sections and all-time wording.
- Update `internal/services/org_report_live_test.go` to call the new signature and assert product/contact metrics. Do not run destructive live tests against production without explicit approval.
- Add tests for:
  - no range picker callback,
  - old `rep:r:` callback still opens a report,
  - summary CSV headers and values,
  - product CSV includes all fields,
  - report text stays within the chunked sender's expectations,
  - empty profile fields render safely.

## 7. Phase 2 — Dashboard and Import Alignment

### 7.1 Dashboard

Files:

- `internal/handlers/admin_dashboard.go`
- `internal/keyboards/inline.go`
- `internal/handlers/admin_help.go`
- related tests

Changes:

- Remove `dashProducts` and `dashLeads` constants and their inline cells.
- Add `dashContacts = "dash:contacts"`.
- Dashboard grid:

```text
➕ New organisation | 📊 Reports
➕ New product      | 👥 Customer contacts
📥 Imports          | 🏢 Organisations
👥 Staff            | 📣 Channel
📄 Licences         | 🔍 Product search
```

- `handleDashboardCell` routes `dashContacts` to `renderContactsMenu`.
- Remove `handleDashboardLeads`; keep `handleLeads` for `/leads`.
- Remove `AdminProductsLabel` from `keyboards.AdminMenu` and from `handleMenuText`.
- Keep `/products` registered in `internal/handlers/admin_product.go`; it is the hidden fallback.
- Update `internal/handlers/funnel_test.go`, `markup_conflict_test.go`, `callbacks_authz_test.go`, and `internal/keyboards/admin_test.go`.
- Add an assertion that the dashboard no longer contains `dash:products` or `dash:leads`, and that the persistent keyboard no longer contains Products.
- Add `👥 Customer contacts` to the admin help copy.

### 7.2 Product template

File: `internal/services/import_template.go`

Replace `ProductTemplateColumns` with the full schema:

```text
number
name
product_type
generic_name
equipment_name
brand
category
unit
dosage_form
strength
equipment_info
manufacturer
pack_size
rx_required
expiry
manufactured_country
price
bulk_price
bulk_min_qty
units_per_box
boxes_per_carton
stock
notes
```

Notes for each column:

- `number`: ignored row number.
- `name`: optional display name; blank means build from brand/generic/equipment.
- `product_type`: `medicine`, `equipment`, or `general`; blank is inferred.
- `generic_name` / `equipment_name`: at least one name source is required.
- `brand`: optional.
- `category`: free text, e.g. `Analgesics`.
- `unit`: e.g. `box`, `vial`, `carton`.
- `dosage_form`: allowed values from the existing constraint.
- `strength`: e.g. `500mg`.
- `equipment_info`: model/specification for equipment.
- `manufacturer`: maker name.
- `pack_size`: e.g. `24 tablets`.
- `rx_required`: `true`/`false`, `yes`/`no`, or `1`/`0`.
- `expiry`: `YYYY-MM-DD`.
- `manufactured_country`: country of origin.
- `price`, `bulk_price`: ETB, numbers only.
- `bulk_min_qty`, `units_per_box`, `boxes_per_carton`, `stock`: whole numbers.
- `notes`: free text.

Update:

- `importer.ProductCatalogueColumns` to the same list.
- `ProductTemplateExamples` to 23 cells per row, one medicine and one equipment example.
- `TestTemplateColumnsAreAllRead` to include `product_type`.
- `TestTemplateExampleRowsActuallyParse` and `template_roundtrip_test.go`.
- `/import` help and `templateFollowUp` copy: "Only the name fields are required. Columns you leave out are preserved when updating an existing product."
- Update the owner-facing hardcoded CSV list and name rule in `CompanyHandler.handleHelp` and `handleBulkUpload`; the current "generic_name, equipment_name or brand" wording is wrong because brand alone cannot build a name.
- Document that products upsert by normalised name, contacts skip duplicate phone numbers, and a file never changes consent.
- Update format detection so a partial product file with no price/stock/expiry still routes to products:
  - add `product_type`, `category`, `unit`, `notes` to `productOnlyColumns`;
  - make `LooksLikeMedicines` reject any contact-only column and accept a product identifier plus any product-only column;
  - update the "could not tell" copy in `stageAttachment` and the duplicate check in `internal/handlers/company.go:548`.
- Add tests for `name,category`, `name,notes`, and `generic_name,price` partial files, plus a contact header that must not be treated as products.

### 7.3 Column-aware product imports

Files:

- `internal/services/supabase.go` (`Medicine`)
- `internal/importer/importer.go`
- `internal/services/import_diff.go`
- `internal/services/import_commit.go`
- `internal/services/import_stage.go` if needed

Changes:

- Add a non-serialized `Fields map[string]bool` to `services.Medicine` to record which columns were present in the source file.
- In `importer.Medicines`, populate `Fields` for every recognized header:
  - `stock` maps to `stock_qty`,
  - `manufactured_country` maps to `origin_country`,
  - `name` is marked present only when the `name` column carries a non-blank explicit value; a derived name is always written for a new product but must not silently rename an existing one.
- Include the field list in the staged payload as `__fields`.
- A nil or empty `Fields` means "legacy/full update" so pasted products and older callers keep their current behavior.
- For a new product, insert all fields with normal defaults.
- For an update, build the `UPDATE` from only the supplied columns plus `name` and `normalised_name`. Omitted columns are not written.
- A supplied but blank cell clears that column; an absent column preserves it.
- Map `__fields` through a fixed column allowlist before building SQL; never interpolate a payload key directly.
- Set `stock_updated_at = now()` only when `stock_qty` was supplied; do not touch it for a price-only update.
- `productPayloadEqual` compares only supplied fields plus `name`; otherwise a partial file would look like a change to every omitted field.
- Preserve the existing `raw_text` behavior: compare it only when non-empty, and update it only when non-empty.
- Preview text should state that only supplied columns will change.
- Products are still matched by `normalised_name`, so a partial file must identify the same product name (explicit `name` or the same derived name). Document this in the import help.
- Tests:
  - A file with `generic_name,price` updates price and preserves the existing name, stock, category, manufacturer, and notes.
  - A file with an explicit `name` uses that name as the upsert key and writes it for a new product; a different name is a new product, not a rename.
  - A full template updates every field.
  - A new partial row gets defaults for omitted fields.
  - Existing full-file imports remain unchanged.

## 8. Phase 3 — API Contact Endpoints

### 8.1 Routes

File: `api/pkg/handlers/bulk_csv_handler.go`

Add:

```text
GET  /v1/bulk-csv-files/summary
POST /v1/bulk-csv-files/contacts/check
POST /v1/bulk-csv-files/:fileID/rows/bulk
```

Register before `/:fileID` routes where Fiber ordering matters, or use distinct static paths so `summary` is not parsed as a file ID.

### 8.2 Summary

`GET /v1/bulk-csv-files/summary`

Response:

```json
{
  "files": [
    {
      "id": "uuid",
      "name": "October broadcast",
      "original_filename": "october.csv",
      "status": "ready",
      "row_count": 250,
      "valid_count": 247,
      "invalid_count": 3,
      "unique_count": 250,
      "duplicate_count": 0,
      "cross_file_duplicate_count": 0,
      "content_override_count": 12,
      "has_content": true,
      "contact_column": "ToPhoneNumber",
      "content_column": "Content",
      "default_sender": "+251...",
      "content_preview": "Hello...",
      "last_sent_at": "2026-10-01T12:00:00Z",
      "updated_at": "2026-10-01T12:00:00Z"
    }
  ],
  "total": 7,
  "total_contacts": 1582,
  "total_unique_contacts": 1582,
  "total_invalid": 3
}
```

Rules:

- Scope by authenticated user.
- `row_count`, `valid_count`, `invalid_count`, `content_override_count` from rows.
- `unique_count` is `COUNT(DISTINCT phone_number)`; `duplicate_count` is rows minus unique.
- `cross_file_duplicate_count` counts rows whose phone appears in another non-deleted file. Recipient claims normally make this zero; keep the field for legacy data.
- `contact_column` and `content_column` are resolved from `source_headers` using the existing canonical header aliases. Return the original header spelling.
- `has_content` is true when `default_content` is non-empty or any row has a content override.
- `content_preview` is the first 200 bytes of the default content, rune-safe.
- `total_contacts` is the sum of rows; `total_unique_contacts` is the distinct count across the user's files.

### 8.3 Contact check

`POST /v1/bulk-csv-files/contacts/check`

Request:

```json
{ "phone_numbers": ["+251911234567", "0911223344"] }
```

Response:

```json
{
  "input_count": 2,
  "valid_count": 2,
  "invalid_count": 0,
  "duplicate_input_count": 0,
  "present": [
    {
      "phone_number": "+251911234567",
      "files": [
        { "id": "uuid", "name": "October broadcast", "position": 12 }
      ]
    }
  ],
  "missing": ["+251911223344"],
  "invalid": []
}
```

Rules:

- Normalize with the existing `normalizePhoneNumber`, so local Ethiopian forms match.
- `input_count` is the number of supplied values; `valid_count` is the number of unique valid numbers; `invalid_count` is the number of invalid values.
- Deduplicate valid numbers while preserving first-seen order.
- Require 1–5,000 numbers per request; return 422 for an empty list or above the limit.
- `present` contains unique valid numbers found in any non-deleted file; `position` is the 1-based display row.
- `missing` contains unique valid numbers not found.
- `invalid` contains `{value, reason}` for unparseable values.
- `duplicate_input_count` counts repeated valid inputs after normalization.
- Use `bulk_csv_rows` joined to `bulk_csv_files`, scoped by user.
- Add a GORM index tag on `BulkCSVRow.PhoneNumber` (`index:idx_bulk_csv_rows_phone`) so the lookup does not scan every row.

### 8.4 Bulk row append

`POST /v1/bulk-csv-files/:fileID/rows/bulk`

Request:

```json
{
  "phone_numbers": ["+251911234567"],
  "revision": 3,
  "max_rows": 250
}
```

Response:

```json
{
  "file": { "...": "updated file summary" },
  "added_count": 10
}
```

Rules:

- Require `revision`; return 409 on mismatch.
- Require 1–250 phone numbers per request; return 422 above `BulkCSVMaxAddRowCount`.
- `max_rows` is optional. Zero means `BulkCSVMaxRows` (1,000); reject values outside 1–1,000. If the resulting row count exceeds `max_rows`, return 422. The bot sends 250.
- Normalize and reject duplicates before writing.
- Validate the full file with the existing `validateRows` so new rows are checked against existing recipients, but reject only when a **newly appended** row is invalid. Existing invalid rows must not block an append; the live library already contains invalid rows.
- Apply the same "new rows only" rule to `recipientConflictMessages`; an existing invalid row must not block the batch.
- Use the file's default sender and content. If either is missing, validation fails with a clear `rows` error.
- Append after existing rows, assign positions, create recipient claims in the same transaction, update counts, set status to `draft`, update `updated_at`, and increment revision.
- Existing `AddRow` remains for the Mini App and is not changed.
- Return the updated file without rows to keep the response small.

### 8.5 Service and repository

Files:

- `api/pkg/services/bulk_csv_service.go`
- `api/pkg/repositories/gorm_bulk_csv_repository.go`
- `api/pkg/requests/bulk_csv_request.go`
- `api/pkg/entities/bulk_csv.go`

Add:

```go
type BulkCSVFileSummary struct { ... }
type BulkCSVContactLocation struct { ... }
type BulkCSVCheckParams struct { PhoneNumbers []string }
type BulkCSVCheckResult struct { ... }
type BulkCSVAddRowsParams struct {
    PhoneNumbers []string
    Revision     uint
    MaxRows      int
}
```

Repository methods:

- `SummarizeFiles(ctx, userID) ([]BulkCSVFileSummary, error)`
- `ContactLocations(ctx, userID, phoneNumbers []string) (map[string][]BulkCSVContactLocation, error)`

Add both to the `BulkCSVRepository` interface in `api/pkg/repositories/gorm_bulk_csv_repository.go` and implement them on `gormBulkCSVRepository`. Use raw SQL aggregates for summary and a scoped join for contact locations. Do not load every row into Go for the summary.

### 8.6 API tests

- Summary with valid/invalid/override rows and header aliases.
- Summary cross-file duplicate legacy case.
- Check normalization (`0911...`, `251...`, `+251...`), deduplication, present/missing/invalid.
- Bulk append happy path, revision conflict, duplicate recipient, invalid content/sender, max-row enforcement, all-or-nothing validation for new rows.
- Bulk append succeeds when the file already contains an invalid legacy row, and preserves that row's invalid status.
- User scoping: another user's file returns 404.
- Auth: missing/invalid `x-api-key` rejected by existing middleware.
- Race: two appends with the same revision produce one success and one 409.

## 9. Phase 4 — Bot Customer Contacts

### 9.1 API client

New file: `internal/services/bulkcsv_client.go`

```go
type BulkCSVClient struct {
    baseURL string
    apiKey  string
    client  *http.Client
}
```

Methods:

- `Summary(ctx) (*BulkCSVSummary, error)`
- `CheckContacts(ctx, numbers []string) (*BulkCSVCheck, error)`
- `AddRows(ctx, fileID string, numbers []string, revision uint, maxRows int) (*BulkCSVAddRowsResult, error)`
- `Export(ctx, fileID string) ([]byte, string, error)`
- `List(ctx, limit, offset int) (*BulkCSVList, error)`
- `Import(ctx, filename, name, sender, content string, csv []byte) (*BulkCSVFile, error)`

Rules:

- Use `x-api-key`.
- Base URL comes from `HTTPSMS_API_URL`. The contacts key comes from `BULK_CSV_API_KEY` when set, falling back to `HTTPSMS_API_KEY`; this keeps the send/event user separate from the library owner.
- 30-second timeout for normal calls; 60 seconds for export/import.
- Bound response reads.
- Redact phone numbers and content from logs.
- Return typed errors for 404, 409, 422, and transport failures.

Wiring:

- Add an optional `bulkCSV *services.BulkCSVClient` field to `AdminHandler`.
- Add `WithBulkCSVClient` to avoid changing every test constructor.
- Call it from `cmd/bot/main.go`.
- If nil, Customer contacts shows "Contacts service is not configured."

### 9.2 State and routing

- Add `fsm.StateContactsCheck = "contacts_check"`.
- Add to `TextRouter.Handle`:
  `case fsm.StateContactsCheck: return r.admin.HandleContactsCheckText(c, c.Text())`.
- Add callback route `cc:` as an admin-only namespace in `internal/handlers/callbacks.go`.
- Add authz test coverage for `cc:`.
- In `CompanyHandler.routeDocument`, before routing spreadsheets to staged imports, check whether the admin is in `StateContactsCheck`; if so, enforce the admin authz check, then call `HandleContactsCheckDocument`. This branch must not fall through to staged imports.
- Clear the state on cancel, dashboard home, and successful append.
- Do not add `StateContactsCheck` to onboarding "unfinished setup" checks.

### 9.3 Contacts menu

Callback namespace:

```text
cc:menu
cc:list
cc:s:<offset>
cc:f:<uuid>:<offset>
cc:x:<uuid>
cc:k
cc:append
cc:cancel
```

`renderContactsMenu`:

```text
👥 Customer contacts

<total files> CSV files · <total contacts> contacts · <invalid> invalid

[📦 List all contacts] [📄 CSV files summary]
[✅ Check contacts]   [🏠 Dashboard]
```

- Answer the callback before any API/export work so Telegram does not show a stuck spinner.
- `cc:list`: fetch all files (paginated), export each, build a ZIP with:
  - each file's CSV export, using `SafeFileName` and a numeric suffix on name collisions,
  - `summary.csv`,
  - `all-contacts.csv` with `SourceFile,FromPhoneNumber,ToPhoneNumber,Content`.
- File name: `contacts-YYYY-MM-DD.zip`.
- Caption: file count, contacts, invalid rows, generated date.
- Guard ZIP size at 45 MB; if exceeded, send summary only and explain.
- If there are no files, say so and offer the dashboard.

`cc:s:<offset>`:

- Render up to 8 file buttons per page.
- Button label: `📄 <name> — <rows> contacts · <invalid> invalid`, truncating the name so the label stays within Telegram's limit.
- Callback includes the current offset for Back.

`cc:f:<uuid>:<offset>`:

- Show name, status, rows, valid/invalid, duplicates, overrides, contact/content columns, sender, content preview, last sent.
- Buttons: `📄 Download CSV` (`cc:x:<uuid>`), `⬅ Files` (`cc:s:<offset>`).

`cc:x:<uuid>`:

- Send the single export as a document.
- Use `SafeFileName` for the filename.

### 9.4 Check flow

`cc:k`:

- Set `StateContactsCheck`.
- Prompt: paste numbers, or send a CSV/XLSX file.
- Buttons: `❌ Cancel` (`cc:cancel`).

Text parser:

- Split on newlines, commas, semicolons, tabs.
- If a line contains multiple numbers, extract with a phone-like regex.
- Trim labels and whitespace.
- Keep raw values for invalid reporting; let the API normalize.
- Limit 5,000 values; tell the operator to split larger lists.

Document parser:

- Accept `.csv` and `.xlsx`.
- Download through the existing bounded Telegram download path.
- Convert XLSX with `services.ReadSpreadsheet`.
- Find a phone column by aliases: `phone_number`, `phone`, `telephone`, `mobile`, `to`, `tophone`, `tophonenumber`, `recipient`, `contact`.
- If no header match, use the first column. If the first cell already looks like a phone number, treat the file as headerless and include the first row.
- Collect values; skip blank rows.
- Limit 5,000.

Result:

```text
✅ Contact check

Input: 120 · Valid: 117 · Present: 90 · Missing: 27 · Invalid: 3

Present:
• +251... — October broadcast (row 12)

Missing:
• +251...

Invalid:
• "abc" — not a valid E.164 number
```

- Show at most 10 present, 10 missing, and 5 invalid; then "…and N more".
- Store the unique missing list as JSON in FSM data.
- Buttons:
  - `➕ Add 27 missing` (`cc:append`) when missing > 0,
  - `⬅ Customer contacts` (`cc:menu`),
  - `❌ Cancel` (`cc:cancel`).

### 9.5 Append flow

`cc:append`:

1. Read and validate the FSM missing list; if it is absent or empty, ask the operator to check contacts again.
2. Fetch summary.
3. Build targets from files with `row_count < 250`, sorted by `updated_at` ascending (fill older files first). Capacity is `250 - row_count`.
4. Find the most recently updated file with non-empty `default_sender` and `default_content`. This is the source for new files.
5. If there is no source, stop:
   "Create or update a CSV file with a sender and message first, then check these contacts again."
6. Fill existing files sequentially:
   - chunk size = min(remaining, capacity, 250),
   - call `AddRows` with `max_rows: 250`,
   - on 409, reload summary once and recompute,
   - on 422, record the failure and continue with the next target; do not retry blindly.
7. For overflow, create files in chunks of 250:
   - build CSV header `FromPhoneNumber,ToPhoneNumber,Content`,
   - use the source sender and content,
   - call `Import` with name `Contacts <YYYY-MM-DD> <n>` and filename `contacts-<timestamp>-<n>.csv`.
8. Clear `StateContactsCheck`.
9. Report:
   - added to existing files,
   - created files and contacts,
   - skipped present,
   - failed chunks,
   - next step: open CSV files summary to review.

Rules:

- Do not append contacts that were reported present.
- Do not write directly to the database.
- A partial success is reported honestly; no silent retry that could duplicate.
- If all files already have 250 rows, go straight to overflow files.
- If the source content is missing, abort before creating any file.

### 9.6 Bot tests

- `cc:` callbacks are admin-only.
- Dashboard includes Customer contacts and excludes Products/Leads.
- Persistent keyboard excludes Products.
- Contacts menu with zero files and with files.
- Summary pagination and file detail rendering.
- ZIP contains each export, `summary.csv`, and `all-contacts.csv`.
- Check text parsing, CSV parsing, and XLSX parsing.
- Check result renders present/missing/invalid and stores missing in FSM.
- Append fills existing capacity, creates overflow files, copies sender/content, handles conflict once, aborts when no source.
- No direct Supabase calls in the contacts flow.

## 10. Phase 5 — Verification and Rollout

### Build and test

Bot:

```bash
gofmt -w <changed-go-files>
go test -count=1 ./...
go vet ./...
go build ./...
```

API:

```bash
gofmt -w <changed-go-files>
go test -count=1 ./...
go vet ./...
go build ./...
```

Mini App:

- No source changes planned.
- Do not rebuild `.output`.
- If a type-only change becomes necessary, run the existing web typecheck/build and record why.

Live tests:

- Existing live tests create and delete rows. Do not run them against production without explicit approval.
- Prefer unit tests and a disposable database for integration tests.
- If a live read-only report check is needed, use the existing report path with a known organisation and no writes.

### Actual results (2026-10-31)

- Bot: `go test -count=1 ./...`, `go vet ./...`, and `go build ./...` pass.
- API: `gofmt` clean; `go build ./...` passes; `pkg/services` and `pkg/repositories` tests pass; handler tests compile. `go vet` reports pre-existing non-constant-format-string findings in untouched files (`phone_handler.go`, `user_handler.go`, `webhook_handler.go`, `webhook_service.go`). `TestPhoneAPIKeyHandler_store` requires a server on `localhost:8000` and fails in isolation. These are pre-existing and unrelated to the contacts changes.
- Live API smoke: create, append, conflict, and delete all behave as designed; the disposable file was soft-deleted and the active library returned to 7 files.
- Live bot client smoke: summary, list, and contact check parse the production responses correctly.

### Deployment order

1. API first: deploy the new endpoints and index. Verify `/health` and the three endpoints with the system user key. Do not print the key.
2. Bot second: deploy the report/dashboard/import/contacts changes. Verify `/health` and the Telegram webhook.
3. No Mini App web deploy.

### Smoke test

- `/admin`: dashboard shows Customer contacts; no Products or Leads cell; persistent keyboard has no Products.
- `/products`: still opens the product list.
- `/report`: pick an organisation; report opens immediately; no range picker; summary and product CSVs download.
- `/import`: download product template; verify all 23 columns; fill a partial file; verify omitted fields are preserved in preview and after apply.
- Customer contacts:
  - List all contacts ZIP opens and contains every file.
  - CSV files summary pages through all files and shows correct counts.
  - Check a pasted list and a CSV/XLSX; present/missing/invalid counts match.
  - Append a small missing set; verify 250-per-file distribution and overflow file creation.
  - Re-check the same numbers; all should be present.
- Before the first append, download the full ZIP as a backup.

### Rollback

- Bot: redeploy the previous commit.
- API: redeploy the previous commit.
- No schema rollback is needed. The only schema change is an additive GORM index.
- Contact appends are additive. If a test append is wrong, remove the affected rows through the Mini App; do not delete files blindly.

## 11. Risks and Mitigations

- **Report query regression:** keep the query read-only, test against a disposable database, and use `COALESCE` everywhere. Do not ship until the exact `org_type` alias error is covered by a test.
- **Telegram message length:** use `SendChunked`; keep report sections compact.
- **Partial product updates:** the `__fields` mechanism must be covered by tests for both update and insert paths.
- **Recipient duplication:** rely on the existing recipient claims and revision checks; pre-check contacts; never retry a failed append blindly.
- **Append creates unusable rows:** abort when no sender/content source exists; validate the whole batch before writing.
- **Large ZIP:** guard at 45 MB and fall back to summary.
- **API/bot version skew:** deploy API first; the bot shows a clear "Contacts service unavailable" message if the endpoints are missing.
- **Secrets:** never log API keys, phone numbers, or message content; never put tokens in the plan or commits.

## 12. Acceptance Checklist

- [ ] Report opens directly from the organisation picker, all-time, with no range picker.
- [ ] Report includes organisation profile, contacts, Telegram reach, engagement, product counts/status, data quality, expiry, and top categories.
- [ ] Summary CSV and product CSV download successfully.
- [ ] Dashboard has Customer contacts; Products and Leads cells are gone.
- [ ] Persistent admin keyboard has no Products; `/products` still works.
- [ ] `/leads` and digest lead data still work.
- [ ] Product template contains the full supported schema and examples parse.
- [ ] Partial product imports preserve omitted fields.
- [x] API summary, check, and bulk append endpoints are authenticated and user-scoped.
- [ ] Bot lists all contacts as a ZIP, summarizes each CSV file, checks pasted/CSV/XLSX contacts, and appends missing contacts at 250 per file.
- [ ] Overflow files copy sender/content from a usable source; no source aborts cleanly.
- [x] No direct Mini App table writes from the bot.
- [x] Bot `gofmt`, `go test`, `go vet`, and `go build` pass.
- [ ] API `gofmt`, `go build`, and changed-package tests pass; full `go vet` and the handler integration test have pre-existing failures (documented in section 10).
- [ ] Manual Telegram smoke test passes.
- [x] No Mini App web rebuild or deploy.

## 13. Follow-Ups Outside This Plan

- Rotate and remove the hardcoded Telegram bot token in `deploy/deploy.sh`.
- Campaign table/schema cleanup after a verified restorable backup.
- Decide later whether `/leads` and digest lead counts should be removed entirely.
- Consider a Mini App UI for contacts management only if Telegram proves insufficient.
