package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// The wholesaler's own buttons must stay reachable by a non-operator. The buyer
// is resolved from the chat id inside the handler, so no payload needs to carry
// an identity and there is nothing for a forwarding attacker to gain.
func TestBuyerCallbacksStayOpen(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}, buyers: &BuyerHandler{}}

	for _, data := range []string{
		"b:menu", "b:offers", "b:details", "b:settings", "b:stop", "b:stop:yes", "b:resume",
		"b:tg:on", "b:tg:off", "b:sms:on", "b:sms:off",
	} {
		route, ok := h.routeFor(data)
		if !ok {
			t.Errorf("%q: expected a route", data)
			continue
		}
		if route.admin {
			t.Errorf("%q: wholesaler payload must not be admin-gated", data)
		}
	}
}

func TestBuyerCallbacksWithoutHandlerHaveNoRoute(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}
	if _, ok := h.routeFor("b:menu"); ok {
		t.Error("a b: payload must not route before the buyer handler is attached")
	}
}

// The channel composer is operator-only. Every payload it constructs goes
// through the single callback handler, so each one has to be gated here even
// though the /channel command is behind GuardAdmin.
func TestChannelCallbacksRequireAdmin(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}

	const id = "123e4567-e89b-12d3-a456-426614174000"
	for _, data := range []string{
		"chn:list", "chn:cancel", "chn:done", "chn:back", "chn:post",
		"chn:i:" + id, "chn:t:" + id,
	} {
		route, ok := h.routeFor(data)
		if !ok {
			t.Errorf("%q: expected a route", data)
			continue
		}
		if !route.admin {
			t.Errorf("%q: channel payload must be admin-gated", data)
		}
	}
}

func TestChannelPayloadsFitTelegramLimit(t *testing.T) {
	const id = "123e4567-e89b-12d3-a456-426614174000"
	for _, data := range []string{
		"chn:list", "chn:cancel", "chn:done", "chn:back", "chn:post",
		"chn:i:" + id, "chn:t:" + id,
	} {
		if len(data) > 64 {
			t.Errorf("callback payload %q is %d bytes, Telegram allows 64", data, len(data))
		}
	}
}

func TestRenderChannelBodyListsPricesAndSupplier(t *testing.T) {
	body := renderChannelBody([]services.Offer{
		{Name: "Paracetamol 500mg", CompanyName: "Adulis Pharma", Price: 12.5, UnitsPerBox: 20},
		{Name: "Amoxicillin 250mg", CompanyName: "Adulis Pharma", BulkPrice: 100},
	})

	for _, want := range []string{"Adulis Pharma", "Paracetamol 500mg", "12.50 ETB", "20/box", "Amoxicillin 250mg", "bulk 100.00"} {
		if !strings.Contains(body, want) {
			t.Errorf("channel body is missing %q:\n%s", want, body)
		}
	}
}

func TestChannelSelectedIgnoresEmptySegments(t *testing.T) {
	got := channelSelected("a,,b, ,c")
	if len(got) != 3 || !got["a"] || !got["b"] || !got["c"] {
		t.Fatalf("channelSelected = %v", got)
	}
}
