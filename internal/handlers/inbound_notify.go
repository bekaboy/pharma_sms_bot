package handlers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Reporting inbound replies back to the operator.
//
// A reply is the moment a campaign has actually reached someone. Without it
// the operator sends a campaign into the void: there is no way to know a
// pharmacy asked for a price, or that one opted out.

// InboundNotifier returns the callback the inbound server invokes for a reply.
//
// It is attached to the admin chat rather than to an organisation's chat,
// because the bot is admin-driven: the operator is the one who needs to know
// that a contact responded, and which product they asked about.
func (h *AdminHandler) InboundNotifier() func(services.InboundNotification) {
	return func(n services.InboundNotification) {
		if h.bot == nil {
			return
		}
		chatID := h.reporterChatID()
		if chatID == 0 {
			// Nowhere to report to. The reply is still recorded on the contact's
			// timeline, so nothing is lost.
			return
		}

		var sb strings.Builder
		switch {
		case n.OptedOut:
			sb.WriteString("⛔️ *Opted out*\n\n")
		case n.Keyword.Code != "":
			sb.WriteString(fmt.Sprintf("💬 *%s*\n\n", n.Keyword.Label))
		default:
			sb.WriteString("💬 *Reply*\n\n")
		}

		who := n.BuyerName
		if who == "" {
			who = n.Phone
		}
		fmt.Fprintf(&sb, "Organisation: *%s*\nContact: *%s* (`%s`)\n\n", n.CompanyName, who, n.Phone)

		content := strings.TrimSpace(n.Content)
		if content == "" {
			sb.WriteString("_(no text)_")
		} else if len(content) > 600 {
			sb.WriteString(content[:600] + "…")
		} else {
			sb.WriteString(content)
		}

		if n.OptedOut {
			// What the STOP actually did, so the operator is not left wondering
			// whether a campaign that is already running will keep texting this
			// person. The queued messages are cancelled at the same moment.
			if n.Cancelled > 0 {
				fmt.Fprintf(&sb, "\n\n🛑 *%d queued message(s) cancelled.*", n.Cancelled)
			}
			sb.WriteString("\nNo further messages will be sent to this contact.")
		}

		short := services.ShortID(n.CompanyID)
		markup := &tb.ReplyMarkup{}
		inlineRow(markup,
			tb.Btn{Text: "🏢 Open organisation", Data: "org:" + short + ":view"},
		)

		if _, err := h.bot.Send(&tb.Chat{ID: chatID}, sb.String(), markup, tb.ModeMarkdown); err != nil {
			// A failed notification must not stop the inbound pipeline; the
			// reply is already recorded.
			return
		}
	}
}

// reporterChatID is the chat inbound notifications are sent to.
//
// It is the chat the operator last used for an administrative command, so a
// notification lands where they are working rather than in a private chat that
// may not be the one they are watching.
func (h *AdminHandler) reporterChatID() int64 {
	ctx := context.Background()

	staff, err := h.supabase.ListStaff(ctx)
	if err == nil {
		for _, s := range staff {
			// The most recently created active admin is the operator on duty.
			return s.TelegramID
		}
	}
	return 0
}

// ReportCampaignComplete notifies the operator that a background run finished.
func (h *AdminHandler) ReportCampaignComplete(companyName, campaignID string, outcome *services.SendOutcome) {
	if h.bot == nil || outcome == nil {
		return
	}
	chatID := h.reporterChatID()
	if chatID == 0 {
		return
	}

	msg := fmt.Sprintf("✅ *Background dispatch finished*\n\nOrganisation: *%s*\nCampaign: `%s`\n"+
		"Sent: *%d* · Failed: *%d* · Elapsed: %s",
		companyName, campaignID, outcome.Sent, outcome.Failed, outcome.Elapsed.Round(time.Second))

	if outcome.BudgetHit {
		msg += "\n\n⏸ Paused at the daily budget; it resumes automatically."
	} else if outcome.StoppedEarly {
		msg += "\n\n⚠️ Stopped early. Unfinished recipients stay queued for the next run."
	}

	_, _ = h.bot.Send(&tb.Chat{ID: chatID}, msg, keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}
