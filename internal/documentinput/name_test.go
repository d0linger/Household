package documentinput

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDisplayName(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ä", 200)
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"plain name", "Rechnung März.pdf", "Rechnung März.pdf"},
		{"NUL from an RFC 2231 filename", "evil\x00name.pdf", "evilname.pdf"},
		{"C0 and C1 controls", "a\x01b\x7fc\u0085d\u009fe.pdf", "abc de.pdf"},
		{"white space becomes a plain space", "Scan\t2026\n01.pdf", "Scan 2026 01.pdf"},
		{"bidirectional override", "Rechnung\u202efdp.png", "Rechnungfdp.png"},
		{"bidirectional isolate", "\u2066Scan\u2069.pdf", "Scan.pdf"},
		{"invalid UTF-8 is repaired", "Bon \xff\xfe.pdf", "Bon \uFFFD.pdf"},
		{"directory prefix", "../../etc/receipt.pdf", "receipt.pdf"},
		{"windows directory prefix", `C:\Users\scan\receipt.pdf`, "receipt.pdf"},
		{"trailing separator", "Belege/", "Belege"},
		{"surrounding spaces", "  receipt.pdf  ", "receipt.pdf"},
		{"empty", "", FallbackName},
		{"dot", ".", FallbackName},
		{"dot dot", "..", FallbackName},
		{"only dots and spaces", ". . .", FallbackName},
		{"slash", "/", FallbackName},
		{"backslash", `\`, FallbackName},
		{"parent after prefix", "a/..", FallbackName},
		{"only controls", "\x00\x01\x02", FallbackName},
		{"long name keeps its extension", long + ".pdf", strings.Repeat("ä", maxDisplayName-4) + ".pdf"},
		{"long name with an overlong extension", "a." + long, "a." + strings.Repeat("ä", maxDisplayName-2)},
		{"long name cut to only dots", strings.Repeat(".", 185) + "abcdefghijkl", FallbackName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DisplayName(tc.raw)
			if got != tc.want {
				t.Fatalf("DisplayName(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			if !utf8.ValidString(got) || strings.ContainsRune(got, 0) || utf8.RuneCountInString(got) > maxDisplayName || got == "" {
				t.Fatalf("DisplayName(%q) = %q is not a storable title", tc.raw, got)
			}
		})
	}
}

func FuzzDisplayName(f *testing.F) {
	for _, seed := range []string{"", "..", "a\x00b", "\xff", strings.Repeat("ß/", 300), "\u202e.pdf"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got := DisplayName(raw)
		if got == "" || !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxDisplayName ||
			strings.ContainsAny(got, "/\\\x00") || strings.Trim(got, ". ") == "" {
			t.Fatalf("DisplayName(%q) = %q", raw, got)
		}
		if strings.ContainsFunc(got, func(r rune) bool { return displayRune(r) != r && r != ' ' }) {
			t.Fatalf("DisplayName(%q) = %q keeps a control or formatting character", raw, got)
		}
	})
}
