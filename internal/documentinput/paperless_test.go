package documentinput

import (
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
)

// paperlessTestServer serves the scoped document list and original downloads
// over TLS; config trusts only its certificate.
func paperlessTestServer(t *testing.T, handler http.HandlerFunc) Config {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return Config{PaperlessURL: server.URL, PaperlessToken: "paperless-test-token", PaperlessTag: 17, RootCAs: roots}
}

// One tagged document over the 10 MiB download limit used to fail every poll
// with the old page cursor, so the source stalled on it forever (A-N07.2).
// It is rejected on its own; the rest of the page imports and the page
// cursor advances.
func TestPaperlessRejectsAnOversizedDocumentAndKeepsThePage(t *testing.T) {
	t.Parallel()
	original := []byte("%PDF-1.4\nsmall original\n")
	cfg := paperlessTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/documents/":
			_, _ = io.WriteString(w, `{"next":"https://paperless.invalid/api/documents/?page=3","results":[{"id":41,"original_file_name":"first.pdf"},{"id":42,"original_file_name":"streamed.pdf"},{"id":43,"original_file_name":"declared.pdf"},{"id":44,"original_file_name":"last.pdf"}]}`)
		case "/api/documents/41/download/", "/api/documents/44/download/":
			_, _ = w.Write(original)
		case "/api/documents/42/download/":
			// Streamed without a declared length: the read limit stops it.
			chunk := make([]byte, 1<<20)
			for range 11 {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		case "/api/documents/43/download/":
			// A declared length over the limit is refused before any read.
			w.Header().Set("Content-Length", strconv.Itoa(10<<20+1))
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})
	rows, cursor, err := Paperless(t.Context(), cfg, Cursor{Page: 2})
	want := []string{"41", "42 rejected: paperless document exceeds the file size limit", "43 rejected: paperless document exceeds the file size limit", "44"}
	if err != nil || !slices.Equal(candidateKeys(rows), want) || cursor.Page != 3 {
		t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	if string(rows[0].Bytes) != string(original) || rows[0].Name != "first.pdf" || len(rows[1].Bytes) != 0 || len(rows[2].Bytes) != 0 {
		t.Fatalf("unexpected candidate content %q %q", rows[0].Name, rows[0].Bytes)
	}
}

// A download that breaks off is a transport failure, not an oversized
// document: the poll fails and keeps its page, so the document is retried.
func TestPaperlessKeepsThePageWhenADownloadBreaksOff(t *testing.T) {
	t.Parallel()
	cfg := paperlessTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/documents/":
			_, _ = io.WriteString(w, `{"next":null,"results":[{"id":41,"original_file_name":"first.pdf"}]}`)
		case "/api/documents/41/download/":
			w.Header().Set("Content-Length", "4096")
			_, _ = io.WriteString(w, "%PDF-1.4\ncut short")
		default:
			http.NotFound(w, r)
		}
	})
	start := Cursor{Page: 2}
	rows, cursor, err := Paperless(t.Context(), cfg, start)
	if err == nil || rows != nil || cursor != start {
		t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
}
