package handlers

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Sending hours and the weekly cap, from the operator's side.
//
// Both settings existed in the database from migration 012 and neither was
// reachable: quiet hours were not enforced at all, and the cap was enforced at
// staging time with no way for an operator to see or change it. Now that the
// sender obeys quiet hours, an operator who is told "this campaign resumes at
// 09:00" has to be able to see and set that window, or the message is a
// mystery.

// handleHours shows or changes an organisation's sending window and weekly cap.
//
//	/hours                        every organisation, with its window
//	/hours <org>                  one organisation in detail
//	/hours <org> 9-21             send only between 09:00 and 21:00
//	/hours <org> off              no quiet hours
//	/hours <org> cap 3            cap each contact at 3 campaigns a week
//	/hours <org> cap off          remove the cap
func (h *AdminHandler) handleHours(c tb.Context) error {
	a := args(c)
	ctx := context.Background()

	if len(a) == 0 {
		return h.listHours(ctx, c)
	}

	company, err := h.supabase.ResolveCompany(ctx, a[0])
	if err != nil {
		return c.Send(fmt.Sprintf("❓ No organisation matches %q. /hours lists them.", a[0]))
	}

	policy, err := h.supabase.LoadSendPolicy(ctx, company.ID)
	if err != nil {
		return c.Send("❌ Could not read the sending policy: " + err.Error())
	}

	if len(a) == 1 {
		return c.Send(h.describeHours(company, policy), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
	}

	rest := a[1]
	switch {
	case strings.EqualFold(rest, "cap"):
		if len(a) < 3 {
			return c.Send("Usage: /hours <org> cap <number|off>")
		}
		return h.setHoursCap(ctx, c, company, policy, a[2])

	case strings.EqualFold(rest, "off"):
		policy.QuietStart, policy.QuietEnd = 0, 0

	default:
		start, end, ok := parseWindow(rest)
		if !ok {
			return c.Send("❓ Give the hours as `9-21`, or `off` for no quiet hours.")
		}
		if end <= start {
			// A window that wraps midnight cannot be expressed as two hours,
			// and guessing would either send all night or never send at all.
			return c.Send(fmt.Sprintf(
				"❓ `%d-%d` is not a window I can read.\n\n"+
					"Give the start before the end, for example `9-21` "+
					"(nothing before 09:00 or after 21:00).", start, end))
		}
		policy.QuietStart, policy.QuietEnd = start, end
	}

	if err := h.supabase.SetSendPolicy(ctx, policy); err != nil {
		return c.Send("❌ Could not save: " + err.Error())
	}
	return c.Send("✅ Saved.\n\n"+h.describeHours(company, policy), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

func (h *AdminHandler) setHoursCap(ctx context.Context, c tb.Context, company *services.Company, policy *services.SendPolicy, arg string) error {
	if strings.EqualFold(arg, "off") || arg == "0" {
		policy.MaxPerWeek = 0
	} else {
		n, err := strconv.Atoi(arg)
		if err != nil || n < 0 {
			return c.Send("❓ Give the cap as a number, or `off`.")
		}
		policy.MaxPerWeek = n
	}

	if err := h.supabase.SetSendPolicy(ctx, policy); err != nil {
		return c.Send("❌ Could not save: " + err.Error())
	}
	return c.Send("✅ Saved.\n\n"+h.describeHours(company, policy), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

func (h *AdminHandler) listHours(ctx context.Context, c tb.Context) error {
	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return c.Send("❌ Could not load organisations.")
	}
	if len(companies) == 0 {
		return c.Send("No organisations yet.", keyboards.RemoveKeyboard())
	}

	var sb strings.Builder
	sb.WriteString("🕘 *Sending hours*\n\n")
	for _, company := range companies {
		policy, err := h.supabase.LoadSendPolicy(ctx, company.ID)
		if err != nil {
			fmt.Fprintf(&sb, "• *%s* — could not read the policy\n", escapeMD(company.Name))
			continue
		}
		fmt.Fprintf(&sb, "• *%s* (`%s`) — %s\n",
			escapeMD(company.Name), services.ShortID(company.ID), windowLabel(policy))
	}
	sb.WriteString("\n`/hours <org> 9-21` sets a window · `/hours <org> off` clears it\n" +
		"`/hours <org> cap 3` caps each contact at 3 campaigns a week\n\n" +
		"Campaigns dispatched outside the window are parked and resume when it opens.")
	return c.Send(sb.String(), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

func (h *AdminHandler) describeHours(company *services.Company, policy *services.SendPolicy) string {
	lines := []string{
		fmt.Sprintf("🕘 *Sending hours for %s*\n", escapeMD(company.Name)),
		"Window: " + windowLabel(policy),
		"Weekly cap per contact: " + capLabel(policy),
		fmt.Sprintf("Timezone: `%s`", policy.Timezone),
	}
	if policy.QuietStart == 0 && policy.QuietEnd == 0 {
		lines = append(lines, "", "_Nothing is held back: campaigns send whenever they are dispatched._")
	} else {
		lines = append(lines, "",
			fmt.Sprintf("_Nothing is sent before %02d:00 or from %02d:00 %s._",
				policy.QuietStart, policy.QuietEnd, policy.Timezone),
			"_A campaign dispatched outside the window is parked and resumes when it opens._")
	}
	return strings.Join(lines, "\n")
}

// windowLabel describes the policy the way the sender enforces it.
//
// WithinQuietHours treats an end that is not after the start as "no window", so
// 0-24 (the value migration 012 put on every existing organisation) and 21-9
// both mean nothing is held back. Printing "00:00-24:00" for the first would be
// technically true and read as a window the operator does not have.
func windowLabel(policy *services.SendPolicy) string {
	if policy.QuietEnd <= policy.QuietStart {
		return "no quiet hours"
	}
	if policy.QuietStart == 0 && policy.QuietEnd >= 24 {
		// Every hour is inside the window, so nothing is held back. Saying so
		// is clearer than "00:00-24:00", which reads like a window the
		// operator has to work around.
		return "no quiet hours"
	}
	return fmt.Sprintf("%02d:00–%02d:00", policy.QuietStart, policy.QuietEnd)
}

func capLabel(policy *services.SendPolicy) string {
	if policy.MaxPerWeek <= 0 {
		return "none"
	}
	return fmt.Sprintf("%d campaign(s) a week", policy.MaxPerWeek)
}

// parseWindow reads "9-21", "09:00-21:00" or "9 21" as opening and closing hours.
//
// The separator is required rather than inferred: accepting "-5-9" as 5-9 would
// silently set a window the operator never asked for, starting four hours before
// they meant.
func parseWindow(s string) (int, int, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !strings.ContainsRune(s, '-') {
		s = strings.ReplaceAll(s, " ", "-")
	}
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return 0, 0, false
	}
	start, ok := parseHour(parts[0])
	if !ok {
		return 0, 0, false
	}
	end, ok := parseHour(parts[1])
	if !ok {
		return 0, 0, false
	}
	return start, end, true
}

func parseHour(s string) (int, bool) {
	// "09:00" and "0900" both mean nine o'clock.
	if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	if n > 24 && n%100 == 0 {
		n /= 100
	}
	if n < 0 || n > 24 {
		return 0, false
	}
	return n, true
}
