package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"household/internal/store"
)

func TestReadOriginal(t *testing.T) {
	for _, test := range []struct {
		name, file string
		want       int
	}{
		{"shorter than recorded", "1234", 4},
		{"as recorded", "12345", 5},
		{"longer than recorded", "1234567", 6},
		{"empty", "", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := readOriginal(iotest.HalfReader(strings.NewReader(test.file)), 5)
			if err != nil || len(raw) != test.want || string(raw) != test.file[:test.want] || cap(raw) != 6 {
				t.Fatalf("read %q (cap %d), %v", raw, cap(raw), err)
			}
		})
	}
	failed := errors.New("disk failed")
	if _, err := readOriginal(iotest.ErrReader(failed), 5); !errors.Is(err, failed) {
		t.Fatalf("read error: %v", err)
	}
}

func TestDocumentJSONRejectsDuplicatesAndUnknownRoot(t *testing.T) {
	valid := `{"generation":1,"version":0,"action":"save","id":"","data":{"title":"Invoice","fields":{"reference":"local"}}}`
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid object", valid, true}, {"duplicate root", strings.Replace(valid, `"version":0`, `"version":0,"version":1`, 1), false},
		{"nested duplicate", strings.Replace(valid, `"title":"Invoice"`, `"title":"Invoice","title":"Other"`, 1), false},
		{"unknown root", strings.Replace(valid, `"version":0`, `"version":0,"sql":"x"`, 1), false},
		{"trailing", valid + `{}`, false}, {"missing generation", strings.Replace(valid, `"generation":1,`, "", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/documents/commands", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			var in store.DocumentCommand
			err := readDocumentJSON(httptest.NewRecorder(), r, &in)
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
}

func TestDocumentRoutesKeepArchiveAndUploadsExplicit(t *testing.T) {
	s := &Server{}
	mux := http.NewServeMux()
	s.registerDocumentRoutes(mux)
	for _, tc := range []struct{ method, path, pattern string }{
		{"GET", "/m/documents/workspace/inbox", "GET /m/documents/workspace/{pane}"},
		{"GET", "/api/v1/documents/export.zip", "GET /api/v1/documents/export.zip"},
		{"POST", "/api/v1/documents/file/original", "POST /api/v1/documents/{id}/original"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			_, actual := mux.Handler(httptest.NewRequest(tc.method, tc.path, nil))
			if actual != tc.pattern {
				t.Fatal(actual)
			}
		})
	}
}
