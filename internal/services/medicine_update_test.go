package services

import "testing"

// UpdateMedicine previously interpolated caller-supplied map keys into the SQL
// string, so a user-influenced key (for example from a CSV column header or a
// callback payload) became an injection point. It must now be rejected.
func TestUpdateMedicineRejectsUnknownColumns(t *testing.T) {
	for _, key := range []string{
		"name = 'x', deleted_at",
		"1=1; DROP TABLE medicines; --",
		"id",
		"company_id",
		"created_at",
	} {
		if medicineWritableColumns[key] {
			t.Fatalf("column %q must not be writable", key)
		}
	}

	for _, key := range []string{"name", "category", "unit", "price", "stock_qty", "expiry_date", "notes"} {
		if !medicineWritableColumns[key] {
			t.Fatalf("column %q should be writable", key)
		}
	}
}
