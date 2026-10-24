package handlers

import (
	"context"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	tb "gopkg.in/telebot.v4"
)

func (h *AdminHandler) startProductSearch(c tb.Context) error {
	if err := h.fsm.SetState(context.Background(), c.Sender().ID, fsm.StateProductSearch, nil, 0); err != nil {
		return c.Send("❌ Could not start the search.")
	}
	return c.Send("🔍 *Product search*\n\nSend a product name, brand, generic name, manufacturer or equipment name.",
		adminPromptKeyboard(""), tb.ModeMarkdown)
}

func (h *AdminHandler) HandleProductSearchText(c tb.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return c.Send("Send a product name, brand, generic name, manufacturer or equipment name.",
			adminPromptKeyboard(""), tb.ModeMarkdown)
	}
	h.fsm.ClearState(context.Background(), c.Sender().ID)
	return h.searchProducts(c, text)
}
