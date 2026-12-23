// Package csvsafe keeps exported CSV text from being evaluated as a
// spreadsheet formula. Every CSV download shares this one rule.
package csvsafe

import (
	"strings"
	"unicode"
)

// Cell returns s with a leading apostrophe when a spreadsheet could read it
// as a formula, and unchanged otherwise. That is the case when s starts with
// a tab, carriage return or line feed, or when its first visible character is
// =, +, - or @. Spreadsheet importers may drop leading whitespace, control and
// format characters (a byte order mark, zero-width or bidirectional marks), so
// those are skipped before the check. The original text is kept after the
// apostrophe. Apply it to free text only: numbers must stay numbers.
func Cell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '\t', '\r', '\n':
		return "'" + s
	}
	visible := strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
	if visible != "" && strings.ContainsRune("=+-@", rune(visible[0])) {
		return "'" + s
	}
	return s
}
