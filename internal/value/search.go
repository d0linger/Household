package value

import (
	"strings"
	"unicode/utf8"
)

// SearchLimit is the longest search term, in characters, that any Household
// search accepts. A browser maxlength counts UTF-16 code units, never fewer
// than characters, so a search field with maxlength SearchLimit cannot produce
// a term that the server rejects as too long.
const SearchLimit = 100

// ValidSearch reports whether term can be searched: valid UTF-8 without NUL,
// which PostgreSQL rejects in text parameters, and at most SearchLimit
// characters. Lengths count characters, never bytes, so umlauts and other
// multi-byte letters get the same limit as ASCII.
func ValidSearch(term string) bool {
	return utf8.ValidString(term) && !strings.ContainsRune(term, 0) && utf8.RuneCountInString(term) <= SearchLimit
}
