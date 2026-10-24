package handlers

import (
	"github.com/httpsms/telegram-bot/internal/keyboards"
	tb "gopkg.in/telebot.v4"
)

// The command reference the operator can actually find.
//
// Every command below is registered, so the list is a description of the bot
// rather than an aspiration: a help screen that names commands which do not
// exist is worse than none, because the operator concludes the bot is broken
// rather than that they misremembered.
func (h *AdminHandler) handleHelp(c tb.Context) error {
	return c.Send(helpText, keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

// helpText is a package-level constant so a test can hold it to the set of
// commands that are actually registered.
const helpText = `📖 *Commands*

*Getting around*
` + "`/start`" + ` — dashboard (or register with an invite code)
` + "`/admin`" + ` — back to the dashboard
` + "`/help`" + ` — this list

*Organisations*
` + "`/orgs`" + ` — organisations, alphabetical and paged
` + "`/org`" + ` — one organisation: edit, licence, products, delete
` + "`/org/setup`" + ` — finish a half-completed setup
` + "`/licenses`" + ` — organisations missing a licence document

*Products*
` + "`/products`" + ` — the catalogue
` + "`/product`" + ` — one product: edit fields, add an image
` + "`/product/new`" + ` — build one product by hand
` + "`/import`" + ` — upload a CSV or XLSX file
` + "`/templates`" + ` — download an import template
` + "`/products/pending`" + ` — what an organisation submitted

*Campaigns*
` + "`/compose`" + ` — build one: products, template, preview, recipients
` + "`/broadcast`" + ` — dispatch the campaign you just staged
` + "`/campaigns`" + ` — recent results
` + "`/campaign <id>`" + ` — one campaign's delivery detail
` + "`/promo`" + ` — cross-importer promotion composer (buttons only)
` + "`/report`" + ` — campaign delivery and engagement, or ` + "`/report <id>`" + `
` + "`/leads`" + ` — recent quotes, callbacks and replies
` + "`/importer`" + ` — suppliers, their link and catalogue freshness
` + "`/channel`" + ` — manage channels/groups and publish approved products

*Sending rules*
` + "`/hours`" + ` — sending window and weekly cap per organisation
` + "`/hours <org> 9-21`" + ` — only send between 09:00 and 21:00
` + "`/hours <org> off`" + ` — clear the window
` + "`/hours <org> cap 3`" + ` — cap each contact at 3 campaigns a week

*People and system*
` + "`/staff`" + ` — admins
` + "`/stats`" + ` — totals across the system
` + "`/digest`" + ` — send today's operator summary now

*What the sender guarantees*
• One dispatch per campaign: a second run is refused, never duplicated
• A STOP reply cancels that contact's queued messages immediately
• Nothing is sent outside the organisation's window; it parks and resumes
• "Unknown" means the API never confirmed acceptance — those are not retried`
