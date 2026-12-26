package document

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"

	"household/internal/finance"
	"household/internal/value"
)

func TestMetadataRejectsIncompatibleAndInexactFields(t *testing.T) {
	for _, tc := range []struct {
		name, kind, fields string
		valid              bool
	}{
		{"exact invoice", "invoice", `{"total_minor":1299,"currency":"EUR","issued_on":"2026-11-01"}`, true},
		{"fractional cents", "invoice", `{"total_minor":12.99}`, false}, {"negative total", "invoice", `{"total_minor":-1}`, false},
		{"wrong type field", "manual", `{"total_minor":1299}`, false}, {"unknown field", "invoice", `{"sql":"x"}`, false},
		{"invalid date", "warranty", `{"purchased_on":"2026-02-30"}`, false}, {"bounded days", "contract", `{"notice_days":3661}`, false},
		{"zero exact amount", "invoice", `{"total_minor":0}`, true}, {"foreign currency", "invoice", `{"currency":"USD"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.fields), &fields); err != nil {
				t.Fatal(err)
			}
			err := (Metadata{Title: "Actual contract", Type: tc.kind, Fields: fields}).Validate()
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
}

// PostgreSQL text rejects NUL and invalid UTF-8 (SQLSTATE 22021) and jsonb
// rejects \u0000 (22P05). The validators refuse both before any query runs.
func TestValidatorsRejectTextPostgreSQLCannotStore(t *testing.T) {
	invoice := func(raw string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"reference": json.RawMessage(raw)}
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"metadata title with NUL", Metadata{Title: "Rech\x00nung", Type: "other"}.Validate()},
		{"metadata title with invalid UTF-8", Metadata{Title: "Rech\xffnung", Type: "other"}.Validate()},
		{"metadata category with NUL", Metadata{Title: "Rechnung", Category: "a\x00", Type: "other"}.Validate()},
		{"metadata issuer with invalid UTF-8", Metadata{Title: "Rechnung", Issuer: "\xc3", Type: "other"}.Validate()},
		{"metadata notes with NUL", Metadata{Title: "Rechnung", Notes: "\x00", Type: "other"}.Validate()},
		{"field text with an escaped NUL", Metadata{Title: "Rechnung", Type: "other", Fields: invoice(`"a\u0000b"`)}.Validate()},
		{"field text with raw invalid UTF-8", Metadata{Title: "Rechnung", Type: "other", Fields: invoice("\"a\xffb\"")}.Validate()},
		{"filter search with NUL", Filters{Search: "\x00"}.Validate()},
		{"filter search with invalid UTF-8", Filters{Search: "\xff\x00x"}.Validate()},
		{"filter issuer with NUL", Filters{Issuer: "a\x00"}.Validate()},
		{"filter category with invalid UTF-8", Filters{Category: "\xe2\x82"}.Validate()},
		{"filter cursor with NUL", Filters{Cursor: "\x00"}.Validate()},
		{"rule name with NUL", Rule{Name: "R\x00", Contains: "Strom", Type: "invoice"}.Validate()},
		{"rule condition with invalid UTF-8", Rule{Name: "Regel", Contains: "St\xffrom", Type: "invoice"}.Validate()},
		{"rule issuer with NUL", Rule{Name: "Regel", Contains: "Strom", Type: "invoice", Issuer: "\x00"}.Validate()},
		{"rule category with invalid UTF-8", Rule{Name: "Regel", Contains: "Strom", Type: "invoice", Category: "\xff"}.Validate()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatal("text PostgreSQL cannot store was accepted")
			}
		})
	}
	if err := (Metadata{Title: "Größe – Prüfung", Issuer: "Café Ž", Type: "other", Fields: invoice(`"Ünïcode ✓"`)}).Validate(); err != nil {
		t.Fatalf("valid Unicode rejected: %v", err)
	}
}

// Document amounts and dates stay within the limits the finance module uses
// (finance.MinorLimit and civil dates 1900-2200), and the currency stays EUR.
func TestMetadataBoundsMatchFinance(t *testing.T) {
	if maxTotalMinor != finance.MinorLimit {
		t.Fatalf("document amount limit %d differs from finance.MinorLimit %d", maxTotalMinor, finance.MinorLimit)
	}
	for _, tc := range []struct {
		name, kind, fields string
		valid              bool
	}{
		{"largest finance amount", "invoice", `{"total_minor":1000000000000,"currency":"EUR"}`, true},
		{"amount above the finance limit", "invoice", `{"total_minor":1000000000001,"currency":"EUR"}`, false},
		{"amount far above the finance limit", "invoice", `{"total_minor":9000000000000000}`, false},
		{"amount without currency stays optional", "invoice", `{"total_minor":1299}`, true},
		{"first supported date", "invoice", `{"issued_on":"1900-01-01"}`, true},
		{"last supported date", "warranty", `{"purchased_on":"2200-12-31"}`, true},
		{"date before 1900", "identity", `{"issued_on":"1899-12-31"}`, false},
		{"date after 2200", "contract", `{"starts_on":"2201-01-01"}`, false},
		{"year one", "invoice", `{"issued_on":"0001-01-01"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.fields), &fields); err != nil {
				t.Fatal(err)
			}
			err := (Metadata{Title: "Bounded invoice", Type: tc.kind, Fields: fields}).Validate()
			if (err == nil) != tc.valid {
				t.Fatalf("Validate() = %v, want valid %t", err, tc.valid)
			}
		})
	}
	// A due-date filter only selects documents; it accepts every date
	// PostgreSQL can compare, as saved views from before the finance range
	// hold them.
	for _, tc := range []struct {
		name, due string
		valid     bool
	}{
		{"supported deadline filter", "2200-12-31", true}, {"deadline filter after 2200", "2201-01-01", true},
		{"deadline filter year one", "0001-01-01", true}, {"last deadline filter date", "9999-12-31", true},
		{"deadline filter year zero, which PostgreSQL refuses", "0000-01-01", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := (Filters{DueBefore: tc.due}).Validate(); (err == nil) != tc.valid {
				t.Fatalf("Validate() = %v, want valid %t", err, tc.valid)
			}
		})
	}
}

// An edit keeps a total or date saved before documents took the finance
// limits, but only unchanged, under the same key, and within the rule it was
// saved under.
func TestMetadataKeepsStoredValuesFromEarlierLimits(t *testing.T) {
	stored := map[string]json.RawMessage{"total_minor": json.RawMessage(`5000000000000`), "issued_on": json.RawMessage(`"1850-06-01"`), "starts_on": json.RawMessage(`"2300-01-01"`)}
	for _, tc := range []struct {
		name, kind, stored, fields string
		valid                      bool
	}{
		{"kept total above the finance limit", "invoice", "", `{"total_minor":5000000000000,"currency":"EUR"}`, true},
		{"kept date before 1900", "invoice", "", `{"issued_on":"1850-06-01"}`, true},
		{"kept date after 2200", "contract", "", `{"starts_on":"2300-01-01"}`, true},
		{"kept values with a changed type", "identity", "", `{"issued_on":"1850-06-01"}`, true},
		{"changed total above the finance limit", "invoice", "", `{"total_minor":5000000000001}`, false},
		{"changed date before 1900", "invoice", "", `{"issued_on":"1850-06-02"}`, false},
		{"stored date under another key", "warranty", "", `{"purchased_on":"1850-06-01"}`, false},
		{"kept total above the earlier limit", "invoice", `{"total_minor":9000000000000001}`, `{"total_minor":9000000000000001}`, false},
		{"kept date that never parsed", "invoice", `{"issued_on":"2026-13-01"}`, `{"issued_on":"2026-13-01"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.fields), &fields); err != nil {
				t.Fatal(err)
			}
			previous := stored
			if tc.stored != "" {
				if err := json.Unmarshal([]byte(tc.stored), &previous); err != nil {
					t.Fatal(err)
				}
			}
			m := Metadata{Title: "Earlier invoice", Type: tc.kind, Fields: fields}
			if err := m.ValidateKeeping(previous); (err == nil) != tc.valid {
				t.Fatalf("ValidateKeeping() = %v, want valid %t", err, tc.valid)
			}
			if tc.valid && m.Validate() == nil {
				t.Fatal("Validate() accepted a value outside the finance limits without a stored one")
			}
		})
	}
}

func TestRuleChangesProtectManualFactsAndUseLiteralMatching(t *testing.T) {
	rule := Rule{Name: "Power invoice", Contains: "Strom [2026]", Type: "invoice", Issuer: "Proposed supplier", Category: "Utilities", Enabled: true}
	out := RuleChanges(rule, "STROM [2026] bill", []string{"issuer", "document_type"})
	if len(out) != 1 || out["category"] != "Utilities" {
		t.Fatal(out)
	}
	if len(RuleChanges(rule, "Strom 2026 bill", nil)) != 0 {
		t.Fatal("rule interpreted as expression")
	}
	rule.Enabled = false
	if len(RuleChanges(rule, "Strom [2026]", nil)) != 0 {
		t.Fatal("disabled rule applied")
	}
}

func TestFiltersAndPagesRejectUnboundedOrAmbiguousInput(t *testing.T) {
	for _, tc := range []struct {
		name    string
		filters Filters
	}{
		{"unknown type", Filters{Type: "secret"}}, {"invalid date", Filters{DueBefore: "2026-13-01"}}, {"too long", Filters{Search: strings.Repeat("ä", value.SearchLimit+1)}},
		{"NUL", Filters{Search: "a\x00b"}}, {"invalid UTF-8", Filters{Search: "\xff"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.filters.Validate() == nil {
				t.Fatal("invalid filter accepted")
			}
		})
	}
	// A saved view takes the same search as the library, counted in characters.
	if err := (Filters{Search: strings.Repeat("ä", value.SearchLimit)}).Validate(); err != nil {
		t.Fatal("a search the library accepts was rejected", err)
	}
	if ValidatePages(nil) == nil || ValidatePages(make([]Page, 101)) == nil {
		t.Fatal("unbounded page selection")
	}
	if ValidatePages([]Page{{VersionID: strings.Repeat("a", 36), PageNumber: 0}}) == nil {
		t.Fatal("zero page accepted")
	}
}

func TestImagePDFProducesPortablePageAndRejectsCorruptInput(t *testing.T) {
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 12, 9))); err != nil {
		t.Fatal(err)
	}
	pdf, err := imagePDF(original.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"%PDF-1.4", "/MediaBox [0 0 12 9]", "/DCTDecode", "xref", "%%EOF"} {
		if !bytes.Contains(pdf, []byte(part)) {
			t.Fatal("missing PDF structure", part)
		}
	}
	if _, err = imagePDF([]byte("corrupt")); err == nil {
		t.Fatal("corrupt source accepted")
	}
}
