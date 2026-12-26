// Package document defines bounded, deterministic document review contracts.
package document

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"household/internal/value"
)

var Types = []string{"other", "invoice", "warranty", "contract", "identity", "manual"}
var DeadlineKinds = []string{"return", "warranty", "expiry", "cancellation", "payment", "custom"}

// maxTotalMinor is the finance module's exact amount limit (finance.MinorLimit,
// pinned by a test), so a document total never exceeds what finance accepts.
const maxTotalMinor int64 = 1_000_000_000_000

// earlierMaxTotalMinor is the amount limit documents had before they took
// finance's; an edit may keep a stored total up to it (see ValidateKeeping).
const earlierMaxTotalMinor int64 = 9_000_000_000_000_000

// storableText reports whether PostgreSQL can store s as text: valid UTF-8
// without NUL. Other input would fail in the database (SQLSTATE 22021/22P05).
func storableText(values ...string) bool {
	for _, s := range values {
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return false
		}
	}
	return true
}

type Metadata struct {
	Title    string                     `json:"title"`
	Category string                     `json:"category"`
	Issuer   string                     `json:"issuer"`
	Notes    string                     `json:"notes"`
	Type     string                     `json:"document_type"`
	Fields   map[string]json.RawMessage `json:"fields"`
	Reviewed bool                       `json:"reviewed"`
}

// Validate checks the metadata of a new document: totals and dates stay
// within the finance limits.
func (m Metadata) Validate() error { return m.ValidateKeeping(nil) }

// ValidateKeeping checks an edit of a document against its stored fields. A
// total or date that keeps its stored value under the same key only has to
// meet the rule it was saved under, before documents took the finance limits
// (totals up to 9e15 minor units, any YYYY-MM-DD date), so such a document
// stays editable without changing that value. New and changed values meet
// the limits.
func (m Metadata) ValidateKeeping(stored map[string]json.RawMessage) error {
	if strings.TrimSpace(m.Title) == "" || utf8.RuneCountInString(m.Title) > 200 ||
		utf8.RuneCountInString(m.Category) > 200 || utf8.RuneCountInString(m.Issuer) > 200 ||
		utf8.RuneCountInString(m.Notes) > 10000 || !slices.Contains(Types, m.Type) || len(m.Fields) > 12 ||
		!storableText(m.Title, m.Category, m.Issuer, m.Notes) {
		return errors.New("titel, Dokumenttyp und begrenzte Metadaten prüfen")
	}
	allowed := map[string]string{"reference": "text"}
	switch m.Type {
	case "invoice":
		allowed["invoice_number"] = "text"
		allowed["total_minor"] = "money"
		allowed["currency"] = "currency"
		allowed["issued_on"] = "date"
	case "warranty":
		allowed["serial_number"] = "text"
		allowed["manufacturer"] = "text"
		allowed["purchased_on"] = "date"
	case "contract":
		allowed["contract_number"] = "text"
		allowed["starts_on"] = "date"
		allowed["notice_days"] = "days"
	case "identity":
		allowed["identifier"] = "text"
		allowed["issued_on"] = "date"
	case "manual":
		allowed["model"] = "text"
		allowed["manufacturer"] = "text"
	}
	for key, raw := range m.Fields {
		kind, ok := allowed[key]
		if !ok || len(raw) > 1000 || strings.TrimSpace(string(raw)) == "null" || !utf8.Valid(raw) {
			return errors.New("zusatzfeld gehört nicht zum gewählten Dokumenttyp oder ist leer")
		}
		if kind == "money" || kind == "days" {
			var v int64
			if json.Unmarshal(raw, &v) != nil || v < 0 || kind == "days" && v > 3660 ||
				v > maxTotalMinor && (v > earlierMaxTotalMinor || !kept(stored, key, v)) {
				return errors.New("ganzzahligen Betrag beziehungsweise Frist prüfen")
			}
			continue
		}
		var v string
		if json.Unmarshal(raw, &v) != nil || utf8.RuneCountInString(v) > 200 || !storableText(v) {
			return errors.New("zusatzfeld muss ein begrenzter Text sein")
		}
		if kind == "date" && !value.Date(v) && (!earlierDate(v) || !kept(stored, key, v)) {
			return errors.New("datum zwischen 1900 und 2200 im Format JJJJ-MM-TT angeben")
		}
		if kind == "currency" && v != "EUR" {
			return errors.New("währung muss EUR sein")
		}
	}
	return nil
}

// kept reports whether stored holds v under key, compared as decoded values.
func kept[T comparable](stored map[string]json.RawMessage, key string, v T) bool {
	raw, ok := stored[key]
	var previous T
	return ok && json.Unmarshal(raw, &previous) == nil && previous == v
}

// earlierDate is the date rule of document fields before the finance range.
func earlierDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// filterDate reports whether a due-date filter is a date PostgreSQL can
// compare: any YYYY-MM-DD date from year 1 on (PostgreSQL refuses year 0). A
// filter only selects documents and never becomes a stored date, so it keeps
// the earlier rule instead of the finance range, and saved views from before
// that range still run.
func filterDate(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Year() >= 1
}

type Filters struct {
	Search    string `json:"search"`
	Type      string `json:"document_type"`
	State     string `json:"state"`
	Issuer    string `json:"issuer"`
	Category  string `json:"category"`
	DueBefore string `json:"due_before"`
	Cursor    string `json:"cursor"`
}

// Validate checks the filters of a library query or saved view. The search
// follows the library rule, so a saved view can always be selected.
func (f Filters) Validate() error {
	if !value.ValidSearch(f.Search) || utf8.RuneCountInString(f.Issuer) > 200 || utf8.RuneCountInString(f.Category) > 200 ||
		f.Type != "" && !slices.Contains(Types, f.Type) || !slices.Contains([]string{"", "unreviewed", "reviewed", "needs_attention", "failed", "archived"}, f.State) ||
		!storableText(f.Search, f.Issuer, f.Category, f.Cursor) {
		return errors.New("dokumentfilter prüfen")
	}
	if f.DueBefore != "" && !filterDate(f.DueBefore) {
		return errors.New("fristenfilter prüfen")
	}
	return nil
}

type Page struct {
	VersionID  string `json:"version_id"`
	PageNumber int    `json:"page_number"`
}

func ValidatePages(pages []Page) error {
	if len(pages) == 0 || len(pages) > 100 {
		return errors.New("zwischen 1 und 100 Seiten auswählen")
	}
	for _, p := range pages {
		if len(p.VersionID) != 36 || p.PageNumber < 1 || p.PageNumber > 100 {
			return errors.New("seitenquelle und Seitennummer prüfen")
		}
	}
	return nil
}

type Rule struct {
	Name     string `json:"name"`
	Contains string `json:"contains_text"`
	Type     string `json:"document_type"`
	Issuer   string `json:"issuer"`
	Category string `json:"category"`
	Enabled  bool   `json:"enabled"`
}

func (r Rule) Validate() error {
	if strings.TrimSpace(r.Name) == "" || utf8.RuneCountInString(r.Name) > 100 || utf8.RuneCountInString(strings.TrimSpace(r.Contains)) < 2 || utf8.RuneCountInString(r.Contains) > 200 || !slices.Contains(Types, r.Type) || utf8.RuneCountInString(r.Issuer) > 200 || utf8.RuneCountInString(r.Category) > 200 ||
		!storableText(r.Name, r.Contains, r.Issuer, r.Category) {
		return errors.New("regelname, Textbedingung und Zieltyp prüfen")
	}
	return nil
}

func RuleChanges(r Rule, source string, manual []string) map[string]string {
	out := map[string]string{}
	if !r.Enabled || !strings.Contains(strings.ToLower(source), strings.ToLower(r.Contains)) {
		return out
	}
	for key, v := range map[string]string{"document_type": r.Type, "issuer": r.Issuer, "category": r.Category} {
		if v != "" && !slices.Contains(manual, key) {
			out[key] = v
		}
	}
	return out
}
