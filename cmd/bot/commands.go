package main

import tb "gopkg.in/telebot.v4"

// publicCommands is the menu Telegram shows when the operator types "/".
//
// It lists the commands worth discovering from a standing start. The rest of
// the registered commands are steps in a flow (product/add, org/setup) or
// variants reached by a button, and putting all of them in the menu would bury
// the six that matter.
func publicCommands() []tb.Command {
	return []tb.Command{
		{Text: "start", Description: "Dashboard, or register with an invite code"},
		{Text: "admin", Description: "Admin dashboard"},
		{Text: "compose", Description: "Build a campaign"},
		{Text: "broadcast", Description: "Dispatch the staged campaign"},
		{Text: "channel", Description: "Post offers to the channel"},
		{Text: "report", Description: "Campaign delivery and engagement"},
		{Text: "leads", Description: "Recent quotes, callbacks and replies"},
		{Text: "promo", Description: "Cross-importer promotion composer"},
		{Text: "importer", Description: "Suppliers and catalogue freshness"},
		{Text: "import", Description: "Upload a contacts or product file"},
		{Text: "products", Description: "Product catalogue"},
		{Text: "product", Description: "One product: detail, edit, image"},
		{Text: "orgs", Description: "Organisations, alphabetical and paged"},
		{Text: "org", Description: "One organisation: details, edit, licence, products, delete"},
		{Text: "templates", Description: "Import templates"},
		{Text: "hours", Description: "Sending hours and weekly cap"},
		{Text: "staff", Description: "Admins"},
		{Text: "offers", Description: "Latest offers from suppliers"},
		{Text: "stop", Description: "Stop receiving messages"},
		{Text: "help", Description: "Every command"},
	}
}
