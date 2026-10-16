# Admin onboarding — implementation plan

Turns the admin bot from a command list into a guided funnel:
organisation → products → contacts → ready → campaign.

Every stage is skippable and resumable. The bot stays deployable and green
after each stage, so a regression is always one stage away.

## Stage 1 — Template generation and document sending

The only genuinely new capability. Nothing in the codebase sends a Telegram
document today.

- `services/product_template.go` — header row plus example rows, as CSV and as
  XLSX via `excelize` (already a dependency for reading).
- `services/contact_template.go` — the contact equivalents.
- `services/template_columns.go` — one source of truth for the column list, so
  the template, the `/import` help text and the importer's header check cannot
  disagree.
- `handlers/template_download.go` — send as `tb.Document` with a caption naming
  the format and the one required column.
- Tests: column list matches `EditableCompanyFields`-style allowlists; CSV and
  XLSX round-trip through the real importer header detection.

## Stage 2 — Button dashboard

- Replace the `/admin` command list with an inline menu: New organisation,
  Organisations, Import, Campaigns, Staff, Licences.
- Callback routing for each, reusing the existing handlers so the buttons and
  the commands cannot drift.

## Stage 3 — New organisation, name captured in flow

`StateCompanySetup` gains `name` as step 0. If the session has no `company_id`
yet, the first answer creates the organisation; otherwise it is the existing
profile wizard. One state, two entry points — `/org new` and the button share
every code path after the first question.

## Stage 4 — Post-organisation choice

After the wizard: Get template / Upload file / One at a time / Later. Sets the
active organisation so later stages never ask which org again.

## Stage 5 — Product loop

`/product new` already collects one product. Wrap it so completion offers
*Add another / Upload file / Done with products* rather than ending.

## Stage 6 — Contacts stage

Same shape as products: template or upload or skip. Reuses the staged import
path, which already detects contact versus product files from the header.

## Stage 7 — Ready review and campaign handoff

Combined org + product + contact summary, then hand off to composing.

Risk: the compose flow owns its own FSM state. Handing off must clear the
onboarding state first, or a stale wizard state is inherited. Sequenced last
for this reason.

## Stage 8 — Edit navigation

`✏️ Edit fields` on the review screen, and back-navigation in the wizard.

## Sequencing

1. Template generation and sending — independent, testable, no UI coupling
2. Dashboard buttons
3. Organisation wizard entry
4. Post-org choice
5. Product loop
6. Contacts stage
7. Ready review and handoff
8. Edit navigation

Stages 1–6 carry no integration risk. Stage 7 is the only one that reaches
across FSM states.

## Invariants

- Nothing existing regresses: `/org new`, `/product add`, `/import` and the
  staged preview keep working exactly as they do now.
- The importer's header-based file-type detection is not touched.
- Consent is never written by a file.
- The bot deploys and boots green after every stage.