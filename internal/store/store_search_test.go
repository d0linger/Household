package store

import "testing"

func TestLikeEscapeMatchesTextLiterally(t *testing.T) {
	for in, want := range map[string]string{
		"":         "",
		"Rabatt":   "Rabatt",
		"50%":      `50\%`,
		"a_b":      `a\_b`,
		`C:\temp`:  `C:\\temp`,
		`\%_`:      `\\\%\_`,
		"Öl 100 %": `Öl 100 \%`,
	} {
		if got := likeEscape(in); got != want {
			t.Errorf("likeEscape(%q) = %q, want %q", in, got, want)
		}
	}
}
