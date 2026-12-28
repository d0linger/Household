package web

import (
	"bytes"
	"strings"
	"testing"

	"household/internal/auth"
)

// The page root names the household zone where the server knows it (entity
// pages), so client record dates use that zone instead of a fixed one (G116.17).
func TestPageRootNamesTheHouseholdZoneOnlyWhenKnown(t *testing.T) {
	s := serviceWorkerTestServer(t)
	for zone, want := range map[string]string{"America/New_York": ` data-timezone="America/New_York"`, "": ""} {
		var output bytes.Buffer
		page := Page{Locale: "de", ReturnTo: "/", View: "today", Timezone: zone, User: auth.Identity{UserID: "synthetic-user", DisplayName: "Synthetic Person", Role: "editor"}}
		if err := s.templates.ExecuteTemplate(&output, "page", page); err != nil {
			t.Fatal(err)
		}
		html := output.String()
		start := strings.Index(html, "<html ")
		end := strings.Index(html[max(start, 0):], ">")
		if start < 0 || end < 0 {
			t.Fatal("page has no html start tag")
		}
		root := html[start : start+end]
		if want == "" && strings.Contains(root, "data-timezone") || want != "" && !strings.Contains(root, want) {
			t.Fatalf("zone %q: html start tag %q", zone, root)
		}
	}
}
