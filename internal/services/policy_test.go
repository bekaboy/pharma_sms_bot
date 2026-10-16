package services

import (
	"testing"
	"time"
)

func TestNormaliseChannel(t *testing.T) {
	cases := map[string]string{
		"":         ChannelSMS,
		"sms":      ChannelSMS,
		"SMS":      ChannelSMS,
		"text":     ChannelSMS,
		"telegram": ChannelTelegram,
		"DM":       ChannelTelegram,
		"both":     ChannelBoth,
		" all ":    ChannelBoth,
	}
	for in, want := range cases {
		got, err := NormaliseChannel(in)
		if err != nil {
			t.Errorf("NormaliseChannel(%q) errored: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormaliseChannel(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := NormaliseChannel("carrier-pigeon"); err == nil {
		t.Error("an unknown channel should be rejected")
	}
}

// "Both" means each person is reached once, on the better channel. Texting
// someone who is on Telegram and then messaging them again on Telegram is
// duplicate contact: it burns the allowance and teaches people to ignore you.
func TestChannelForRecipientDeduplicates(t *testing.T) {
	if got := ChannelForRecipient(ChannelBoth, true); got != ChannelTelegram {
		t.Errorf("a contact reachable on Telegram should be messaged there, got %q", got)
	}
	// Someone who has not linked Telegram still has to be reached.
	if got := ChannelForRecipient(ChannelBoth, false); got != ChannelSMS {
		t.Errorf("a contact with no Telegram link must fall back to SMS, got %q", got)
	}
	if got := ChannelForRecipient(ChannelSMS, true); got != ChannelSMS {
		t.Errorf("an sms-only campaign must stay on SMS, got %q", got)
	}
	if got := ChannelForRecipient(ChannelTelegram, false); got != ChannelTelegram {
		t.Errorf("a telegram campaign must stay on Telegram, got %q", got)
	}
}

func TestSendPolicyQuietHours(t *testing.T) {
	policy := &SendPolicy{Timezone: "UTC", QuietStart: 9, QuietEnd: 21}

	inside := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	outside := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)
	startEdge := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	endEdge := time.Date(2026, 3, 1, 21, 0, 0, 0, time.UTC)
	lastAllowed := time.Date(2026, 3, 1, 20, 59, 0, 0, time.UTC)

	if ok, _ := policy.WithinQuietHours(inside); !ok {
		t.Error("10:00 should be inside a 09-21 window")
	}
	if ok, _ := policy.WithinQuietHours(startEdge); !ok {
		t.Error("the start hour is the first allowed moment")
	}
	if ok, _ := policy.WithinQuietHours(lastAllowed); !ok {
		t.Error("the last minute before the end hour is still allowed")
	}
	// The end hour is the first disallowed moment: a 09-21 window is nine
	// hours of it, not twelve.
	if ok, _ := policy.WithinQuietHours(endEdge); ok {
		t.Error("the end hour is the first disallowed moment")
	}
	if ok, _ := policy.WithinQuietHours(outside); ok {
		t.Error("03:00 should be outside a 09-21 window")
	}
}

// A message at three in the morning reaches someone who is asleep, sees an
// unrecognised number, and does not answer. That one message does more damage
// than the campaign achieves.
func TestSendPolicyNoQuietHoursByDefault(t *testing.T) {
	policy := DefaultSendPolicy("x")
	if ok, _ := policy.WithinQuietHours(time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)); !ok {
		t.Error("an unset policy must not silently stop sends")
	}
	if _, active := policy.QuietWindow(time.Now()); active {
		t.Error("an unset policy has no quiet window")
	}
}

// An end hour that is not after the start cannot express a window without
// ambiguity, and guessing would block every send.
func TestSendPolicyRejectsAmbiguousWindow(t *testing.T) {
	policy := &SendPolicy{Timezone: "UTC", QuietStart: 21, QuietEnd: 9}
	if ok, _ := policy.WithinQuietHours(time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)); !ok {
		t.Error("a wrapping window must be treated as no quiet hours, not as a total block")
	}
}

func TestSendPolicyQuietWindowResumes(t *testing.T) {
	policy := &SendPolicy{Timezone: "UTC", QuietStart: 9, QuietEnd: 21}

	// Before the window: it opens later today.
	early := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)
	resume, active := policy.QuietWindow(early)
	if !active || resume.IsZero() {
		t.Fatal("expected a resume time before the window opens")
	}
	if resume.Hour() != 9 || resume.Day() != 1 {
		t.Errorf("resume = %v, want 09:00 the same day", resume)
	}

	// After the window: it opens tomorrow.
	late := time.Date(2026, 3, 1, 23, 0, 0, 0, time.UTC)
	resume, active = policy.QuietWindow(late)
	if !active || resume.IsZero() {
		t.Fatal("expected a resume time after the window closes")
	}
	if resume.Day() != 2 {
		t.Errorf("resume = %v, want the next day", resume)
	}
}

func TestSendPolicyLocalHourUsesTimezone(t *testing.T) {
	// 22:00 UTC is 01:00 the next day in Addis Ababa (UTC+3), so an operator
	// quiet window of 09-21 local must be evaluated against the local hour, not
	// the server's.
	policy := &SendPolicy{Timezone: "Africa/Addis_Ababa", QuietStart: 9, QuietEnd: 21}
	at := time.Date(2026, 3, 1, 22, 0, 0, 0, time.UTC) // 01:00 local

	hour, err := policy.LocalHour(at)
	if err != nil {
		t.Fatal(err)
	}
	if hour != 1 {
		t.Errorf("local hour = %d, want 1", hour)
	}
	if ok, _ := policy.WithinQuietHours(at); ok {
		t.Error("01:00 local should be outside a 09-21 local window")
	}
}

// An unknown timezone must not stop sends: being an hour out is a much smaller
// problem than a campaign that never runs. The fallback is UTC, so the invariant
// is that an unparseable zone behaves exactly like an explicit UTC policy.
//
// The instant is fixed deliberately. An earlier version of this test passed
// time.Now(), which made it pass or fail depending on the hour the suite ran:
// within a 09-21 window the fallback was "blocked", so it agreed by accident,
// and outside that window it failed even though sending correctly proceeded.
func TestSendPolicyUnknownTimezoneDoesNotBlock(t *testing.T) {
	unknown := &SendPolicy{Timezone: "Not/AZone", QuietStart: 9, QuietEnd: 21}
	explicitUTC := &SendPolicy{Timezone: "UTC", QuietStart: 9, QuietEnd: 21}

	for _, hour := range []int{0, 7, 9, 15, 21, 23} {
		at := time.Date(2026, 3, 1, hour, 30, 0, 0, time.UTC)

		got, gotErr := unknown.WithinQuietHours(at)
		want, wantErr := explicitUTC.WithinQuietHours(at)
		if got != want || (gotErr == nil) != (wantErr == nil) {
			t.Errorf("%02d:00 UTC: unknown zone gave (%v, %v), want the UTC policy's (%v, %v)",
				hour, got, gotErr, want, wantErr)
		}
	}

	// And the window still applies: an unknown zone must not disable quiet
	// hours entirely, which is the failure mode "fail open" invites.
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if within, _ := unknown.WithinQuietHours(at); !within {
		t.Error("12:00 should be inside a 09-21 quiet window")
	}
}

func TestStagedRecipientsSuppressionTotals(t *testing.T) {
	s := StagedRecipients{
		Eligible:   []CampaignMessage{{PhoneNumber: "+1"}},
		Suppressed: []Suppression{{Reason: "a", Count: 2}, {Reason: "b", Count: 3}},
	}
	if got := s.TotalSuppressed(); got != 5 {
		t.Errorf("TotalSuppressed() = %d, want 5", got)
	}
}
