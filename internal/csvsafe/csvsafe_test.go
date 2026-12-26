package csvsafe

import "testing"

func TestCell(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"empty", "", ""},
		{"plain text", "Milch", "Milch"},
		{"text with an inner formula sign", "Milch = gut", "Milch = gut"},
		{"multiline text", "Markt, Nord\nZweite Zeile", "Markt, Nord\nZweite Zeile"},
		{"equals", "=1+1", "'=1+1"},
		{"plus", "+1", "'+1"},
		{"minus", "-1", "'-1"},
		{"at", "@SUM(A1)", "'@SUM(A1)"},
		{"leading space", " =HYPERLINK(\"https://example.invalid\")", "' =HYPERLINK(\"https://example.invalid\")"},
		{"leading figure space", "\u2007+1", "'\u2007+1"},
		{"leading no-break space", "\u00a0=1", "'\u00a0=1"},
		{"byte order mark", "\ufeff=1+1", "'\ufeff=1+1"},
		{"zero-width space", "\u200b@SUM(1)", "'\u200b@SUM(1)"},
		{"bidirectional override", "\u202e=1", "'\u202e=1"},
		{"control character", "\x01=1", "'\x01=1"},
		{"leading tab", "\tplain", "'\tplain"},
		{"leading carriage return", "\rplain", "'\rplain"},
		{"leading line feed", "\nplain", "'\nplain"},
		{"line feed before a formula", "\n@SUM(1)", "'\n@SUM(1)"},
		{"only whitespace", "   ", "   "},
		{"invalid UTF-8 stays text", "\xff=1", "\xff=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Cell(tc.in); got != tc.want {
				t.Fatalf("Cell(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
