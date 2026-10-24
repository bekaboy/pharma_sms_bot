package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestProductSearchLineIncludesCompanyContactAndPrice(t *testing.T) {
	p := services.MedicineListItem{
		ID:              "abcdef012345",
		Name:            "Paracetamol 500mg",
		CompanyName:     "Adulis Pharma",
		CompanyLocation: "Bole",
		CompanyPhone:    "+251911234567",
		Price:           12.5,
		StockQty:        300,
	}
	line := productSearchLine(p)
	for _, want := range []string{
		"Paracetamol 500mg", "Adulis Pharma", "Bole", "+251911234567",
		"12.50 ETB", "300 in stock", "abcdef012345",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("search line is missing %q:\n%s", want, line)
		}
	}
}

func TestProductSearchMarkupHasProductOrgAndPagingButtons(t *testing.T) {
	page := services.NewPage([]services.MedicineListItem{{
		ID:          "abcdef012345",
		CompanyID:   "fedcba543210",
		Name:        "Paracetamol 500mg",
		CompanyName: "Adulis Pharma",
	}}, 20, 8, 8)

	markup := productSearchMarkup(page, true)
	want := map[string]bool{
		"prde:abcdef012345:menu": false,
		"org:fedcba543210:view":  false,
		"ps:0":                   false,
		"ps:16":                  false,
		dashProductSearch:        false,
		dashHome:                 false,
	}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if _, ok := want[button.Data]; ok {
				want[button.Data] = true
			}
		}
	}
	for data, present := range want {
		if !present {
			t.Errorf("search results are missing a button for %q", data)
		}
	}
}

func TestProductSearchMarkupOmitsPagingForCommandSearch(t *testing.T) {
	page := services.NewPage([]services.MedicineListItem{{
		ID:          "abcdef012345",
		CompanyID:   "fedcba543210",
		Name:        "Paracetamol 500mg",
		CompanyName: "Adulis Pharma",
	}}, 20, 0, 8)

	markup := productSearchMarkup(page, false)
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if strings.HasPrefix(button.Data, "ps:") {
				t.Errorf("command search has paging button %q without FSM state", button.Data)
			}
		}
	}
}
