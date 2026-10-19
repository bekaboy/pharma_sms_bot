package handlers

import (
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// The label has to agree with the rule the sender applies, or the operator sets
// a window they think is active and their campaigns keep sending through it.
func TestWindowLabelMatchesWhatTheSenderEnforces(t *testing.T) {
	cases := []struct {
		start, end int
		want       string
	}{
		{0, 0, "no quiet hours"},
		{0, 24, "no quiet hours"},
		{21, 9, "no quiet hours"},
		{9, 21, "09:00–21:00"},
		{8, 20, "08:00–20:00"},
	}
	for _, c := range cases {
		policy := &services.SendPolicy{QuietStart: c.start, QuietEnd: c.end}
		if got := windowLabel(policy); got != c.want {
			t.Errorf("windowLabel(%d, %d) = %q, want %q", c.start, c.end, got, c.want)
		}
	}
}

func TestParseWindowAcceptsTheObviousSpellings(t *testing.T) {
	ok := []struct {
		in         string
		start, end int
	}{
		{"9-21", 9, 21},
		{"09:00-21:00", 9, 21},
		{"9 21", 9, 21},
		{"0900-2100", 9, 21},
		{"0-24", 0, 24},
	}
	for _, c := range ok {
		start, end, parsed := parseWindow(c.in)
		if !parsed || start != c.start || end != c.end {
			t.Errorf("parseWindow(%q) = %d, %d, %v; want %d, %d, true",
				c.in, start, end, parsed, c.start, c.end)
		}
	}

	bad := []string{"", "nine", "9", "9-21-3", "25-30", "-5-9", "9..21"}
	for _, in := range bad {
		if _, _, parsed := parseWindow(in); parsed {
			t.Errorf("parseWindow(%q) was accepted; it is not a window", in)
		}
	}
}
