package services

import (
	"encoding/csv"
	"strings"
	"testing"
)

// The template is the operator's only specification of the format. If a column
// here is not one the importer reads, the file downloads cleanly and is
// silently rejected on upload, which reads as the bot being broken.
// The two templates must stay distinguishable, because the whole safety of the
// import path rests on the header telling them apart. A column leaking from one
// into the other would make both files ambiguous.
// Only `name` may be REQUIRED in the notes, and it must match what the importer
// actually insists on.
func TestTemplateNotesNameTheRequiredColumn(t *testing.T) {
	var required []string
	for _, c := range ProductTemplateColumns {
		if strings.Contains(c.Note, "REQUIRED") {
			required = append(required, c.Name)
		}
	}
	if len(required) != 1 || required[0] != "name" {
		t.Errorf("product template marks %v as required, want exactly [name]", required)
	}

	required = nil
	for _, c := range ContactTemplateColumns {
		if strings.Contains(c.Note, "REQUIRED") {
			required = append(required, c.Name)
		}
	}
	if len(required) != 1 || required[0] != "phone_number" {
		t.Errorf("contact template marks %v as required, want exactly [phone_number]", required)
	}
}

// The example rows exist so the operator can upload the file unchanged as a
// smoke test. That only works if the examples actually satisfy the importer's
// per-row validation.
func TestProductTemplateExamplesParse(t *testing.T) {
	data, _, err := ProductTemplate(FormatCSV)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatalf("parse template: %v", err)
	}
	// Header plus examples only. A notes row under the header would be parsed
	// as data on upload and rejected, so the template must not have one.
	if len(rows) != 1+len(ProductTemplateExamples) {
		t.Fatalf("got %d rows, want header + %d examples and nothing else", len(rows), len(ProductTemplateExamples))
	}

	for i, row := range rows[1:] {
		if len(row) != len(ProductTemplateColumns) {
			t.Errorf("example row %d has %d cells, want %d", i+1, len(row), len(ProductTemplateColumns))
		}
		if row[0] == "" {
			t.Errorf("example row %d has no name, so the importer would reject it", i+1)
		}
	}
}

func TestTemplateFormatRejectsUnknown(t *testing.T) {
	if _, _, err := ProductTemplate(TemplateFormat("pdf")); err == nil {
		t.Error("an unsupported format must be rejected rather than producing an empty file")
	}
}
