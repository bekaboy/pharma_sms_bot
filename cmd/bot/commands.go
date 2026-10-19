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
		{Text: "campaigns", Description: "Recent campaign results"},
		{Text: "campaign", Description: "One campaign's delivery detail"},
		{Text: "import", Description: "Upload a contacts or product file"},
		{Text: "products", Description: "Product catalogue"},
		{Text: "orgs", Description: "Manage organisations"},
		{Text: "hours", Description: "Sending hours and weekly cap"},
		{Text: "staff", Description: "Admins"},
		{Text: "stats", Description: "Totals across the system"},
		{Text: "help", Description: "Every command"},
	}
}
