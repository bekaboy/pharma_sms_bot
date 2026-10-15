package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// handleProductCallback dispatches the catalogue inline buttons.
//
// The payload carries the whole view state (organisation, filter, offset) rather
// than a reference to server-side state, so a restart mid-browse loses nothing
// and a stale keyboard cannot act on a view another operator is looking at.
func (h *AdminHandler) handleProductCallback(c tb.Context, data string) error {
	ctx := context.Background()

	switch {
	case strings.HasPrefix(data, cbProductList+":"):
		spec, ok := decodeProductList(data)
		if !ok {
			return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderProductList(c, spec)

	case strings.HasPrefix(data, "proddup:"):
		direction := strings.TrimPrefix(data, "proddup:")
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		offset := 0
		if direction == "next" {
			offset = callbackPageSize
		}
		page, err := h.supabase.FindProducts(ctx, services.ProductQuery{
			MissingImageOnly: true,
			Offset:           offset,
			Limit:            callbackPageSize,
		})
		if err != nil || page.Empty() {
			return c.Send("No more products in the worklist.")
		}

		var sb strings.Builder
		fmt.Fprintf(&sb, "🖼 *Products still missing a photo* — %s\n\n", page.Range())
		for _, p := range page.Items {
			fmt.Fprintf(&sb, "*%s*\n   %s\n   `%s`\n\n",
				productLabel(p), p.CompanyName, services.ShortID(p.ID))
		}
		markup := &tb.ReplyMarkup{}
		if page.HasPrev() || page.HasNext() {
			var nav []tb.Btn
			if page.HasPrev() {
				nav = append(nav, tb.Btn{Text: "◀️", Data: "proddup:prev"})
			}
			if page.HasNext() {
				nav = append(nav, tb.Btn{Text: "▶️", Data: "proddup:next"})
			}
			markup.Inline(markup.Row(nav...))
		}
		return SendChunked(c, sb.String(), markup)

	case strings.HasPrefix(data, cbProductItem+":"):
		return h.handleProductItemCallback(c, data, ctx)

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

func (h *AdminHandler) handleProductItemCallback(c tb.Context, data string, ctx context.Context) error {
	parts := strings.Split(data, ":")
	if len(parts) != 3 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}
	short, action := parts[1], parts[2]

	product, err := h.supabase.ProductByShortID(ctx, short)
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Product not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	ref := services.ShortID(product.ID)

	switch action {
	case "edit":
		if err := c.Respond(&tb.CallbackResponse{Text: "Editing " + product.Name}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("✏️ *Editing %s*\n\n"+
			"`/product %s set <field> <value>`\n\nFields: `%s`",
			productLabel(*product), ref, strings.Join(services.EditableProductFields(), "`, `")))

	case "img":
		if err := c.Respond(&tb.CallbackResponse{Text: "Photo for " + product.Name}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("🖼 *Photo — %s*\n\n"+
			"Attach the image to the next message, or send a file named after the "+
			"product. Uploads land with the media step; until then the product stays "+
			"in `/product dup`.", productLabel(*product)))

	case "del":
		// Two-step. A single stray tap must not destroy a catalogue row.
		if err := c.Respond(&tb.CallbackResponse{Text: "Confirm delete", ShowAlert: true}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("🗑 Delete *%s* from %s?\n\nSend `/product %s del` to confirm.",
			productLabel(*product), product.CompanyName, ref), tb.ModeMarkdown)

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}
