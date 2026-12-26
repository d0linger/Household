package value

import (
	"strings"
	"testing"
)

func TestValidSearch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		term string
		want bool
	}{
		{name: "empty", term: "", want: true},
		{name: "ascii", term: "Milch", want: true},
		{name: "limit in ascii", term: strings.Repeat("x", SearchLimit), want: true},
		{name: "limit in umlauts", term: strings.Repeat("ä", SearchLimit), want: true},
		{name: "limit in four-byte letters", term: strings.Repeat("😀", SearchLimit), want: true},
		{name: "one character too long", term: strings.Repeat("x", SearchLimit+1), want: false},
		{name: "one umlaut too long", term: strings.Repeat("ä", SearchLimit+1), want: false},
		{name: "invalid UTF-8", term: "Milch\xff", want: false},
		{name: "rune split by a byte cut", term: "a" + strings.Repeat("ä", 60)[:99], want: false},
		{name: "NUL", term: "Milch\x00Brot", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ValidSearch(tt.term); got != tt.want {
				t.Fatalf("ValidSearch(%q) = %v, want %v", tt.term, got, tt.want)
			}
		})
	}
}
