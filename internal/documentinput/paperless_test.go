package documentinput

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"sync"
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
	rows, cursor, err := Paperless(t.Context(), cfg, Cursor{Page: 2}, nil)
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
	rows, cursor, err := Paperless(t.Context(), cfg, start, nil)
	if err == nil || rows != nil || !reflect.DeepEqual(cursor, start) {
		t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
}

// paperlessInventory is a fake Paperless API: tagged documents by id, the
// scoped list with ordering, page_size and page as Paperless serves them
// (an id bound is not a filter there), and original downloads, which it
// counts. A gone document is listed, but its original answers 404.
type paperlessInventory struct {
	mu        sync.Mutex
	documents map[int64][]byte
	downloads map[int64]int
	gone      map[int64]bool
}

func newPaperlessInventory(t *testing.T, sizes map[int64]int) (*paperlessInventory, Config) {
	t.Helper()
	inventory := &paperlessInventory{documents: map[int64][]byte{}, downloads: map[int64]int{}, gone: map[int64]bool{}}
	for id, size := range sizes {
		inventory.add(id, size)
	}
	return inventory, paperlessTestServer(t, inventory.serve)
}

func (p *paperlessInventory) add(id int64, size int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data := make([]byte, size)
	copy(data, "%PDF-1.4\n")
	p.documents[id] = data
}

func (p *paperlessInventory) downloaded(id int64) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.downloads[id]
}

func (p *paperlessInventory) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var id int64
	if _, err := fmt.Sscanf(r.URL.Path, "/api/documents/%d/download/", &id); err == nil {
		data, ok := p.documents[id]
		if !ok || r.URL.Query().Get("original") != "true" {
			http.NotFound(w, r)
			return
		}
		p.downloads[id]++
		if p.gone[id] {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
		return
	}
	query := r.URL.Query()
	if r.URL.Path != "/api/documents/" || query.Get("tags__id__all") != "17" || query.Get("page_size") != "10" {
		http.Error(w, "unscoped request", http.StatusBadRequest)
		return
	}
	ids := slices.Sorted(maps.Keys(p.documents))
	switch query.Get("ordering") {
	case "id":
	case "-id":
		slices.Reverse(ids)
	default:
		http.Error(w, "unsupported ordering", http.StatusBadRequest)
		return
	}
	page := 1
	if raw := query.Get("page"); raw != "" {
		page, _ = strconv.Atoi(raw)
	}
	start := (page - 1) * 10
	if page < 1 || page > 1 && start >= len(ids) {
		http.NotFound(w, r)
		return
	}
	end := min(start+10, len(ids))
	results := []map[string]any{}
	for _, id := range ids[start:end] {
		results = append(results, map[string]any{"id": id, "title": "Document " + strconv.FormatInt(id, 10), "original_file_name": strconv.FormatInt(id, 10) + ".pdf"})
	}
	var next *string
	if end < len(ids) {
		link := "https://paperless.invalid/api/documents/?page=" + strconv.Itoa(page+1)
		next = &link
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"next": next, "results": results})
}

// poll runs one Paperless poll and records what it imported, as the worker
// does with its import receipts.
func (p *paperlessInventory) poll(t *testing.T, cfg Config, cursor Cursor, imported map[string]bool) ([]string, Cursor) {
	t.Helper()
	rows, next, err := Paperless(t.Context(), cfg, cursor, func(keys []string) (map[string]bool, error) {
		known := map[string]bool{}
		for _, key := range keys {
			known[key] = imported[key]
		}
		return known, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Rejected == "" {
			imported[row.Key] = true
		}
	}
	return candidateKeys(rows), next
}

func paperlessSizes(from, to int64, size int) map[int64]int {
	sizes := map[int64]int{}
	for id := from; id <= to; id++ {
		sizes[id] = size
	}
	return sizes
}

// Every poll downloaded every original on its page again, and the worker
// discarded them as duplicates (G032). Imported documents are not downloaded
// again.
func TestPaperlessDoesNotDownloadImportedDocumentsAgain(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(5, 7, 64))
	imported := map[string]bool{}
	keys, cursor := inventory.poll(t, cfg, Cursor{}, imported)
	if !slices.Equal(keys, []string{"5", "6", "7"}) || cursor.Page != 1 {
		t.Fatalf("first sweep keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if len(keys) != 0 || cursor.Page != 1 {
		t.Fatalf("second sweep keys=%q cursor=%+v", keys, cursor)
	}
	for id := int64(5); id <= 7; id++ {
		if got := inventory.downloaded(id); got != 1 {
			t.Errorf("document %d downloaded %d times, want 1", id, got)
		}
	}
}

// The sweep still finds a document that is tagged after documents with
// higher ids were imported.
func TestPaperlessSweepImportsALateTaggedLowerDocument(t *testing.T) {
	t.Parallel()
	sizes := paperlessSizes(1, 12, 64)
	delete(sizes, 2)
	inventory, cfg := newPaperlessInventory(t, sizes)
	imported := map[string]bool{}
	for id := range sizes {
		imported[strconv.FormatInt(id, 10)] = true
	}
	// Document 2 gets its tag now. It is not among the ten newest documents,
	// so only the sweep reaches it.
	inventory.add(2, 64)
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 1}, imported)
	if !slices.Equal(keys, []string{"2"}) || cursor.Page != 2 {
		t.Fatalf("keys=%q cursor=%+v", keys, cursor)
	}
}

// A new document arrives with the next poll wherever the sweep is.
func TestPaperlessImportsANewDocumentWithTheNextPoll(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 25, 64))
	imported := map[string]bool{}
	for id := 1; id <= 25; id++ {
		imported[strconv.Itoa(id)] = true
	}
	inventory.add(100, 64)
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 2}, imported)
	if !slices.Equal(keys, []string{"100"}) || cursor.Page != 3 {
		t.Fatalf("keys=%q cursor=%+v", keys, cursor)
	}
	for id := int64(1); id <= 25; id++ {
		if inventory.downloaded(id) != 0 {
			t.Fatalf("imported document %d downloaded again", id)
		}
	}
}

// Ten originals of up to 10 MiB made a poll hold up to 100 MiB (G032). A poll
// stops before it would hold more than 30 MiB, and the next poll continues
// the same page.
func TestPaperlessPollHoldsAtMost30MiB(t *testing.T) {
	t.Parallel()
	sizes := paperlessSizes(1, 4, 9<<20)
	for id, size := range paperlessSizes(5, 14, 64) {
		sizes[id] = size
	}
	inventory, cfg := newPaperlessInventory(t, sizes)
	imported := map[string]bool{}
	for id := 5; id <= 14; id++ {
		imported[strconv.Itoa(id)] = true
	}
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 1}, imported)
	if !slices.Equal(keys, []string{"1", "2", "3"}) || cursor.Page != 1 {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if !slices.Equal(keys, []string{"4"}) || cursor.Page != 2 {
		t.Fatalf("second poll keys=%q cursor=%+v", keys, cursor)
	}
	// The newest documents count against the same budget.
	inventory, cfg = newPaperlessInventory(t, paperlessSizes(1, 4, 9<<20))
	keys, cursor = inventory.poll(t, cfg, Cursor{Page: 1}, map[string]bool{})
	if !slices.Equal(keys, []string{"1", "2", "3"}) || cursor.Page != 1 {
		t.Fatalf("newest documents keys=%q cursor=%+v", keys, cursor)
	}
}

// A document rejected for its size is reported once; later polls do not
// download it again.
func TestPaperlessRemembersARejectedDocument(t *testing.T) {
	t.Parallel()
	sizes := paperlessSizes(1, 3, 64)
	sizes[2] = 10<<20 + 1
	inventory, cfg := newPaperlessInventory(t, sizes)
	imported := map[string]bool{}
	keys, cursor := inventory.poll(t, cfg, Cursor{}, imported)
	if !slices.Equal(keys, []string{"1", "2 rejected: paperless document exceeds the file size limit", "3"}) || !slices.Equal(cursor.PaperlessRejected, []int64{2}) {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if len(keys) != 0 || inventory.downloaded(2) != 1 || !slices.Equal(cursor.PaperlessRejected, []int64{2}) {
		t.Fatalf("second poll keys=%q cursor=%+v", keys, cursor)
	}
}

// A listed document whose original download answered 404 (deleted since the
// list) failed the whole poll, and while it stayed among the newest ten it
// blocked every later poll. It is reported once and skipped like an
// oversized one.
func TestPaperlessSkipsADocumentWhoseOriginalIsGone(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	inventory.gone[2] = true
	imported := map[string]bool{}
	keys, cursor := inventory.poll(t, cfg, Cursor{}, imported)
	if !slices.Equal(keys, []string{"1", "2 rejected: paperless document original not found", "3"}) || !slices.Equal(cursor.PaperlessRejected, []int64{2}) {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if len(keys) != 0 || inventory.downloaded(2) != 1 || !slices.Equal(cursor.PaperlessRejected, []int64{2}) {
		t.Fatalf("second poll keys=%q requests for the gone original=%d cursor=%+v", keys, inventory.downloaded(2), cursor)
	}
}

// A sweep page that no longer exists after documents lost their tag failed
// every poll, so the source stalled (Paperless answers 404 for it). The sweep
// starts again from the first page.
func TestPaperlessRestartsTheSweepWhenItsPageIsGone(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
	imported := map[string]bool{}
	for id := 2; id <= 12; id++ {
		imported[strconv.Itoa(id)] = true
	}
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 5}, imported)
	if !slices.Equal(keys, []string{"1"}) || cursor.Page != 2 {
		t.Fatalf("keys=%q cursor=%+v", keys, cursor)
	}
}
