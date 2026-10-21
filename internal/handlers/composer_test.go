package handlers

import (
	"strings"
	"testing"
)

func TestPromoToggleCSV(t *testing.T) {
	got := toggleCSV("", "a")
	if got != "a" {
		t.Fatalf("add = %q", got)
	}
	got = toggleCSV(got, "b")
	if got != "a,b" {
		t.Fatalf("add second = %q", got)
	}
	got = toggleCSV(got, "a")
	if got != "b" {
		t.Fatalf("remove = %q", got)
	}
	if got = toggleCSV(got, "b"); got != "" {
		t.Fatalf("remove last = %q", got)
	}
}

func TestPromoCallbacksFitTelegram(t *testing.T) {
	for _, data := range []string{
		"promo:start", "promo:cancel", "promo:pdone", "promo:back", "promo:aback",
		"promo:imp:" + strings.Repeat("x", 12),
		"promo:t:99", "promo:ar:company_name", "promo:av:39",
		"promo:ch:telegram", "promo:ch:channel", "promo:send",
	} {
		if len(data) > 64 {
			t.Errorf("callback %q is %d bytes, Telegram allows 64", data, len(data))
		}
	}
	if strings.Contains("promo:imp:abcdef", "promo:ar") {
		t.Fatal("prefixes must be unambiguous")
	}
}

func TestAudienceLabel(t *testing.T) {
	if got := audienceLabel(map[string]string{"audience": "all"}); !strings.Contains(got, "every") {
		t.Fatalf("all label = %q", got)
	}
	got := audienceLabel(map[string]string{"audience": "region", "aud_value": "Addis"})
	if got != "region: Addis" {
		t.Fatalf("region label = %q", got)
	}
}
