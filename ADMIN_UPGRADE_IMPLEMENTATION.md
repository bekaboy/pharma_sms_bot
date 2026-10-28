# Admin Usage and Campaign Removal — Implementation Blueprint

Status: **IMPLEMENTATION IN PROGRESS — CODE/TEST GATES DONE; VERIFY/DEPLOY PENDING**
Repository: `/home/paradox/sms platform/SMS/work/pharma_sms_bot`
Branch: `main`
Baseline commit: `1ae7d3d`
Created: 2026-10-28

This file is the implementation blueprint and verification checklist for the
admin UX upgrade and the removal of the campaign system. Do not start
implementation until the scope and defaults below are accepted.

## How to use this file

- Pending task: `- [ ] Task`
- Completed and verified: `- [x] ~~Task~~`
- Blocked task: `- [ ] **BLOCKED:** Task — reason`
- Every feature has four gates: **Code**, **Tests**, **Verify**, **Deploy**.
- A feature is only complete when all four gates are checked.
- `Deploy` means the change is present in the deployed release and the live smoke
  check for that feature passed.
- Update this file after each feature, not only at the end of a phase.
- Record commands, results, and evidence in the verification log.
- Do not print, write, or commit secrets.
- Do not commit or deploy outside the approved implementation steps.

## 1. Objective

Deliver a complete admin-facing usage redesign and remove the campaign system:

1. Replace the command-oriented admin experience with a persistent button menu
   and screen-specific actions.
2. Keep every screen reachable without typing command syntax.
3. Remove the campaign button, campaign commands, campaign screens, campaign
   sender/dispatcher, campaign reports, and campaign-only data.
4. Keep channel posting, buyer offers, importer product approvals, organisation
   reports, leads, and the daily digest.
5. Fix the command collisions, misleading help, duplicate reply labels, broken
   cancel paths, and destructive-action gaps identified in the audit.
6. Verify every feature with tests, a live check, and a deployment before marking
   it complete.

## 2. Adopted decisions

These defaults are adopted for this plan. Change this section before Phase 1 if
any decision is wrong.

- **Campaign removal is full for active code and UI.**
  - Remove campaign buttons, commands, handlers, services, workers, reports, and
    tests in this implementation.
  - Retain campaign tables read-only for one release.
  - Drop campaign tables only after a verified backup in Phase 9.
- **Keep adjacent features.**
  - Channel posting stays.
  - Buyer offers stay.
  - Importer product approvals stay.
  - Organisation reports, leads, and digest stay.
- **Admin keyboard**:
  - Admin home, Organisations, Products, Imports, Reports, Staff, Channel, Help.
  - Leads live under Reports.
  - Licences and Importers live under Organisations.
- **No campaign replacement feature** is being introduced.
- **No command syntax in user-facing copy.**
  - Commands remain a power-user fallback.
  - Buttons and prompts are the primary path.
- **Import templates are separate from message templates.**
  - `/import/template` becomes the import-template command.
  - `/templates`, `/template`, and `/template-file` are removed or renamed as
    described in the command contract.
- **Licences use British spelling in the UI.**
  - `/licenses` is renamed to `/licences`, or reached only by button.
- **`/stats` is rehomed to the admin surface** without campaign/delivery counts.
- **Historical lead attribution is preserved.**
  - `customer_events.campaign_id` remains nullable for historical rows.
  - The foreign key is dropped before `campaigns` is dropped.
  - New campaign ids are no longer written.

## 3. Scope

### In scope

- Campaign UI and command removal.
- Campaign backend removal.
- Campaign schema cleanup after backup.
- Persistent admin reply keyboard.
- Admin dashboard redesign.
- Organisation list, search, card, setup, approval, and licence flows.
- Product catalogue, search, create, edit, image, review, and delete flows.
- Staged imports and import-template flow.
- Staff list, add, remove, and role flows.
- Organisation reports, leads, and digest.
- Channel posting and importer management.
- Command/help/menu contract tests.
- Callback authorisation, markup-conflict, cancel, and confirmation tests.
- Documentation updates.
- Deployment and live verification.

### Out of scope

- Changes to the httpSMS API.
- Changes to the web SPA.
- Changes to billing or entitlement logic.
- New campaign features or a campaign replacement.
- New pricing, payment, or order features.
- Redesigning buyer or importer self-service beyond campaign-copy cleanup.
- Dropping historical data before a verified backup.

## 4. Target admin wireframe

Legend: `[Button]`, `(command)`, `NEW`, `UPDATED`, `REMOVED`.

### 4.1 Persistent keyboard

```text
┌──────────────────────────────────────────────┐
│ [🏠 Admin home]        [🏢 Organisations]     │
│ [📦 Products]          [📥 Imports]           │
│ [📊 Reports]           [👥 Staff]             │
│ [📣 Channel]           [❓ Help]               │
└──────────────────────────────────────────────┘
```

Rules:

- The keyboard is present on every admin screen.
- `RemoveKeyboard` is not sent from admin screens.
- Campaigns never appear.
- Reply labels must be unique and registered exactly once.
- Screen actions use inline buttons, not reply keyboards.

### 4.2 Entry and role gate

```text
/start
  ├─ admin        → Admin home
  ├─ importer     → Importer menu (own:)
  ├─ buyer        → Buyer menu (b:)
  └─ unknown      → Register / invite
```

Every admin command and callback is guarded. A non-admin receives
“Not authorized”.

### 4.3 Admin home

```text
┌──────────────────────────────────────────────┐
│ 🛠 Admin                                     │
│ 12 active · 2 pending · 1 suspended          │
│ 3 admins · 4 licences missing                │
│ ⏳ 2 organisations waiting for approval      │
│ ⏳ You have an unfinished setup              │
│                                              │
│ [➕ New organisation]  [📊 Reports]          │
│ [📦 Products]          [📥 Imports]          │
│ [🏢 Organisations]     [👥 Staff]            │
│ [📣 Channel]           [🔍 Product search]   │
│ [📄 Licences]          [👥 Leads]            │
│ [⏳ Approve organisations] [⏯ Continue setup] │
└──────────────────────────────────────────────┘
```

Commands: `/admin`, `/help`.

### 4.4 Organisations

```text
[🏢 Organisations] (/orgs)
┌ Organisations — 1–20 of 120 ─────────────────┐
│ [Organisation name]                           │
│ ...                                           │
│ [◀ Prev] [Next ▶]                             │
│ [⏸ Show deactivated] / [✅ Hide deactivated]  │
│ [🔍 Search] [➕ New]                          │
│ [🏠 Dashboard]                                │
└──────────────────────────────────────────────┘
        │
        ▼
┌ Organisation card ───────────────────────────┐
│ Name · ID · status                           │
│ Type · TIN · address · phone                 │
│ Licence: attached / missing                  │
│ Products · Contacts                          │
│ [✏️ Edit] [📄 Licence]                       │
│ [📦 Products] [🔗 Invite] [🔔 Nudge]         │
│ [✅ Activate / ⏸ Deactivate]                 │
│ [🗑 Delete] [🏠 Dashboard]                   │
└──────────────────────────────────────────────┘
```

Organisation setup wizard:

```text
Name → Type (Wholesale / Import) → Address → Phone → TIN → Licence upload → Finish
[⏭ Skip] [❌ Cancel] [🏠 Dashboard]
```

Pending approvals:

```text
[⏳ Approve organisations]
  → Pending list
  → [🔎 Review organisation]
      → Review card: type, TIN, address, phone, licence, products, contacts
      → [✅ Approve] [❌ Reject] [✏️ Edit] [📄 Licence]
      → [↩ Back to queue] [🏠 Dashboard]
```

Licences:

```text
[📄 Licences] (/licences)
  → [📄 With document]
  → [⚠️ Missing document]
  → Paged organisation list
  → Organisation licence screen
```

### 4.5 Products and catalogue

```text
[📦 Products] (/products)
  → If no active organisation: organisation picker
  → Product menu for the organisation:
      [➕ Create product]
      [✏️ Edit products]
      [👁 View products]
      [📋 Paste products]
      [📥 Import file]
      [📄 Template]
      [📨 Request approval]  (importer only)
```

Product list:

```text
┌ Products — Organisation — All — 1–20 of 500 ─┐
│ ◉ All  ▫ In stock  ▫ No image  ▫ Expiring     │
│ product rows: name, stock, price, expiry      │
│ [◀] [▶]                                      │
│ [🏠 Dashboard]                                │
└──────────────────────────────────────────────┘
```

Product detail:

```text
┌ Product ─────────────────────────────────────┐
│ Name, ID, organisation                       │
│ Brand, generic, manufacturer, pack, price    │
│ Stock, expiry, image                         │
│ [✏️ Edit] [🖼 Add image] [📄 Original text]   │
│ [📨 Request approval]  (importer only)        │
│ [🗑 Delete] [↩ Back]                         │
└──────────────────────────────────────────────┘
```

Product search:

```text
[🔍 Product search] (/product/find)
  → “Send a name, brand, generic, manufacturer, or pasted text.”
  → Exact matches / closest matches
  → [Product] [Organisation] buttons
  → [◀] [▶] [🔍 Search again] [🏠 Dashboard]
```

New product builder:

```text
Organisation picker
  → Type: Medicine / Equipment / General
  → Guided fields
  → Review
      [✅ Save]
      [✏️ Identity] [💵 Price/stock] [📦 Packaging] [📝 Details]
      [❌ Cancel]
  → After save: [➕ Add another] [📷 Add image] [📦 Products]
```

Product reviews:

```text
[📥 Awaiting review] (/submissions)
  → Submission list
  → [✅ Approve] [❌ Reject with reason]
```

### 4.6 Imports

```text
[📥 Imports] (/import)
┌ Import ──────────────────────────────────────┐
│ Download a template, fill it in, send it back.│
│ Everything is previewed before writing.       │
│                                               │
│ [📄 Products CSV] [📊 Products Excel]         │
│ [📄 Contacts CSV] [📊 Contacts Excel]         │
│ [📋 Column reference] [🏢 Organisations]      │
│ [🏠 Dashboard]                                │
└──────────────────────────────────────────────┘
        │
        ▼
Attach file → Staged preview
  → [✅ Apply] [🗑 Discard]
  → After apply: [↩ Roll back] with full batch reference
```

### 4.7 Staff

```text
[👥 Staff] (/staff)
┌ Admins ──────────────────────────────────────┐
│ • Name — admin                               │
│ • Telegram 123 — operator                    │
│                                              │
│ [➕ Add an admin]                            │
│ [🏠 Dashboard]                               │
└──────────────────────────────────────────────┘
        │
        ▼
[➕ Add an admin] → “Send their Telegram ID.”
  → add
  → list

Staff row actions:
  [Change role] [Remove admin]
```

### 4.8 Reports, leads, digest

```text
[📊 Reports] (/report)
┌ Organisation reports — 1–20 of 120 ──────────┐
│ [Organisation]                               │
│ [◀ Prev] [Next ▶]                            │
│ [🏠 Dashboard]                               │
└──────────────────────────────────────────────┘
        │
        ▼
Choose period:
  [Last 7 days] [Last 30 days] [Last 90 days] [All time]
        │
        ▼
┌ Report — Organisation ───────────────────────┐
│ Status · type · period                       │
│ Leads · replies · opt-outs                   │
│ Licence documents · channel posts            │
│ [📄 CSV] [🔄 Change range]                   │
│ [🏢 Organisations] [🏠 Dashboard]            │
└──────────────────────────────────────────────┘
```

Leads:

```text
[👥 Leads] (/leads)
  → Recent quotes, callbacks, replies, opt-outs
  → [📊 Reports] [🏠 Dashboard]
```

Digest:

```text
/digest
  → Sends today’s operator summary to admin chats
  → Pending approvals, stale importers, unlinked wholesalers, new leads, opt-outs
  → [👥 Leads] [📊 Reports]
```

### 4.9 Channel

Channel is retained because it publishes approved products; it is not a campaign.

```text
[📣 Channel] (/channel)
┌ Channel manager ─────────────────────────────┐
│ Registered channels/groups                   │
│ [✍️ New post] [🕘 History] [♻️ Refresh]      │
│ [Pause/Resume target]                        │
│ [✖ Close]                                    │
└──────────────────────────────────────────────┘
        │
        ▼
New post:
  → Choose destinations
  → Choose importer
  → Choose approved products
  → Preview
  → [📣 Post now] [✏️ Change products]
  → [↩ Destinations] [✖ Cancel]
```

### 4.10 Importers

```text
/importer
┌ Importers ───────────────────────────────────┐
│ Name · linked/unlinked · last verified       │
│ product count                                │
│ [Organisation card]                          │
│ [🏠 Dashboard]                               │
└──────────────────────────────────────────────┘
        │
        ▼
Organisation card:
  [📦 Products] [🔗 Invite] [🔔 Nudge]
  [📨 Request approval]  (when drafts/rejected products exist)
```

### 4.11 Help

```text
[❓ Help] (/help)
┌ Command reference ───────────────────────────┐
│ Getting around                               │
│ Organisations                                │
│ Products                                     │
│ Imports                                      │
│ Staff                                        │
│ Reports and leads                            │
│ Channel                                      │
│ Importers                                    │
│ Buyer commands                               │
│                                              │
│ [🏠 Dashboard]                               │
└──────────────────────────────────────────────┘
```

## 5. Command contract

| Command | Target | Notes |
|---|---|---|
| `/admin` | Keep | Admin home |
| `/start` | Keep | Role-aware entry |
| `/help` | Keep | Rewrite; no campaign section |
| `/stats` | Keep / rehome | Admin system totals; remove campaign/delivery metrics |
| `/digest` | Keep | Daily operator summary |
| `/submissions` | Keep | Product review queue |
| `/submission` | Keep | `approve` / `reject <reason>`; button-first |
| `/templates` | Remove / rename | Currently message templates; campaign-only |
| `/template` | Remove | `save` / `delete` / `preview`; campaign-only |
| `/template-file` | Rename | Import template download; currently wrong usage text |
| `/hours` | Remove | Campaign sending policy only |
| `/staff` | Keep | Admin list |
| `/staff/add` | Keep | Button prompt for Telegram ID |
| `/staff/remove` | Keep | Button-first |
| `/staff/role` | Keep | Button-first |
| `/channel` | Keep | Channel posting; not a campaign |
| `/promo` | Remove | Cross-importer campaign composer |
| `/report` | Keep | Organisation reports only |
| `/report <id>` | Remove | Campaign report |
| `/importer` | Keep | Supplier index |
| `/leads` | Keep | Quotes, callbacks, replies |
| `/compose` | Remove | Campaign builder |
| `/broadcast` | Remove | Campaign dispatch |
| `/campaigns` | Remove | Campaign list |
| `/campaign` | Remove | Campaign detail |
| `/companies` | Remove | Duplicate of `/orgs` |
| `/products` | Keep + fix | Admin handler is currently shadowed by owner handler |
| `/product` | Keep | Product detail/edit |
| `/product/add` | Keep | Power-user create |
| `/product/new` | Keep | Guided builder |
| `/product/find` | Keep | Search |
| `/product/dup` | Keep | Missing-image worklist |
| `/import` | Keep | Import help |
| `/import/apply` | Keep | Hidden action; button |
| `/import/discard` | Keep | Hidden action; button |
| `/import/rollback` | Keep | Hidden action; button |
| `/orgs` | Keep | Organisation list |
| `/org` | Keep | Organisation detail/edit/status/delete |
| `/org/new` | Keep | Create + guided setup |
| `/org/find` | Keep | Search; button prompt preferred |
| `/org/setup` | Keep | Resume setup |
| `/licenses` | Rename | Use `/licences`; button-first |
| `/register` | Keep | Owner flow |
| `/products/submit` | Keep | Owner flow |
| `/products/pending` | Keep | Owner flow; remove from admin help |
| `/stop` | Keep | Buyer flow |
| `/resume` | Keep | Buyer flow |
| `/offers` | Keep | Buyer flow |

Telegram menu constraint: `/import/apply`, `/import/discard`, `/import/rollback`,
`/product/add`, `/org/new`, `/org/find`, `/org/setup`, `/staff/add`,
`/staff/remove`, `/staff/role`, `/products/submit`, `/products/pending`, and
`/template-file` are exact-text handlers, not valid Telegram command-menu entries
because telebot only matches `^(/\w+)`. Reach them by buttons or rename them to
single-segment commands if they must appear in the menu.

## 6. Campaign removal boundary

### 6.1 Remove from UI

- `dashCampaign` and the dashboard campaign cell.
- `renderCampaignPicker`.
- `handleCampaignPickCallback`.
- Promoter reply keyboard.
- “Start a campaign” onboarding CTA and campaign footer copy.
- Campaign counts in organisation cards, approval reviews, and setup summaries.
- Campaign copy in importer menus and onboarding.

### 6.2 Remove commands and routes

- `/compose`
- `/broadcast`
- `/campaigns`
- `/campaign`
- `/companies`
- `/promo`
- `/hours`
- `/template`
- `/templates`
- `/template-file` as a campaign-adjacent name; replace with `/import/template`
- `promo:` callback namespace.
- `camp:` callback namespace.

### 6.3 Remove handlers and services

Verify shared symbols with `rg` before deleting anything used outside campaigns.

- `internal/handlers/promoter.go`
- `internal/handlers/composer.go`
- `internal/handlers/dryrun.go` if it has no live route
- Campaign parts of `internal/handlers/admin_dashboard.go`
- Campaign parts of `internal/handlers/admin_nav.go`
- Campaign parts of `internal/handlers/onboarding_funnel.go`
- Campaign counts/copy in `internal/handlers/admin_org.go`
- Campaign counts/copy in `internal/handlers/org_approval.go`
- Campaign counts/copy in `internal/handlers/company_setup.go`
- Campaign report parts of `internal/handlers/reports.go`
- Campaign copy in `internal/handlers/importer.go`
- `campaigns` field and `WithCampaignSender` in `internal/handlers/admin.go`
- Promoter wiring in `internal/handlers/router.go`
- `promo:` and `camp:` routing in `internal/handlers/callbacks.go`
- Promoter keyboard in `internal/keyboards/inline.go`
- `internal/services/composer.go`
- Campaign sender in `internal/services/sender.go`
- `internal/services/dispatcher.go`
- `internal/services/campaign_report.go`
- Campaign-specific functions in `internal/services/delivery.go`
- Campaign routing in `internal/services/channels.go`
- Campaign recipient functions in `internal/services/inbound.go`; keep inbound events
- Campaign query functions in `internal/services/product_query.go`
- Campaign stats in `internal/services/catalogue_query.go`
- Campaign count in `internal/services/company_profile.go`
- Campaign history handling in `internal/services/orgs.go`
- Campaign fields/query in `internal/services/org_report.go`
- Campaign sender wiring and dispatcher in `cmd/bot/main.go`
- Campaign menu entries in `cmd/bot/commands.go`
- Campaign config in `internal/config/config.go`
- Campaign tests listed in Phase 2

### 6.4 Keep

- `internal/handlers/channel.go`
- `internal/handlers/promotions_admin.go`
- `internal/services/offers.go`
- `internal/services/telegram_sender.go`
- `internal/services/telegram_pace.go`
- `internal/services/inbound.go` event ingestion
- `internal/handlers/reports.go` organisation reports, leads, digest
- `internal/handlers/importer.go`
- `internal/handlers/buyer.go`
- `internal/services/httpsms.go` for invites and direct messages
- `internal/services/r2.go`
- `SENDER_ORG_ID` for channel ownership
- `TELEGRAM_DAILY_MAX` for channel/direct messages
- `CHANNEL_POSTING_ENABLED`

### 6.5 Config cleanup

Remove only after confirming no non-campaign caller:

- `PROMOTER_TELEGRAM_IDS`
- `PromoterAllowlist`
- `SMS_QUEUE_PER_SECOND`
- `SMS_QUEUE_PAUSE_EVERY`
- `SMS_QUEUE_PAUSE_SECONDS`
- `SMS_DAILY_MAX`
- `SMS_QUEUE_WORKERS`
- Campaign-specific `DailyBudget` / pacer code if unused elsewhere

Keep and update copy:

- `SENDER_ORG_ID` — now “channel post owner”, not campaign owner.
- `TELEGRAM_DAILY_MAX` — direct-message/channel pacing.
- `CHANNEL_POSTING_ENABLED`.

### 6.6 Schema cleanup

Create `internal/migrations/026_remove_campaigns.sql` in Phase 9 only after a
verified backup.

Order:

```sql
-- Drop the historical foreign key first; keep customer_events rows.
ALTER TABLE customer_events
  DROP CONSTRAINT IF EXISTS customer_events_campaign_id_fkey;

-- Campaign delivery ledger.
DROP TABLE IF EXISTS campaign_messages;

-- Campaigns reference templates; drop campaigns before templates.
DROP TABLE IF EXISTS campaigns;

-- Campaign-only sending policy.
DROP TABLE IF EXISTS send_policy;

-- Message templates are campaign-only; verify no remaining reader first.
DROP TABLE IF EXISTS templates;
```

Keep `customer_events.campaign_id` nullable as historical attribution unless a
later, separately approved migration renames or removes it.

Update `internal/migrations/runner_test.go` to include
`026_remove_campaigns.sql`.

## 7. Implementation phases

### Phase 0 — Baseline and safety

- [x] ~~Confirm repository, branch, and clean intended working tree.~~
- [x] ~~Run `gofmt -w` only after edits begin; baseline needs no formatting.~~
- [x] ~~Run `go test ./...`.~~
- [x] ~~Run `go vet ./...`.~~
- [x] ~~Run `go build ./...`.~~
- [x] ~~Record baseline results in the verification log.~~
- [x] ~~Confirm no secrets are printed or written.~~
- [ ] **BLOCKED:** Confirm a restorable database backup/snapshot exists before Phase 9 — no backup access yet.
- [x] ~~Confirm the user accepts the adopted decisions in Section 2.~~

### Phase 1 — Campaign UI and command removal

- [x] ~~Remove campaign dashboard cell, picker, and callbacks.~~
- [x] ~~Remove campaign reply keyboard and promoter menu.~~
- [x] ~~Remove campaign commands from registration, help, and public menu.~~
- [x] ~~Remove “Start a campaign” CTA and campaign footer copy from onboarding.~~
- [x] ~~Remove campaign counts and copy from organisation and approval screens.~~
- [x] ~~Remove campaign copy from importer screens.~~
- [x] ~~Keep channel, offers, importer approvals, reports, leads, and digest.~~
- [x] ~~Add/adjust tests for absent campaign commands and copy.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify no campaign button, command, or count is visible.
- [ ] Deploy this phase and record the live check.

### Phase 2 — Campaign backend removal

- [x] ~~Remove campaign handlers and services listed in Section 6.3.~~
- [x] ~~Remove campaign config listed in Section 6.5.~~
- [x] ~~Remove campaign tests and fixtures.~~
- [x] ~~Update README, ONBOARDING_PLAN, and implementation docs.~~
- [x] ~~Confirm shared senders and channel code still build.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify channel posting, invites, offers, and leads still work.
- [ ] Deploy this phase and record the live check.

### Phase 3 — Admin keyboard and dashboard

- [x] ~~Add the persistent admin keyboard.~~
- [x] ~~Register each reply label exactly once.~~
- [x] ~~Ensure admin screens never send `RemoveKeyboard`.~~
- [x] ~~Add dashboard counts for active/pending/suspended organisations.~~
- [x] ~~Add admin count, missing-licence count, pending approvals, and unfinished setup.~~
- [x] ~~Add dashboard entry points for Organisations, Products, Imports, Reports, Staff, Channel, Product search, Licences, Leads, and Help.~~
- [x] ~~Keep conditional rows for pending approvals and continue setup.~~
- [x] ~~Add tests for keyboard labels, dashboard buttons, and markup conflicts.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify the keyboard survives every admin screen transition.
- [ ] Deploy this phase and record the live check.

### Phase 4 — Organisations

- [x] ~~Add organisation list paging, search prompt, new, and deactivated toggle.~~
- [x] ~~Remove campaign count from the organisation card.~~
- [x] ~~Add licence status and licence actions.~~
- [x] ~~Add importer invite and nudge actions.~~
- [x] ~~Add pending-approval queue and review card.~~
- [x] ~~Add approve/reject with owner notification.~~
- [x] ~~Add delete confirmation.~~
- [x] ~~Update setup wizard copy and remove campaign language.~~
- [x] ~~Add tests for search, paging, approval, licence, delete, and setup.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify organisation journeys end to end.
- [ ] Deploy this phase and record the live check.

### Phase 5 — Products, reviews, and imports

- [x] ~~Fix the `/products` admin/owner handler collision.~~
- [x] ~~Add product list filters, paging, detail, edit, image, original text, delete.~~
- [x] ~~Add product search prompt and exact/closest results.~~
- [x] ~~Add new product builder and paste flow entry points.~~
- [x] ~~Add product review queue with approve/reject reason.~~
- [x] ~~Add missing-image worklist.~~
- [x] ~~Add import help, templates, staged preview, apply, discard, and rollback.~~
- [x] ~~Make rollback use the full batch reference.~~
- [x] ~~Rename import templates to `/import/template`; remove message templates.~~
- [x] ~~Add tests for the handler collision, search, review, import, and rollback.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify product and import journeys end to end.
- [ ] Deploy this phase and record the live check.

### Phase 6 — Staff, reports, leads, and digest

- [x] ~~Add staff list and add-admin prompt.~~
- [x] ~~Add remove-admin and change-role actions.~~
- [x] ~~Prevent removal of the last admin.~~
- [x] ~~Remove campaign delivery from organisation reports.~~
- [x] ~~Keep lead, reply, opt-out, licence, and channel-post reporting.~~
- [x] ~~Add CSV export and range picker.~~
- [x] ~~Keep leads and digest; remove campaign references.~~
- [x] ~~Add tests for staff, reports, CSV, leads, and digest.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify staff, reports, leads, and digest.
- [ ] Deploy this phase and record the live check.

### Phase 7 — Channel and importers

- [x] ~~Keep channel manager, history, destinations, importer/product selection,
      preview, and post.~~
- [x] ~~Update channel copy to “post offers”, not “campaign”.~~
- [x] ~~Keep importer index, invite, nudge, and product approval requests.~~
- [x] ~~Update importer copy from “hidden from campaigns” to “hidden from channel
      posts and offers”.~~
- [x] ~~Add tests for channel and importer flows.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify channel posting and importer approvals.
- [ ] Deploy this phase and record the live check.

### Phase 8 — Command, help, and routing contract

- [x] ~~Update the public command menu; keep it at or below 20 entries.~~
- [x] ~~Rewrite `/help` to match registered commands.~~
- [x] ~~Remove campaign and sending-rules help sections.~~
- [x] ~~Ensure help does not list owner-only commands as admin commands.~~
- [x] ~~Ensure hidden exact-text routes are not advertised as menu commands.~~
- [x] ~~Fix duplicate reply labels.~~
- [x] ~~Fix cancel routing and FSM clearing.~~
- [x] ~~Fix `yes`/`no` confirmation handling.~~
- [x] ~~Add a help contract test.~~
- [x] ~~Add callback authorisation tests for every admin namespace.~~
- [x] ~~Add markup-conflict tests for reply/inline keyboards.~~
- [x] ~~Run tests, vet, and build.~~
- [ ] Verify menu, help, cancel, and confirmation behavior.
- [ ] Deploy this phase and record the live check.

### Phase 9 — Campaign schema cleanup

- [ ] Confirm the latest database backup is restorable.
- [ ] Record the backup timestamp and storage location without secrets.
- [ ] Add `026_remove_campaigns.sql`.
- [ ] Add the migration to the runner test.
- [ ] Run tests, vet, and build.
- [ ] Apply the migration to the live database.
- [ ] Verify `campaigns`, `campaign_messages`, `send_policy`, and `templates`
      are absent.
- [ ] Verify `customer_events` rows still exist and lead history is intact.
- [ ] Verify channel posts, offers, leads, and reports still work.
- [ ] Deploy this phase and record the live check.
- [ ] Roll back from backup if any verification fails.

### Phase 10 — Final verification and release

- [x] ~~Run `gofmt` on all changed Go files.~~
- [x] ~~Run `go test ./...`.~~
- [x] ~~Run `go vet ./...`.~~
- [x] ~~Run `go build ./...`.~~
- [ ] Run the complete manual Telegram smoke checklist.
- [x] ~~Verify `/health` returns 200 on the deployed service.~~
- [x] ~~Verify the Render deploy is live.~~
- [ ] Verify no campaign button, command, count, report, or copy remains.
- [ ] Verify the persistent keyboard and every admin journey.
- [ ] Update this file with the final verification log.
- [ ] Update README and operator documentation.
- [ ] Mark the release complete.

## 8. Feature completion matrix

A feature is complete only when Code, Tests, Verify, and Deploy are all checked.

| ID | Feature | Code | Tests | Verify | Deploy |
|---|---|---|---|---|---|
| F1 | Campaign UI removed | [x] | [x] | [ ] | [ ] |
| F2 | Campaign commands removed | [x] | [x] | [ ] | [ ] |
| F3 | Campaign backend removed | [x] | [x] | [ ] | [ ] |
| F4 | Campaign schema cleanup | [ ] | [ ] | [ ] | [ ] |
| F5 | Persistent admin keyboard | [x] | [x] | [ ] | [ ] |
| F6 | Admin dashboard | [x] | [x] | [ ] | [ ] |
| F7 | Organisation list and card | [x] | [x] | [ ] | [ ] |
| F8 | Pending approvals | [x] | [x] | [ ] | [ ] |
| F9 | Licence review | [x] | [x] | [ ] | [ ] |
| F10 | Organisation setup | [x] | [x] | [ ] | [ ] |
| F11 | Product catalogue | [x] | [x] | [ ] | [ ] |
| F12 | Product search | [x] | [x] | [ ] | [ ] |
| F13 | Product builder and paste | [x] | [x] | [ ] | [ ] |
| F14 | Product review queue | [x] | [x] | [ ] | [ ] |
| F15 | Imports and rollback | [x] | [x] | [ ] | [ ] |
| F16 | Staff management | [x] | [x] | [ ] | [ ] |
| F17 | Organisation reports and CSV | [x] | [x] | [ ] | [ ] |
| F18 | Leads and digest | [x] | [x] | [ ] | [ ] |
| F19 | Channel posting | [x] | [x] | [ ] | [ ] |
| F20 | Importer management | [x] | [x] | [ ] | [ ] |
| F21 | Command/help/menu contract | [x] | [x] | [ ] | [ ] |
| F22 | Callback authz and markup | [x] | [x] | [ ] | [ ] |
| F23 | Cancel and confirmation fixes | [x] | [x] | [ ] | [ ] |
| F24 | Copy and documentation cleanup | [x] | [x] | [ ] | [ ] |
| F25 | Deployment and live smoke | [ ] | [ ] | [ ] | [ ] |

## 9. Manual Telegram smoke checklist

Run after the final deploy, and after each phase where the feature changed.

- [ ] `/start` as admin opens the admin home.
- [ ] `/start` as importer opens the importer menu.
- [ ] `/start` as buyer opens the buyer menu.
- [ ] The persistent admin keyboard is visible and survives screen changes.
- [ ] `/admin` shows counts and all expected buttons.
- [ ] No campaign button or campaign copy is visible.
- [ ] `/compose`, `/broadcast`, `/campaigns`, `/campaign`, `/companies`, `/promo`,
      and `/hours` are unavailable.
- [ ] `/products` opens the admin catalogue, not the owner catalogue.
- [ ] Organisation search, paging, card, edit, licence, products, invite, nudge,
      activate, deactivate, and delete work.
- [ ] Pending approval review, approve, reject, and owner notification work.
- [ ] Product search, detail, edit, image, original text, delete, and missing-image
      worklist work.
- [ ] Product review queue approve/reject works.
- [ ] Import template, upload, preview, apply, discard, and rollback work.
- [ ] Staff list, add, remove, and role work.
- [ ] Organisation reports, range picker, CSV, leads, and digest work.
- [ ] Channel manager, destinations, importer selection, product selection,
      preview, and post work.
- [ ] Importer index, invite, nudge, and approval request work.
- [ ] `/help` matches the registered commands.
- [ ] Cancel clears the active state and returns to a useful screen.
- [ ] Destructive actions ask for confirmation.
- [ ] Every error and empty state offers a next action.
- [ ] `/health` returns 200.

## 10. Verification log

Record evidence here. Do not include secrets.

| Date | Feature | Code | Tests | Verify | Deploy | Evidence |
|---|---|---|---|---|---|---|
| 2026-10-28 | Plan created | n/a | n/a | n/a | n/a | `ADMIN_UPGRADE_IMPLEMENTATION.md` created |
| 2026-10-28 | Phase 0 baseline | n/a | pass | pass | pending | `go test ./...`, `go vet ./...`, `go build ./...` all passed at `1ae7d3d` |
| 2026-10-28 | Campaign UI/backend removal | pass | pass | pending | pending | Deleted campaign handlers/services/tests; removed commands, callbacks, config, menu entries, reports and copy; `go test/vet/build` pass |
| 2026-10-28 | Admin keyboard/dashboard | pass | pass | pending | pending | Persistent admin reply keyboard; `/admin` installs it; dashboard counts and entry points updated; no admin `RemoveKeyboard`; tests pass |
| 2026-10-28 | Routing/help contract | pass | pass | pending | pending | `/products` owner collision fixed; full batch ids shown for rollback; help/menu/callback/markup tests pass |
| 2026-10-28 | Staff management | pass | pass | pending | pending | Add prompt now consumes text via `StateStaffAdd`; staff rows open role/remove actions; last-admin demotion/removal blocked; helper tests added |
| 2026-10-28 | Final code checks | pass | pass | pending | pending | `gofmt` clean; `go test -count=1 ./...`, `go vet ./...`, `go build ./...` pass; help/report copy checked for campaign remnants |
| 2026-10-28 | Commit and deploy | pass | pass | live | deployed | Commit `b545634` pushed to `main`; Render deploy `dep-dbh65s2jnfac73ecmj9g` is live; `/health` returned 200 with body `ok` |
| 2026-10-28 | Schema cleanup | n/a | n/a | deferred | deferred | User chose to defer campaign table removal until after a verified backup; no `026` migration added |
|  |  |  |  |  |  |  |
|  |  |  |  |  |  |  |
|  |  |  |  |  |  |  |

## 11. Rollback

- Before Phase 9, rollback is a code revert; campaign tables still exist.
- After Phase 9, rollback requires restoring the verified database backup and
  redeploying the previous release.
- Keep the backup until the new release has passed the full smoke checklist.
- Do not drop campaign tables in the same deploy as the UI removal unless the
  backup has been explicitly verified.

## 12. Definition of done

The implementation is complete only when:

- Every feature in the completion matrix is checked.
- Every phase checklist is complete or explicitly cancelled.
- `go test ./...`, `go vet ./...`, and `go build ./...` pass.
- The manual Telegram smoke checklist passes.
- The deployed service is healthy.
- No campaign UI, command, count, report, or copy remains.
- Channel, offers, importer approvals, reports, leads, and digest still work.
- The verification log is complete.
- README and operator documentation are updated.
