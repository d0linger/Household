package documentinput

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FallbackName titles an imported document whose source name is empty or
// unusable after cleaning.
const FallbackName = "Neues Dokument"

// maxDisplayName bounds intake titles and attachment names in characters;
// documents.documents.title allows 200.
const maxDisplayName = 180

// DisplayName turns an untrusted source file name (an IMAP attachment name, a
// Paperless original name or title, a watch-folder file name) into the title
// and attachment name of an imported document. The result is valid UTF-8
// without control characters (NUL included, which PostgreSQL text rejects) or
// bidirectional formatting characters, keeps only the last path element, is
// never empty and never only dots, and has at most 180 characters, cut on a
// character boundary while keeping a short extension. Cleaning never fails:
// one hostile or broken name can neither reject an otherwise valid document
// nor roll back the batch that imports it.
func DisplayName(raw string) string {
	name := strings.Map(displayRune, strings.ToValidUTF8(raw, "\uFFFD"))
	name = strings.TrimRight(name, `/\ `)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxDisplayName {
		runes := []rune(name)
		extension := []rune(path.Ext(name))
		if len(extension) > 10 || len(extension) == len(runes) {
			extension = nil
		}
		name = strings.TrimSpace(string(runes[:maxDisplayName-len(extension)])) + string(extension)
	}
	if strings.Trim(name, ". ") == "" {
		return FallbackName
	}
	return name
}

// displayRune turns white space into a plain space and drops control and
// bidirectional embedding, override and isolate characters, which can make a
// displayed name read differently from its stored text.
func displayRune(r rune) rune {
	switch {
	case unicode.IsSpace(r):
		return ' '
	case unicode.IsControl(r), r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
		return -1
	}
	return r
}
