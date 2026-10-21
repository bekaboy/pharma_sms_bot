package services

import (
	"context"
	"fmt"
	"strings"
)

// Composer read models. The admin flow picks an importer, then products, then
// an audience; these queries are the only place that filtering happens, so the
// preview and the queued campaign cannot disagree.

// DistinctBuyerValues returns the values of one audience field for an
// organisation. The field is allowlisted because it is interpolated into SQL.
func (c *SupabaseClient) DistinctBuyerValues(ctx context.Context, companyID, field string) ([]string, error) {
	var column string
	switch field {
	case "region":
		column = "region"
	case "tier":
		column = "tier"
	case "company_name":
		column = "company_name"
	default:
		return nil, fmt.Errorf("unknown audience field %q", field)
	}

	rows, err := c.pool.Query(ctx, `
		SELECT DISTINCT `+column+`
		  FROM buyers
		 WHERE company_id = $1 AND opt_in = true
		   AND `+column+` IS NOT NULL AND btrim(`+column+`) <> ''
		 ORDER BY `+column+`
		 LIMIT 40
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	values := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

// AudienceFilter converts the composer's stored choice into the map
// ListBuyers understands.
func AudienceFilter(kind, value string) map[string]string {
	switch kind {
	case "region", "tier", "company_name":
		return map[string]string{kind: strings.TrimSpace(value)}
	default:
		return map[string]string{}
	}
}

// EnsurePromotionTemplate returns the default cross-organisation template,
// creating it on first use. Storing it keeps the campaign's template_id valid
// and lets an operator edit the wording later.
func (c *SupabaseClient) EnsurePromotionTemplate(ctx context.Context) (*Template, error) {
	tmpl, err := c.GetTemplate(ctx, "promotion")
	if err != nil {
		return nil, err
	}
	if tmpl != nil {
		return tmpl, nil
	}
	if err := c.UpsertTemplate(ctx, "promotion", PromotionTemplateContent, 0); err != nil {
		return nil, err
	}
	return c.GetTemplate(ctx, "promotion")
}

// PromotionTemplateContent is the built-in wording for a mixed-product promo.
const PromotionTemplateContent = `{{company_name}} — available now
{{#each medicines}}
• {{name}}{{#if strength}} {{strength}}{{/if}} — {{price}} ETB
{{/each}}
Reply STOP to opt out.`

// MedicinesByIDs loads the products a composer selection points at, across
// importers. The ids are validated against approved status by the caller.
func (c *SupabaseClient) MedicinesByIDs(ctx context.Context, ids []string) ([]Medicine, error) {
	if len(ids) == 0 {
		return []Medicine{}, nil
	}
	rows, err := c.pool.Query(ctx, `
		SELECT`+medicineColumns+`
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id
		 WHERE m.id::text = ANY($1::text[])
		 ORDER BY m.name
	`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items, err := collectMedicines(rows)
	if err != nil {
		return nil, err
	}
	out := make([]Medicine, 0, len(items))
	for _, it := range items {
		out = append(out, Medicine{
			ID: it.ID, CompanyID: it.CompanyID, Name: it.Name, Category: it.Category,
			Unit: it.Unit, Price: it.Price, StockQty: it.StockQty,
			Brand: it.Brand, GenericName: it.GenericName, Strength: it.Strength,
			DosageForm: it.DosageForm, Manufacturer: it.Manufacturer,
			PackSize: it.PackSize, RxRequired: it.RxRequired,
			ProductType: it.ProductType, EquipmentName: it.EquipmentName,
			EquipmentInfo: it.EquipmentInfo, OriginCountry: it.OriginCountry,
			BulkPrice: it.BulkPrice, BulkMinQty: it.BulkMinQty,
			UnitsPerBox: it.UnitsPerBox, BoxesPerCarton: it.BoxesPerCarton,
		})
	}
	return out, nil
}
