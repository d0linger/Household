package documentinput

import (
	"bytes"
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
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
			_, _ = io.WriteString(w, `{"next":"https://paperless.invalid/api/documents/?page=3","results":[{"id":41,"original_file_name":"first.pdf","modified":"2026-12-01T10:00:00+01:00"},{"id":42,"original_file_name":"streamed.pdf","modified":"2026-12-01T10:00:00+01:00"},{"id":43,"original_file_name":"declared.pdf","modified":"2026-12-01T10:00:00+01:00"},{"id":44,"original_file_name":"last.pdf","modified":"2026-12-01T10:00:00+01:00"}]}`)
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
	if err != nil || !slices.Equal(paperlessKeys(t, cfg, rows), want) || cursor.Page != 3 {
		t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	if string(rows[0].Bytes) != string(original) || rows[0].Name != "first.pdf" || len(rows[1].Bytes) != 0 || len(rows[2].Bytes) != 0 {
		t.Fatalf("unexpected candidate content %q %q", rows[0].Name, rows[0].Bytes)
	}
}

// A download that breaks off is a transport failure, not an oversized
// document: the poll fails and keeps its page, so the document is retried. It
// hands on the turn of its passes and remembers the failed original, in a
// cursor bound to its instance as the next poll would bind it.
func TestPaperlessKeepsThePageWhenADownloadBreaksOff(t *testing.T) {
	t.Parallel()
	cfg := paperlessTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/documents/":
			_, _ = io.WriteString(w, `{"next":null,"results":[{"id":41,"original_file_name":"first.pdf","modified":"2026-12-01T10:00:00+01:00"}]}`)
		case "/api/documents/41/download/":
			w.Header().Set("Content-Length", "4096")
			_, _ = io.WriteString(w, "%PDF-1.4\ncut short")
		default:
			http.NotFound(w, r)
		}
	})
	start := Cursor{Page: 2}
	rows, cursor, err := Paperless(t.Context(), cfg, start, nil)
	want := Cursor{Page: 2, PaperlessSweepFirst: true, PaperlessFailed: []int64{41}, PaperlessFailing: paperlessReportSweeps, PaperlessSource: testPaperlessInstance(t, cfg)}
	if err == nil || rows != nil || !reflect.DeepEqual(cursor, want) {
		t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
}

// paperlessInventory is a fake Paperless API: tagged documents by id with
// the size of their originals and the time of their last change, the scoped
// list with ordering, page_size and page as Paperless serves them (an id
// bound is not a filter there), and original downloads, which it counts. A gone document is listed, but its
// original answers 404. It names each request in order, as "list <ordering>
// <page>" or "download <id>", charges a poll clock what it takes and answers
// a failing request with a server error.
type paperlessInventory struct {
	mu        sync.Mutex
	documents map[int64]int
	modified  map[int64]time.Time
	unrevised map[int64]bool
	downloads map[int64]int
	gone      map[int64]bool
	failing   map[string]bool
	requests  []string
	clock     *pollClock
	cost      func(request string) time.Duration
	// lookup is what each look-up of the source's imports takes of the poll
	// clock; it is not a request to Paperless.
	lookup time.Duration
}

// pollClock is a poll context whose time passes only as the fake Paperless
// charges it for requests, so a test reaches the time limits of a poll
// without waiting and without depending on the speed of the machine.
type pollClock struct {
	context.Context
	mu   sync.Mutex
	left time.Duration
}

// Deadline is always the time left away.
func (c *pollClock) Deadline() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.left), true
}

func (c *pollClock) spend(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.left -= d
}

// timed starts a poll with left of its time, in which each request takes
// what cost says (nothing for a nil cost), and forgets earlier requests.
func (p *paperlessInventory) timed(t *testing.T, left time.Duration, cost func(request string) time.Duration) *pollClock {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clock, p.cost, p.requests = &pollClock{Context: t.Context(), left: left}, cost, nil
	return p.clock
}

// seen returns the requests since the inventory was last timed.
func (p *paperlessInventory) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

// record notes a request and charges its cost to the poll clock.
func (p *paperlessInventory) record(request string) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	clock, cost := p.clock, p.cost
	p.mu.Unlock()
	if clock != nil && cost != nil {
		clock.spend(cost(request))
	}
}

func newPaperlessInventory(t *testing.T, sizes map[int64]int) (*paperlessInventory, Config) {
	t.Helper()
	inventory := &paperlessInventory{documents: map[int64]int{}, modified: map[int64]time.Time{}, unrevised: map[int64]bool{}, downloads: map[int64]int{}, gone: map[int64]bool{}, failing: map[string]bool{}}
	for id, size := range sizes {
		inventory.add(id, size)
	}
	return inventory, paperlessTestServer(t, inventory.serve)
}

// add tags the document id with an original of size. A new document is
// listed as last changed at a time of its own.
func (p *paperlessInventory) add(id int64, size int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.documents[id] = size
	if _, ok := p.modified[id]; !ok {
		p.modified[id] = time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.FixedZone("CET", 3600)).Add(time.Duration(id) * time.Second)
	}
}

// change gives the document id an original of size, as a new version in
// Paperless does, and lists it as changed an hour later.
func (p *paperlessInventory) change(id int64, size int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.documents[id] = size
	p.modified[id] = p.modified[id].Add(time.Hour)
}

// remove untags the document id: Paperless no longer lists it.
func (p *paperlessInventory) remove(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.documents, id)
}

// revision is the part of the document's key that names its revision, the
// time of its last change in microseconds since 1970, with its separator.
func (p *paperlessInventory) revision(id int64) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return "/" + strconv.FormatInt(p.modified[id].UnixMicro(), 10)
}

// setUnrevised lists the document id without the time of its last change,
// or with it again.
func (p *paperlessInventory) setUnrevised(id int64, unrevised bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unrevised[id] = unrevised
}

func (p *paperlessInventory) setGone(id int64, gone bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gone[id] = gone
}

// setFailing makes the request named request fail with a server error, or
// answer again.
func (p *paperlessInventory) setFailing(request string, failing bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failing[request] = failing
}

// fails reports whether request is to fail.
func (p *paperlessInventory) fails(request string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failing[request]
}

func (p *paperlessInventory) downloaded(id int64) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.downloads[id]
}

func (p *paperlessInventory) serve(w http.ResponseWriter, r *http.Request) {
	var id int64
	if _, err := fmt.Sscanf(r.URL.Path, "/api/documents/%d/download/", &id); err == nil {
		request := "download " + strconv.FormatInt(id, 10)
		p.record(request)
		if p.fails(request) {
			http.Error(w, "original unavailable", http.StatusInternalServerError)
			return
		}
		p.mu.Lock()
		size, ok := p.documents[id]
		if ok && r.URL.Query().Get("original") == "true" {
			p.downloads[id]++
		}
		gone := p.gone[id]
		p.mu.Unlock()
		if !ok || r.URL.Query().Get("original") != "true" || gone {
			http.NotFound(w, r)
			return
		}
		data := make([]byte, size)
		copy(data, "%PDF-1.4\n")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	query := r.URL.Query()
	request := "list " + query.Get("ordering") + " " + cmp.Or(query.Get("page"), "1")
	p.record(request)
	if p.fails(request) {
		http.Error(w, "list unavailable", http.StatusInternalServerError)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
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
		document := map[string]any{"id": id, "title": "Document " + strconv.FormatInt(id, 10), "original_file_name": strconv.FormatInt(id, 10) + ".pdf", "modified": p.modified[id].Format(time.RFC3339Nano)}
		if p.unrevised[id] {
			delete(document, "modified")
		}
		results = append(results, document)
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
	return p.pollWith(t, t.Context(), cfg, cursor, imported)
}

// pollWith runs poll within ctx. imported and the keys it returns name
// documents by id, whatever their revision; the poll may ask only for keys of
// the instance of cfg.
func (p *paperlessInventory) pollWith(t *testing.T, ctx context.Context, cfg Config, cursor Cursor, imported map[string]bool) ([]string, Cursor) {
	t.Helper()
	keys, next, err := p.pollFailing(t, ctx, cfg, cursor, imported)
	if err != nil {
		t.Fatal(err)
	}
	return keys, next
}

// pollFailing is pollWith for a poll that may fail. It records the imports of
// the rows that come with an error too, as the worker does for a poll that
// failed after it completed work.
func (p *paperlessInventory) pollFailing(t *testing.T, ctx context.Context, cfg Config, cursor Cursor, imported map[string]bool) ([]string, Cursor, error) {
	t.Helper()
	instance := testPaperlessInstance(t, cfg)
	rows, next, err := Paperless(ctx, cfg, cursor, func(keys []string) (map[string]bool, error) {
		p.mu.Lock()
		clock, lookup := p.clock, p.lookup
		p.mu.Unlock()
		if clock != nil {
			clock.spend(lookup)
		}
		known := map[string]bool{}
		for _, key := range keys {
			id, ok := paperlessKeyID(key, instance)
			if !ok {
				return nil, fmt.Errorf("asked for %q, not a key of instance %s", key, instance)
			}
			known[key] = imported[id]
		}
		return known, nil
	})
	keys := paperlessKeys(t, cfg, rows)
	for i, row := range rows {
		if row.Rejected == "" {
			imported[keys[i]] = true
		}
	}
	return keys, next, err
}

// paperlessKeys is candidateKeys with the instance and revision taken off
// each key, after checking that the key names the instance of cfg.
func paperlessKeys(t *testing.T, cfg Config, rows []Candidate) []string {
	t.Helper()
	instance := testPaperlessInstance(t, cfg)
	keys := candidateKeys(rows)
	for i, row := range rows {
		id, ok := paperlessKeyID(row.Key, instance)
		if !ok {
			t.Fatalf("key %q does not name the instance %s", row.Key, instance)
		}
		keys[i] = id + strings.TrimPrefix(keys[i], row.Key)
	}
	return keys
}

// paperlessKeyID returns the document id that key names, and whether key is
// "<id>/<instance>/<revision>" or "<id>/<instance>" for the instance digest
// instance.
func paperlessKeyID(key, instance string) (string, bool) {
	parts := strings.Split(key, "/")
	if len(parts) < 2 || len(parts) > 3 || parts[1] != instance {
		return "", false
	}
	if len(parts) == 3 {
		if _, err := strconv.ParseInt(parts[2], 10, 64); err != nil {
			return "", false
		}
	}
	return parts[0], true
}

// testPaperlessInstance is the instance digest of the address of cfg.
func testPaperlessInstance(t *testing.T, cfg Config) string {
	t.Helper()
	u, err := url.Parse(cfg.PaperlessURL)
	if err != nil {
		t.Fatal(err)
	}
	return paperlessInstance(u)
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

// A document the source had imported was never downloaded again, so a later
// change of its original in Paperless, such as a new version with a rotated
// page, never reached the source. Its key now names its revision: a document
// changed since its import is downloaded once more, the others are not.
func TestPaperlessDownloadsAChangedDocumentAgain(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	instance := testPaperlessInstance(t, cfg)
	// Receipts by the whole key, as the worker keeps them.
	receipts := map[string]bool{}
	cursor := Cursor{}
	poll := func() []string {
		t.Helper()
		rows, next, err := Paperless(t.Context(), cfg, cursor, func(keys []string) (map[string]bool, error) {
			known := map[string]bool{}
			for _, key := range keys {
				known[key] = receipts[key]
			}
			return known, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			receipts[row.Key] = true
		}
		cursor = next
		return candidateKeys(rows)
	}
	if keys := poll(); len(keys) != 3 {
		t.Fatalf("first poll keys=%q", keys)
	}
	if keys := poll(); len(keys) != 0 {
		t.Fatalf("second poll keys=%q", keys)
	}
	inventory.change(2, 128)
	if keys, want := poll(), []string{"2/" + instance + inventory.revision(2)}; !slices.Equal(keys, want) {
		t.Fatalf("after the change keys=%q, want %q", keys, want)
	}
	if keys := poll(); len(keys) != 0 {
		t.Fatalf("after the new download keys=%q", keys)
	}
	for id, want := range map[int64]int{1: 1, 2: 2, 3: 1} {
		if got := inventory.downloaded(id); got != want {
			t.Errorf("document %d downloaded %d times, want %d", id, got, want)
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
	if !slices.Equal(keys, []string{"1", "2 rejected: paperless document exceeds the file size limit", "3"}) || len(cursor.PaperlessRejected) != 1 {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if len(keys) != 0 || inventory.downloaded(2) != 1 || len(cursor.PaperlessRejected) != 1 {
		t.Fatalf("second poll keys=%q cursor=%+v", keys, cursor)
	}
}

// The cursor remembered a rejected document by its id, so an original over
// the size limit kept its document rejected after a smaller version replaced
// it in Paperless. It remembers the rejected revision now: the same one is
// not downloaded again, a changed one is.
func TestPaperlessDownloadsARejectedDocumentAgainAfterItChanged(t *testing.T) {
	t.Parallel()
	sizes := paperlessSizes(1, 3, 64)
	sizes[2] = 10<<20 + 1
	inventory, cfg := newPaperlessInventory(t, sizes)
	imported := map[string]bool{}
	keys, cursor := inventory.poll(t, cfg, Cursor{}, imported)
	if !slices.Equal(keys, []string{"1", "2 rejected: paperless document exceeds the file size limit", "3"}) {
		t.Fatalf("first poll keys=%q", keys)
	}
	if keys, cursor = inventory.poll(t, cfg, cursor, imported); len(keys) != 0 || inventory.downloaded(2) != 1 {
		t.Fatalf("second poll keys=%q downloads=%d", keys, inventory.downloaded(2))
	}
	inventory.change(2, 64)
	if keys, _ = inventory.poll(t, cfg, cursor, imported); !slices.Equal(keys, []string{"2"}) || inventory.downloaded(2) != 2 {
		t.Fatalf("after the change keys=%q downloads=%d", keys, inventory.downloaded(2))
	}
}

// A listed document whose original download answered 404 (deleted since the
// list) failed the whole poll, and while it stayed among the newest ten it
// blocked every later poll. It is reported and skipped while the rest of the
// page imports, and tried again once per sweep, which here is every poll.
func TestPaperlessSkipsADocumentWhoseOriginalIsGone(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	inventory.setGone(2, true)
	imported := map[string]bool{}
	keys, cursor := inventory.poll(t, cfg, Cursor{}, imported)
	if !slices.Equal(keys, []string{"1", "2 rejected: paperless document original not found", "3"}) || len(cursor.PaperlessRejected) != 0 || len(cursor.PaperlessPassed) != 0 {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if !slices.Equal(keys, []string{"2 rejected: paperless document original not found"}) || inventory.downloaded(2) != 2 || len(cursor.PaperlessRejected) != 0 {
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

// The sweep goes at most to page 10000. A complete page there with a next
// page saved page 10001, and the next poll started again from the first page
// without releasing the documents passed over, so they waited a whole
// further sweep. Reaching the limit, or a stored page beyond it, now starts
// the sweep over as its end does.
func TestPaperlessRestartsTheSweepAtItsPageLimit(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 100010, 64))
	imported := map[string]bool{}
	for id := 100001; id <= 100010; id++ {
		imported[strconv.Itoa(id)] = true
	}
	instance := testPaperlessInstance(t, cfg)
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 10000, PaperlessPassed: []int64{3}, PaperlessSource: instance}, imported)
	if len(keys) != 10 || keys[0] != "99991" || keys[9] != "100000" || cursor.Page != 1 || len(cursor.PaperlessPassed) != 0 {
		t.Errorf("at the limit keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, Cursor{Page: 10001, PaperlessPassed: []int64{3}, PaperlessSource: instance}, imported)
	if !slices.Equal(keys, []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}) || cursor.Page != 2 || len(cursor.PaperlessPassed) != 0 {
		t.Fatalf("beyond the limit keys=%q cursor=%+v", keys, cursor)
	}
}

// The ten newest documents could fill the whole poll. Their pass then
// returned early, so while new documents kept coming the sweep never ran, and
// a poll could make twenty downloads, each allowed 15 of the worker's 48
// seconds. The pass that goes first now gets at most five downloads and the
// other the rest, up to ten in all; a sweep page cut short keeps its place.
// The passes take turns going first, also among the poll's originals, which
// the worker stores in that order.
func TestPaperlessNewestDocumentsLeaveTheSweepItsShare(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 20, 64))
	imported := map[string]bool{}
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 1}, imported)
	if !slices.Equal(keys, []string{"11", "12", "13", "14", "15", "1", "2", "3", "4", "5"}) || cursor.Page != 1 || !cursor.PaperlessSweepFirst {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if !slices.Equal(keys, []string{"6", "7", "8", "9", "10", "16", "17", "18", "19", "20"}) || cursor.Page != 2 || cursor.PaperlessSweepFirst {
		t.Fatalf("second poll keys=%q cursor=%+v", keys, cursor)
	}
}

// The newest documents could use the poll's time down to the request
// reserve, which left the sweep no time for its page list: while slow
// downloads of new documents kept coming, the sweep never ran. The newest
// documents now start a download only while the reserve and one request more
// are left, so the sweep keeps time for its page list; with less than that
// at the start of a poll, they wait for the next poll and the sweep uses the
// time. The poll then reports that the newest documents' turn ran out of time
// (PR #51, CodeRabbit review round 10).
func TestPaperlessNewestDocumentsLeaveTheSweepTime(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 15, 64))
	slow := func(request string) time.Duration {
		if strings.HasPrefix(request, "download ") {
			return 6 * time.Second
		}
		return 0
	}
	clock := inventory.timed(t, 48*time.Second, slow)
	keys, cursor := inventory.pollWith(t, clock, cfg, Cursor{Page: 1}, map[string]bool{})
	want := []string{"list -id 1", "download 6", "download 7", "download 8", "list id 1", "download 1", "download 2"}
	if !slices.Equal(keys, []string{"6", "7", "8", "1", "2"}) || cursor.Page != 1 || !slices.Equal(inventory.seen(), want) {
		t.Errorf("full poll: keys=%q cursor page=%d requests=%q", keys, cursor.Page, inventory.seen())
	}
	clock = inventory.timed(t, 30*time.Second, slow)
	keys, cursor, err := inventory.pollFailing(t, clock, cfg, Cursor{Page: 1}, map[string]bool{})
	if !isPartial(err) || !errors.Is(err, errPaperlessNoTime) || !slices.Equal(keys, []string{"1", "2"}) || cursor.Page != 1 || !slices.Equal(inventory.seen(), []string{"list id 1", "download 1", "download 2"}) {
		t.Errorf("short poll: keys=%q cursor page=%d err=%v requests=%q", keys, cursor.Page, err, inventory.seen())
	}
}

// With a slow Paperless, the newest documents left the sweep time for its page
// list but none for a download after it: while new documents kept coming, the
// sweep stayed on its page however long it took. The newest documents and the
// sweep now take turns going first, so each gets the poll's time first at
// least every other poll: the sweep finishes a page with one new document in
// two polls, and the newest documents still arrive. In the third poll the
// sweep could download nothing after a list as slow as the newest one, so it
// does not list, and the newest documents get the time.
func TestPaperlessPassesTakeTurnsWithASlowPaperless(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 40, 64))
	imported := map[string]bool{}
	for id := 1; id <= 40; id++ {
		// One new document on each of the sweep's first two pages.
		imported[strconv.Itoa(id)] = id != 5 && id != 15
	}
	// Each list takes 12 of the worker's 48 seconds, each download 6.
	slow := func(request string) time.Duration {
		if strings.HasPrefix(request, "list ") {
			return 12 * time.Second
		}
		return 6 * time.Second
	}
	cursor := Cursor{Page: 1}
	for poll, want := range []struct {
		keys     []string
		page     int
		requests []string
	}{
		{[]string{"101"}, 1, []string{"list -id 1", "download 101", "list id 1"}},
		{[]string{"5"}, 2, []string{"list id 1", "download 5", "list -id 1"}},
		{[]string{"102", "103"}, 2, []string{"list -id 1", "download 102", "download 103"}},
		{[]string{"15"}, 3, []string{"list id 2", "download 15", "list -id 1"}},
	} {
		// A new document arrives before every poll.
		inventory.add(int64(101+poll), 64)
		clock := inventory.timed(t, 48*time.Second, slow)
		var keys []string
		keys, cursor = inventory.pollWith(t, clock, cfg, cursor, imported)
		if !slices.Equal(keys, want.keys) || cursor.Page != want.page || !slices.Equal(inventory.seen(), want.requests) {
			t.Fatalf("poll %d: keys=%q cursor=%+v requests=%q", poll+1, keys, cursor, inventory.seen())
		}
	}
}

// With lists that took more than 14 of the worker's 48 seconds, the pass that
// went first had less than its 35 seconds left for a download after its list,
// the other pass less than 20 after its own, and the poll returned no
// download as a poll that succeeded: the worker marked the source ready, and
// every poll did the same, whichever pass went first. The pass whose turn it
// is now makes one download after any list within the request timeout. When
// the limits cut it short and the other pass could download nothing after a
// list as slow, the other pass does not list and the first pass gets the time.
// Each pass downloads in its turn, and a sweep with nothing to download still
// moves on with every poll.
func TestPaperlessEachPassDownloadsInItsTurnWithSlowLists(t *testing.T) {
	t.Parallel()
	type poll struct {
		keys     []string
		page     int
		requests []string
	}
	for name, test := range map[string]struct {
		// pending lists the sweep's documents not imported yet, beside the
		// new documents 101 to 100+news; each download takes download.
		pending  []int
		news     int64
		download time.Duration
		polls    []poll
	}{
		"slow downloads": {[]int{3, 7, 13}, 3, 14500 * time.Millisecond, []poll{
			{[]string{"101"}, 1, []string{"list -id 1", "download 101"}},
			{[]string{"3"}, 1, []string{"list id 1", "download 3"}},
			{[]string{"102"}, 1, []string{"list -id 1", "download 102"}},
			{[]string{"7"}, 2, []string{"list id 1", "download 7"}},
			{[]string{"103"}, 2, []string{"list -id 1", "download 103"}},
			{[]string{"13"}, 3, []string{"list id 2", "download 13"}},
		}},
		"quick downloads": {[]int{3, 7, 13}, 3, 4 * time.Second, []poll{
			{[]string{"101", "103", "102"}, 1, []string{"list -id 1", "download 101", "download 103", "download 102"}},
			{[]string{"3", "7"}, 2, []string{"list id 1", "download 3", "download 7"}},
			{nil, 2, []string{"list -id 1", "list id 2"}},
			{[]string{"13"}, 3, []string{"list id 2", "download 13", "list -id 1"}},
		}},
		"only the sweep's documents pending": {[]int{3}, 0, 4 * time.Second, []poll{
			{nil, 1, []string{"list -id 1", "list id 1"}},
			{[]string{"3"}, 2, []string{"list id 1", "download 3", "list -id 1"}},
		}},
		"nothing pending": {nil, 0, 4 * time.Second, []poll{
			{nil, 2, []string{"list -id 1", "list id 1"}},
			{nil, 3, []string{"list id 2", "list -id 1"}},
			{nil, 4, []string{"list -id 1", "list id 3"}},
			{nil, 1, []string{"list id 4", "list -id 1"}},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 40, 64))
			imported := map[string]bool{}
			for id := 1; id <= 40; id++ {
				imported[strconv.Itoa(id)] = !slices.Contains(test.pending, id)
			}
			for id := int64(101); id <= 100+test.news; id++ {
				inventory.add(id, 64)
			}
			// Each list takes 14.5 of the worker's 48 seconds.
			slow := func(request string) time.Duration {
				if strings.HasPrefix(request, "list ") {
					return 14500 * time.Millisecond
				}
				return test.download
			}
			cursor := Cursor{Page: 1}
			for i, want := range test.polls {
				keys, next, err := inventory.pollFailing(t, inventory.timed(t, 48*time.Second, slow), cfg, cursor, imported)
				if err != nil || !slices.Equal(keys, want.keys) || next.Page != want.page || next.PaperlessSweepFirst == cursor.PaperlessSweepFirst || !slices.Equal(inventory.seen(), want.requests) {
					t.Fatalf("poll %d: keys=%q cursor=%+v err=%v requests=%q", i+1, keys, next, err, inventory.seen())
				}
				cursor = next
			}
		})
	}
}

// An original that kept failing was asked for first whenever its pass came,
// and its sweep page stayed the sweep's page as long as it failed. With slow
// lists the pass whose turn it was got one download, which went to that
// original every time: the originals after it in its pass waited as long, and
// the sweep reached no further page. The cursor now remembers the originals
// that failed. They go after the others of their pass, and one remembered
// from an earlier poll no longer holds its sweep page: the sweep moves on and
// tries it again in its next round. The poll still returns the failure, and
// a poll that does not ask for such an original again reports it while the
// cursor remembers it (PR #51, CodeRabbit review round 13).
func TestPaperlessMovesPastAnOriginalThatKeepsFailing(t *testing.T) {
	t.Parallel()
	type poll struct {
		keys []string
		page int
		// outcome is "ok", "partial" or "whole" for a poll that fails as a
		// whole.
		outcome  string
		requests []string
	}
	for name, test := range map[string]struct {
		failure time.Duration
		polls   []poll
	}{
		"failing at the request limit": {paperlessRequestTimeout, []poll{
			{nil, 1, "whole", []string{"list -id 1", "download 101"}},
			{nil, 1, "whole", []string{"list id 1", "download 3"}},
			{[]string{"102", "103"}, 1, "partial", []string{"list -id 1", "download 102", "download 103", "download 101"}},
			{[]string{"7", "8"}, 2, "partial", []string{"list id 1", "download 7", "download 8", "download 3"}},
		}},
		"failing at once": {0, []poll{
			{[]string{"103", "102"}, 1, "partial", []string{"list -id 1", "download 101", "download 103", "download 102"}},
			{[]string{"7", "8"}, 1, "partial", []string{"list id 1", "download 3", "download 7", "download 8"}},
			{nil, 2, "partial", []string{"list -id 1", "download 101", "list id 1"}},
			{nil, 3, "partial", []string{"list id 2", "list -id 1"}},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 40, 64))
			imported := map[string]bool{}
			for id := 1; id <= 40; id++ {
				imported[strconv.Itoa(id)] = id != 3 && id != 7 && id != 8
			}
			for id := int64(101); id <= 103; id++ {
				inventory.add(id, 64)
			}
			// The first pending original of each pass keeps failing.
			inventory.setFailing("download 101", true)
			inventory.setFailing("download 3", true)
			// Each list takes 14.5 of the worker's 48 seconds and each other
			// download 4.
			slow := func(request string) time.Duration {
				switch {
				case strings.HasPrefix(request, "list "):
					return 14500 * time.Millisecond
				case request == "download 101" || request == "download 3":
					return test.failure
				}
				return 4 * time.Second
			}
			cursor := Cursor{Page: 1}
			for i, want := range test.polls {
				keys, next, err := inventory.pollFailing(t, inventory.timed(t, 48*time.Second, slow), cfg, cursor, imported)
				outcome := "ok"
				switch {
				case isPartial(err):
					outcome = "partial"
				case err != nil:
					outcome = "whole"
				}
				if outcome != want.outcome || !slices.Equal(keys, want.keys) || next.Page != want.page || !slices.Equal(inventory.seen(), want.requests) {
					t.Fatalf("poll %d: keys=%q cursor=%+v err=%v requests=%q", i+1, keys, next, err, inventory.seen())
				}
				cursor = next
			}
		})
	}
}

// The cursor remembers each failed original once, the one that failed last at
// the end, and forgets it once its download succeeds. An original that fails
// again goes after one that failed before it, so two that keep failing take
// turns while each poll has time for one download.
func TestPaperlessRemembersFailedOriginalsInTheOrderOfTheirFailure(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 30, 64))
	imported := map[string]bool{}
	for id := 1; id <= 30; id++ {
		imported[strconv.Itoa(id)] = id != 29 && id != 30
	}
	inventory.setFailing("download 29", true)
	inventory.setFailing("download 30", true)
	// Each list takes 2 of 36 seconds and each failing download runs into
	// the request limit, so a poll has time for one download.
	slow := func(request string) time.Duration {
		if strings.HasPrefix(request, "list ") {
			return 2 * time.Second
		}
		return paperlessRequestTimeout
	}
	cursor := Cursor{Page: 1}
	for poll, want := range []struct {
		requests []string
		failed   []int64
	}{
		{[]string{"list -id 1", "download 29"}, []int64{29}},
		{[]string{"list id 1", "list -id 1", "download 30"}, []int64{29, 30}},
		{[]string{"list -id 1", "download 29"}, []int64{30, 29}},
		{[]string{"list id 2", "list -id 1", "download 30"}, []int64{29, 30}},
	} {
		_, next, err := inventory.pollFailing(t, inventory.timed(t, 36*time.Second, slow), cfg, cursor, imported)
		if err == nil || !slices.Equal(inventory.seen(), want.requests) || !slices.Equal(next.PaperlessFailed, want.failed) {
			t.Fatalf("poll %d: cursor=%+v err=%v requests=%q", poll+1, next, err, inventory.seen())
		}
		cursor = next
	}
	inventory.setFailing("download 29", false)
	keys, cursor, err := inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
	if !isPartial(err) || !slices.Equal(keys, []string{"29"}) || !slices.Equal(cursor.PaperlessFailed, []int64{30}) {
		t.Fatalf("after 29 answered: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
}

// A sweep through a single page that starts over only past an original that
// keeps failing, which held the page before it was remembered, is where it
// was: a poll that only asked again for that original completed no work and
// fails as a whole, as it did while the original held the page, so the
// worker waits longer before each next poll instead of asking every minute.
// A single-page sweep that finished its page otherwise still counts beside a
// failure.
func TestPaperlessSweepOfOnePagePastAFailingOriginalIsNoWork(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	inventory.setFailing("download 2", true)
	start := Cursor{Page: 1, PaperlessSweepFirst: true, PaperlessFailed: []int64{2}, PaperlessSource: testPaperlessInstance(t, cfg)}
	keys, cursor, err := inventory.pollFailing(t, t.Context(), cfg, start, map[string]bool{"1": true, "3": true})
	want := start
	want.PaperlessSweepFirst, want.PaperlessFailing = false, paperlessReportSweeps
	if err == nil || isPartial(err) || len(keys) != 0 || !reflect.DeepEqual(cursor, want) || !slices.Equal(inventory.seen(), []string{"list id 1", "download 2", "list -id 1"}) {
		t.Fatalf("past a failing original: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
	inventory.setFailing("list -id 1", true)
	keys, cursor, err = inventory.pollFailing(t, inventory.timed(t, 48*time.Second, nil), cfg, Cursor{Page: 1, PaperlessSource: start.PaperlessSource}, map[string]bool{"1": true, "2": true, "3": true})
	if !isPartial(err) || len(keys) != 0 || cursor.Page != 1 || !slices.Equal(inventory.seen(), []string{"list -id 1", "list id 1"}) {
		t.Fatalf("beside a failing list: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
}

// A poll that failed as a whole kept the cursor it started from, turn
// included. An original that kept failing could use up the time of the pass
// that went first before the other pass downloaded anything: the same pass
// went first again with every poll, which came up to an hour apart, and the
// other pass's documents waited for as long as the original failed. A poll
// now hands on the turn also then, so the other pass goes first in the next
// poll and its document arrives, whichever pass the failing original is in.
// The poll remembers the failed original, which no longer holds its sweep
// page when it fails again.
func TestPaperlessPollThatFailsAsAWholeHandsOnTheTurn(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		// failing keeps failing; the other pass delivers delivered in the
		// second poll.
		failing, delivered string
		sweepFirst         bool
		first, second      []string
		page               int
	}{
		{"failing on the sweep's page", "5", "101", true,
			[]string{"list id 1", "download 5", "list -id 1"},
			[]string{"list -id 1", "download 101", "list id 1", "download 5"}, 2},
		{"failing among the newest documents", "101", "5", false,
			[]string{"list -id 1", "download 101", "list id 1"},
			[]string{"list id 1", "download 5", "list -id 1", "download 101"}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 20, 64))
			inventory.add(101, 64)
			imported := map[string]bool{}
			for id := 1; id <= 20; id++ {
				imported[strconv.Itoa(id)] = id != 5
			}
			inventory.setFailing("download "+test.failing, true)
			// Each list takes 7 of the worker's 48 seconds, the failing
			// download runs into the 15-second request limit and the others
			// take 8.
			slow := func(request string) time.Duration {
				switch {
				case strings.HasPrefix(request, "list "):
					return 7 * time.Second
				case request == "download "+test.failing:
					return 15 * time.Second
				}
				return 8 * time.Second
			}
			start := Cursor{Page: 1, PaperlessSweepFirst: test.sweepFirst}
			keys, cursor, err := inventory.pollFailing(t, inventory.timed(t, 48*time.Second, slow), cfg, start, imported)
			failing, parseErr := strconv.ParseInt(test.failing, 10, 64)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			want := start
			want.PaperlessSweepFirst = !test.sweepFirst
			want.PaperlessFailed, want.PaperlessFailing, want.PaperlessSource = []int64{failing}, paperlessReportSweeps, testPaperlessInstance(t, cfg)
			if err == nil || isPartial(err) || len(keys) != 0 || !reflect.DeepEqual(cursor, want) || !slices.Equal(inventory.seen(), test.first) {
				t.Fatalf("poll 1: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
			}
			keys, cursor, err = inventory.pollFailing(t, inventory.timed(t, 48*time.Second, slow), cfg, cursor, imported)
			if !isPartial(err) || !slices.Equal(keys, []string{test.delivered}) || cursor.Page != test.page || cursor.PaperlessSweepFirst != test.sweepFirst ||
				!slices.Equal(inventory.seen(), test.second) {
				t.Fatalf("poll 2: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
			}
		})
	}
}

// In its turn the sweep goes first with its share of five downloads. When the
// share cuts its page short, it also gets what the newest documents leave, as
// they get what the sweep leaves in theirs, and the poll returns the
// originals in the order of their download.
func TestPaperlessSweepGetsWhatTheNewestDocumentsLeaveInItsTurn(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 20, 64))
	imported := map[string]bool{}
	for id := 11; id <= 20; id++ {
		imported[strconv.Itoa(id)] = id != 19
	}
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 1, PaperlessSweepFirst: true}, imported)
	if !slices.Equal(keys, []string{"1", "2", "3", "4", "5", "19", "6", "7", "8", "9"}) || cursor.Page != 1 || cursor.PaperlessSweepFirst {
		t.Fatalf("the sweep's turn: keys=%q cursor=%+v requests=%q", keys, cursor, inventory.seen())
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if !slices.Equal(keys, []string{"10"}) || cursor.Page != 2 || !cursor.PaperlessSweepFirst {
		t.Fatalf("the newest documents' turn: keys=%q cursor=%+v requests=%q", keys, cursor, inventory.seen())
	}
}

// Each pass has room for one original of the largest size, so neither can
// starve the other.
func TestPaperlessSharesFitTheLargestOriginal(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 11, paperlessFileLimit))
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 1}, map[string]bool{})
	if !slices.Equal(keys, []string{"2", "1", "3"}) || cursor.Page != 1 {
		t.Fatalf("keys=%q cursor=%+v", keys, cursor)
	}
}

// A poll started downloads however little of the worker's time was left. One
// that ran out of it lost everything it had downloaded, and a slow Paperless
// could make every poll run out. Near its deadline a poll returns what it
// holds and keeps its place; with too little time it asks for nothing. Either
// way it reports that the turn of the pass that went first ran out of time
// (PR #51, CodeRabbit review round 10).
func TestPaperlessStopsBeforeItsDeadline(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	late, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	rows, cursor, err := Paperless(late, cfg, Cursor{Page: 1}, nil)
	if !errors.Is(err, errPaperlessNoTime) || isPartial(err) || len(rows) != 0 || cursor.Page != 1 || cursor.PaperlessSweepFirst || len(inventory.seen()) != 0 {
		t.Fatalf("rows=%q cursor=%+v err=%v requests=%q", candidateKeys(rows), cursor, err, inventory.seen())
	}
	// The first original takes six seconds; afterwards too little time is
	// left for another download.
	clock := inventory.timed(t, 25*time.Second, func(request string) time.Duration {
		if request == "download 1" {
			return 6 * time.Second
		}
		return 0
	})
	rows, cursor, err = Paperless(clock, cfg, Cursor{Page: 1}, nil)
	if !isPartial(err) || !errors.Is(err, errPaperlessNoTime) || !slices.Equal(paperlessKeys(t, cfg, rows), []string{"1"}) || cursor.Page != 1 || inventory.downloaded(2) != 0 {
		t.Fatalf("rows=%q cursor=%+v err=%v requests=%q", candidateKeys(rows), cursor, err, inventory.seen())
	}
}

// A poll checked its time only before a download and before the sweep's page
// list. It asked for the newest documents however little time was left, and
// after a gone sweep page it asked for the first page at once, although the
// gone page could have used up the time. Every list request now needs the
// request reserve; a poll without it returns what it holds, and a sweep that
// had to start over keeps its new start. A poll that could not make the
// download due in the turn of its first pass reports that the turn ran out of
// time (PR #51, CodeRabbit review rounds 10 and 11).
func TestPaperlessListsOnlyWithTimeLeft(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
	imported := map[string]bool{}
	for id := 1; id <= 11; id++ {
		imported[strconv.Itoa(id)] = true
	}
	// A poll that asks for nothing keeps the turn of the pass that goes first.
	clock := inventory.timed(t, 19*time.Second, nil)
	keys, cursor, err := inventory.pollFailing(t, clock, cfg, Cursor{Page: 2, PaperlessSweepFirst: true}, imported)
	if !errors.Is(err, errPaperlessNoTime) || isPartial(err) || len(keys) != 0 || cursor.Page != 2 || !cursor.PaperlessSweepFirst || len(inventory.seen()) != 0 {
		t.Errorf("too little time: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
	// The newest list uses up the time.
	clock = inventory.timed(t, 40*time.Second, func(request string) time.Duration {
		if request == "list -id 1" {
			return 25 * time.Second
		}
		return 0
	})
	keys, cursor, err = inventory.pollFailing(t, clock, cfg, Cursor{Page: 2}, imported)
	if !errors.Is(err, errPaperlessNoTime) || isPartial(err) || len(keys) != 0 || cursor.Page != 2 || !cursor.PaperlessSweepFirst || !slices.Equal(inventory.seen(), []string{"list -id 1"}) {
		t.Errorf("after a slow newest list: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
	// The gone sweep page uses up the time.
	clock = inventory.timed(t, 40*time.Second, func(request string) time.Duration {
		if request == "list id 5" {
			return 25 * time.Second
		}
		return 0
	})
	bound := Cursor{Page: 5, PaperlessPassed: []int64{3}, PaperlessSource: testPaperlessInstance(t, cfg)}
	keys, cursor = inventory.pollWith(t, clock, cfg, bound, imported)
	if !slices.Equal(keys, []string{"12"}) || cursor.Page != 1 || len(cursor.PaperlessPassed) != 0 || !slices.Equal(inventory.seen(), []string{"list -id 1", "download 12", "list id 5"}) {
		t.Fatalf("after a slow gone page: keys=%q cursor=%+v requests=%q", keys, cursor, inventory.seen())
	}
	// When the sweep goes first, the gone page took the time of its download:
	// the poll keeps the new start and reports the failure, as a partial poll
	// (PR #51, CodeRabbit review round 11).
	clock = inventory.timed(t, 40*time.Second, func(request string) time.Duration {
		if request == "list id 5" {
			return 25 * time.Second
		}
		return 0
	})
	bound.PaperlessSweepFirst = true
	keys, cursor, err = inventory.pollFailing(t, clock, cfg, bound, imported)
	if !isPartial(err) || !errors.Is(err, errPaperlessNoTime) || len(keys) != 0 || cursor.Page != 1 || len(cursor.PaperlessPassed) != 0 || cursor.PaperlessSweepFirst || !slices.Equal(inventory.seen(), []string{"list id 5"}) {
		t.Fatalf("after a slow gone page of a sweep that went first: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
}

// isPartial reports whether err is the failure of a poll that completed
// work before it.
func isPartial(err error) bool {
	var partial *PartialError
	return errors.As(err, &partial)
}

// The newest documents decided whether the sweep ran at all: a failing
// download of one new original failed the poll before the sweep read its
// page, so a repeatable failure there held back every other document. A
// failed original is now skipped for this poll while the newer ones still
// import, the sweep reads its page and moves on, and the poll returns what it
// completed with the failure. The next poll asks for the original again.
func TestPaperlessSweepGoesOnWhenANewestDocumentFails(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 25, 64))
	imported := map[string]bool{}
	for _, id := range []int{1, 2, 3, 4, 5, 16, 17, 18, 19, 20, 21, 22, 23} {
		imported[strconv.Itoa(id)] = true
	}
	inventory.setFailing("download 24", true)
	keys, cursor, err := inventory.pollFailing(t, t.Context(), cfg, Cursor{Page: 1}, imported)
	if !isPartial(err) || !slices.Equal(keys, []string{"25", "6", "7", "8", "9", "10"}) || cursor.Page != 2 || !slices.Contains(inventory.seen(), "download 24") {
		t.Fatalf("failing poll: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
	inventory.setFailing("download 24", false)
	// The sweep goes first in this poll.
	keys, cursor, err = inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
	if err != nil || !slices.Equal(keys, []string{"11", "12", "13", "14", "15", "24"}) || cursor.Page != 3 {
		t.Fatalf("next poll: keys=%q cursor=%+v err=%v", keys, cursor, err)
	}
}

// A failing list of the newest documents failed the poll before the sweep
// read its page. The sweep goes on, and the next poll lists the newest
// documents again.
func TestPaperlessSweepGoesOnWhenTheNewestListFails(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
	imported := map[string]bool{}
	inventory.setFailing("list -id 1", true)
	keys, cursor, err := inventory.pollFailing(t, t.Context(), cfg, Cursor{Page: 1}, imported)
	if !isPartial(err) || !slices.Equal(keys, []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}) || cursor.Page != 2 {
		t.Fatalf("failing poll: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
	inventory.setFailing("list -id 1", false)
	keys, cursor, err = inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
	if err != nil || !slices.Equal(keys, []string{"11", "12"}) || cursor.Page != 1 {
		t.Fatalf("next poll: keys=%q cursor=%+v err=%v", keys, cursor, err)
	}
}

// A failing newest original stopped the newest documents when it used up
// their time (a download that runs into the request timeout) or their
// downloads (several failing originals), and the sweep held on the failed
// document's page, so the newer documents were not asked for as long as it
// failed. What the poll has left after the sweep now goes to the newest
// documents, newest first, also when the sweep's page list fails; a failed
// original is asked for once per poll, and again by the next poll.
func TestPaperlessNewestDocumentsAfterAFailureStillDownload(t *testing.T) {
	t.Parallel()
	fast := []string{"download 6", "download 7", "download 8", "download 9", "download 10"}
	for name, test := range map[string]struct {
		last     int64
		imported int
		failing  []string
		cost     time.Duration
		keys     []string
		retried  []string
	}{
		"slow failure":       {14, 9, []string{"download 10"}, paperlessRequestTimeout, []string{"14", "13", "12", "11"}, []string{"10"}},
		"five fast failures": {15, 5, fast, 0, []string{"15", "14", "13", "12", "11"}, []string{"6", "7", "8", "9", "10"}},
		"five fast failures and a failing page list": {15, 5, append(slices.Clone(fast), "list id 1"), 0, []string{"15", "14", "13", "12", "11"}, []string{"6", "7", "8", "9", "10"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, test.last, 64))
			imported := map[string]bool{}
			for id := 1; id <= test.imported; id++ {
				imported[strconv.Itoa(id)] = true
			}
			for _, request := range test.failing {
				inventory.setFailing(request, true)
			}
			// The worker gives a poll 48 seconds.
			clock := inventory.timed(t, 48*time.Second, func(request string) time.Duration {
				if slices.Contains(test.failing, request) {
					return test.cost
				}
				return 0
			})
			keys, cursor, err := inventory.pollFailing(t, clock, cfg, Cursor{Page: 1}, imported)
			requests := inventory.seen()
			if !isPartial(err) || !slices.Equal(keys, test.keys) || cursor.Page != 1 || len(slices.Compact(slices.Sorted(slices.Values(requests)))) != len(requests) {
				t.Fatalf("failing poll: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, requests)
			}
			for _, request := range test.failing {
				if !slices.Contains(requests, request) {
					t.Fatalf("failing poll did not ask for %s: requests=%q", request, requests)
				}
				inventory.setFailing(request, false)
			}
			clock = inventory.timed(t, 48*time.Second, nil)
			keys, cursor, err = inventory.pollFailing(t, clock, cfg, cursor, imported)
			if err != nil || !slices.Equal(keys, test.retried) || cursor.Page != 2 {
				t.Fatalf("next poll: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
			}
		})
	}
}

// One large original among the newest documents used up their 15 MiB share,
// so the newest documents after it waited until the sweep reached their
// page. While the worker could not store that original, for want of room in
// the storage quota, the sweep stayed on the page that lists it, and they
// waited as long. Whenever their own pass is cut short, not only after a
// failed download, the newest documents now also get what the poll has left
// after the sweep, newest first.
func TestPaperlessNewestDocumentsAfterALargeOriginalStillDownload(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 25, 64))
	inventory.add(16, 6<<20)
	imported := map[string]bool{}
	for id := 1; id <= 20; id++ {
		imported[strconv.Itoa(id)] = id != 16
	}
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 2}, imported)
	if !slices.Equal(keys, []string{"16", "25", "24", "23", "22", "21"}) || cursor.Page != 3 {
		t.Fatalf("keys=%q cursor=%+v requests=%q", keys, cursor, inventory.seen())
	}
}

// A failure of the sweep, of its page list or of one of its originals,
// failed the poll and dropped the newest documents the poll had downloaded.
// They are kept, and so is the rest of the sweep page; a page that lists a
// failed original stays the sweep's page. The newest documents, cut short by
// their five downloads, also get what the sweep leaves: all of its share when
// its page list fails.
func TestPaperlessKeepsWhatItDownloadedWhenTheSweepFails(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		failing string
		keys    []string
	}{
		"page list": {"list id 1", []string{"3", "4", "5", "6", "7", "12", "11", "10", "9", "8"}},
		"original":  {"download 8", []string{"3", "4", "5", "6", "7", "1", "2", "9", "10"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
			inventory.setFailing(test.failing, true)
			keys, cursor, err := inventory.pollFailing(t, t.Context(), cfg, Cursor{Page: 1}, map[string]bool{})
			if !isPartial(err) || !slices.Equal(keys, test.keys) || cursor.Page != 1 {
				t.Fatalf("keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
			}
		})
	}
}

// A poll whose failing newest original used up its time must not return what
// it holds as a poll that succeeded: the failure comes with it. Without
// completed work the failure comes with the cursor the poll started from, in
// which the turn of its passes is handed on and the failed original is
// remembered.
func TestPaperlessReturnsAFailureThatUsedUpItsTime(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	inventory.setFailing("download 2", true)
	slow := func(request string) time.Duration {
		if request == "download 2" {
			return 25 * time.Second
		}
		return 0
	}
	clock := inventory.timed(t, 40*time.Second, slow)
	keys, cursor, err := inventory.pollFailing(t, clock, cfg, Cursor{Page: 1}, map[string]bool{})
	if !isPartial(err) || !slices.Equal(keys, []string{"1"}) || cursor.Page != 1 || !slices.Equal(inventory.seen(), []string{"list -id 1", "download 1", "download 2"}) {
		t.Fatalf("with work: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
	clock = inventory.timed(t, 40*time.Second, slow)
	start := Cursor{Page: 1}
	keys, cursor, err = inventory.pollFailing(t, clock, cfg, start, map[string]bool{"1": true})
	want := Cursor{Page: 1, PaperlessSweepFirst: true, PaperlessFailed: []int64{2}, PaperlessFailing: paperlessReportSweeps, PaperlessSource: testPaperlessInstance(t, cfg)}
	if err == nil || isPartial(err) || len(keys) != 0 || !reflect.DeepEqual(cursor, want) {
		t.Fatalf("without work: keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
}

// A sweep page whose documents were all imported moves the sweep on beside a
// failing newest original: the failure comes with the new page and no rows.
func TestPaperlessMovesTheSweepOnBesideAFailure(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 15, 64))
	imported := map[string]bool{}
	for id := 1; id <= 14; id++ {
		imported[strconv.Itoa(id)] = true
	}
	inventory.setFailing("download 15", true)
	keys, cursor, err := inventory.pollFailing(t, t.Context(), cfg, Cursor{Page: 1}, imported)
	if !isPartial(err) || len(keys) != 0 || cursor.Page != 2 {
		t.Fatalf("keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
}

// A failure to look up the source's import receipts failed the poll as a
// whole, also after a pass had downloaded originals or the sweep had finished
// or restarted its page: the worker kept the cursor the poll started from, and
// the next poll downloaded the same originals again. The poll now ends its
// requests there and returns what it completed with the failure; without
// completed work, it still fails as a whole.
func TestPaperlessKeepsWhatItCompletedWhenAnImportLookupFails(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		// imported documents are 1 to imported; the lookup numbered failing
		// fails.
		imported, failing int
		start             Cursor
		keys, requests    []string
		page              int
		partial           bool
	}{
		"the sweep's, after the newest documents downloaded": {0, 2, Cursor{Page: 1},
			[]string{"3", "4", "5", "6", "7"}, []string{"list -id 1", "download 3", "download 4", "download 5", "download 6", "download 7", "list id 1"}, 1, true},
		"the newest documents', after the sweep finished its page": {10, 2, Cursor{Page: 1, PaperlessSweepFirst: true},
			nil, []string{"list id 1", "list -id 1"}, 2, true},
		"the newest documents' second, after the sweep finished its page": {5, 3, Cursor{Page: 1},
			[]string{"6", "7", "8", "9", "10"}, []string{"list -id 1", "download 6", "download 7", "download 8", "download 9", "download 10", "list id 1"}, 2, true},
		"the sweep's, after it started over": {0, 1, Cursor{Page: 5, PaperlessSweepFirst: true, PaperlessPassed: []int64{3}},
			nil, []string{"list id 5", "list id 1"}, 1, true},
		"the first, before any work": {0, 1, Cursor{Page: 2},
			nil, []string{"list -id 1"}, 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
			instance := testPaperlessInstance(t, cfg)
			start := test.start
			start.PaperlessSource = instance
			lookups := 0
			rows, cursor, err := Paperless(t.Context(), cfg, start, func(keys []string) (map[string]bool, error) {
				lookups++
				if lookups == test.failing {
					return nil, errors.New("import receipts unavailable")
				}
				known := map[string]bool{}
				for _, key := range keys {
					id, _ := paperlessKeyID(key, instance)
					n, _ := strconv.Atoi(id)
					known[key] = n <= test.imported
				}
				return known, nil
			})
			keys := paperlessKeys(t, cfg, rows)
			want := start
			want.PaperlessSweepFirst = !start.PaperlessSweepFirst
			switch {
			case err == nil || isPartial(err) != test.partial || !slices.Equal(keys, test.keys) || !slices.Equal(inventory.seen(), test.requests):
			case test.partial && (cursor.Page != test.page || cursor.PaperlessSweepFirst != want.PaperlessSweepFirst || test.page == 1 && len(cursor.PaperlessPassed) != 0):
			case !test.partial && !reflect.DeepEqual(cursor, want):
			default:
				return
			}
			t.Fatalf("keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
		})
	}
}

// A failed import lookup in a later pass dropped what an earlier pass of the
// poll had downloaded: the poll failed as a whole, and the next poll
// downloaded the same originals again. The poll now returns them for the
// worker's import checks, and its cursor moves the sweep only past a page
// whose documents were all looked up and handled: every document that the
// poll did not download comes with the next poll, and none is downloaded
// twice.
func TestPaperlessLeavesNothingBehindWhenALaterImportLookupFails(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		// pending lists the documents that the source has not imported; the
		// lookup numbered failing fails in the first poll.
		pending []int64
		failing int
		start   Cursor
		// keys and page are what the first poll returns, then is the second
		// poll's keys.
		keys []string
		page int
		then []string
	}{
		"the sweep's, after the newest documents downloaded": {[]int64{3, 5, 36, 38}, 2, Cursor{Page: 1},
			[]string{"36", "38"}, 1, []string{"3", "5"}},
		"the newest documents', after the sweep finished its page": {[]int64{3, 5, 36, 38}, 2, Cursor{Page: 1, PaperlessSweepFirst: true},
			[]string{"3", "5"}, 2, []string{"36", "38"}},
		"the newest documents', after the sweep's share cut its page short": {[]int64{1, 2, 3, 4, 5, 6, 7, 36, 38}, 2, Cursor{Page: 1, PaperlessSweepFirst: true},
			[]string{"1", "2", "3", "4", "5"}, 1, []string{"36", "38", "6", "7"}},
		"the newest documents' second, after the sweep finished its page": {[]int64{3, 5, 31, 32, 33, 34, 35, 36, 37}, 3, Cursor{Page: 1},
			[]string{"31", "32", "33", "34", "35", "3", "5"}, 2, []string{"36", "37"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 40, 64))
			instance := testPaperlessInstance(t, cfg)
			imported := map[string]bool{}
			for id := int64(1); id <= 40; id++ {
				imported[strconv.FormatInt(id, 10)] = !slices.Contains(test.pending, id)
			}
			start := test.start
			start.PaperlessSource = instance
			lookups := 0
			rows, cursor, err := Paperless(t.Context(), cfg, start, func(keys []string) (map[string]bool, error) {
				lookups++
				if lookups == test.failing {
					return nil, errors.New("import receipts unavailable")
				}
				known := map[string]bool{}
				for _, key := range keys {
					id, _ := paperlessKeyID(key, instance)
					known[key] = imported[id]
				}
				return known, nil
			})
			keys := paperlessKeys(t, cfg, rows)
			if !isPartial(err) || !slices.Equal(keys, test.keys) || cursor.Page != test.page || cursor.PaperlessSweepFirst == start.PaperlessSweepFirst {
				t.Errorf("failing poll: keys=%q page=%d sweep first=%v err=%v", keys, cursor.Page, cursor.PaperlessSweepFirst, err)
			}
			// The worker stores what the poll returned, and its cursor.
			for _, key := range keys {
				imported[key] = true
			}
			if then, _ := inventory.poll(t, cfg, cursor, imported); !slices.Equal(then, test.then) {
				t.Errorf("next poll: keys=%q", then)
			}
			for id := int64(1); id <= 40; id++ {
				want := 0
				if slices.Contains(test.pending, id) {
					want = 1
				}
				if got := inventory.downloaded(id); got != want {
					t.Errorf("document %d downloaded %d times, want %d", id, got, want)
				}
			}
		})
	}
}

// A listed document whose original answered 404 was rejected for good,
// although Paperless may serve it later, for example once it has stored it.
// It is skipped until the sweep has been through all tagged documents, then
// tried again.
func TestPaperlessRetriesAGoneOriginalOncePerSweep(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 25, 64))
	imported := map[string]bool{}
	for id := 1; id <= 25; id++ {
		imported[strconv.Itoa(id)] = id != 24
	}
	inventory.setGone(24, true)
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 1}, imported)
	if !slices.Equal(keys, []string{"24 rejected: paperless document original not found"}) || slices.Contains(cursor.PaperlessRejected, 24) || !slices.Equal(cursor.PaperlessPassed, []int64{24}) || cursor.Page != 2 {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	// The newest documents include it on every poll; the rest of the sweep
	// does not download it again.
	for _, page := range []int{3, 1} {
		keys, cursor = inventory.poll(t, cfg, cursor, imported)
		if len(keys) != 0 || cursor.Page != page || inventory.downloaded(24) != 1 {
			t.Fatalf("poll to page %d keys=%q cursor=%+v downloads=%d", page, keys, cursor, inventory.downloaded(24))
		}
	}
	if len(cursor.PaperlessPassed) != 0 {
		t.Fatalf("the finished sweep still passes over %v", cursor.PaperlessPassed)
	}
	inventory.setGone(24, false)
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if !slices.Equal(keys, []string{"24"}) || inventory.downloaded(24) != 2 {
		t.Fatalf("after the sweep keys=%q cursor=%+v", keys, cursor)
	}
}

// paperlessRetry undoes the import that a poll recorded for document id and
// tells the cursor about it, as the worker does for an original that the
// storage quota had no room for.
func paperlessRetry(t *testing.T, inventory *paperlessInventory, cfg Config, imported map[string]bool, cursor *Cursor, id int64) {
	t.Helper()
	delete(imported, strconv.FormatInt(id, 10))
	cursor.RetryPaperless(strconv.FormatInt(id, 10) + "/" + testPaperlessInstance(t, cfg) + inventory.revision(id))
}

// An original that the worker could not store, for want of room in the
// storage quota, must be downloaded again. The newest documents do so while
// it is one of them; the sweep did so only once it came round again, as it
// moved past the page that lists it. The worker now takes that move back:
// the sweep stays on the page, with the documents it passed before.
func TestPaperlessSweepStaysOnThePageOfAnOriginalNotStored(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 15, 64))
	imported := map[string]bool{}
	for id := 1; id <= 14; id++ {
		imported[strconv.Itoa(id)] = true
	}
	instance := testPaperlessInstance(t, cfg)
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 2, PaperlessPassed: []int64{3}, PaperlessSource: instance}, imported)
	if !slices.Equal(keys, []string{"15"}) || cursor.Page != 1 || len(cursor.PaperlessPassed) != 0 {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	// The last page was finished and the sweep started over; 15 is listed
	// on that page.
	paperlessRetry(t, inventory, cfg, imported, &cursor, 15)
	if cursor.Page != 2 || !slices.Equal(cursor.PaperlessPassed, []int64{3}) || len(cursor.PaperlessRejected) != 0 {
		t.Fatalf("after the retry cursor=%+v", cursor)
	}
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if !slices.Equal(keys, []string{"15"}) || inventory.downloaded(15) != 2 || cursor.Page != 1 || len(cursor.PaperlessPassed) != 0 {
		t.Fatalf("second poll keys=%q downloads of 15=%d cursor=%+v", keys, inventory.downloaded(15), cursor)
	}
}

// A sweep that started over because its page was gone keeps that start: it
// stays on the first page, not on the gone one.
func TestPaperlessSweepStaysOnTheFirstPageAfterItsPageWasGone(t *testing.T) {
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
	paperlessRetry(t, inventory, cfg, imported, &cursor, 1)
	if cursor.Page != 1 {
		t.Fatalf("after the retry cursor=%+v", cursor)
	}
}

// One of the newest originals that the sweep's page does not list leaves the
// sweep's move as it is: the newest documents download it again, and the
// sweep reaches its page later. A cursor that a poll gets back holds no move
// of the poll before.
func TestPaperlessSweepMovesOnBesideANewestOriginalNotStored(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 20, 64))
	imported := map[string]bool{}
	keys, cursor := inventory.poll(t, cfg, Cursor{Page: 1}, imported)
	if !slices.Equal(keys, []string{"11", "12", "13", "14", "15", "1", "2", "3", "4", "5"}) || cursor.Page != 1 {
		t.Fatalf("first poll keys=%q cursor=%+v", keys, cursor)
	}
	// The sweep goes first in this poll.
	keys, cursor = inventory.poll(t, cfg, cursor, imported)
	if !slices.Equal(keys, []string{"6", "7", "8", "9", "10", "16", "17", "18", "19", "20"}) || cursor.Page != 2 {
		t.Fatalf("second poll keys=%q cursor=%+v", keys, cursor)
	}
	paperlessRetry(t, inventory, cfg, imported, &cursor, 16)
	if cursor.Page != 2 {
		t.Fatalf("after the retry of 16 cursor=%+v", cursor)
	}
	inventory.setFailing("list id 2", true)
	keys, cursor, err := inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
	if !isPartial(err) || !slices.Equal(keys, []string{"16"}) || inventory.downloaded(16) != 2 || cursor.Page != 2 {
		t.Fatalf("third poll keys=%q cursor=%+v err=%v", keys, cursor, err)
	}
	paperlessRetry(t, inventory, cfg, imported, &cursor, 8)
	if cursor.Page != 2 {
		t.Fatalf("a retry of the poll before moved the sweep: cursor=%+v", cursor)
	}
}

// Every import receipt counted as an import, from the source's move to
// another Paperless instance on. Receipts by document id alone, which images
// before this one wrote, named no instance: a source pointed at another
// instance on its upgrade counted them for documents that the same ids name
// there, and never downloaded those. Keys now name their instance, only
// receipts of the current one count, a cursor that names no instance keeps
// neither document list, and after a move the sweep starts over without the
// old instance's lists.
func TestPaperlessStartsAfreshForAnotherInstance(t *testing.T) {
	t.Parallel()
	// Receipts by document id alone, as images before this one wrote them.
	receipts := map[string]bool{"1": true, "2": true}
	poll := func(cfg Config, cursor Cursor) ([]string, Cursor) {
		t.Helper()
		rows, next, err := Paperless(t.Context(), cfg, cursor, func(keys []string) (map[string]bool, error) {
			known := map[string]bool{}
			for _, key := range keys {
				known[key] = receipts[key]
			}
			return known, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Rejected == "" {
				receipts[row.Key] = true
			}
		}
		return paperlessKeys(t, cfg, rows), next
	}
	_, old := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	// Document 9 is not listed, so only the instance can clear it from the
	// failed ones.
	keys, cursor := poll(old, Cursor{Page: 1, PaperlessRejected: []int64{3}, PaperlessPassed: []int64{2}, PaperlessFailed: []int64{9}})
	if !slices.Equal(keys, []string{"1", "2", "3"}) || cursor.PaperlessSource != testPaperlessInstance(t, old) || len(cursor.PaperlessRejected) != 0 || len(cursor.PaperlessPassed) != 0 || len(cursor.PaperlessFailed) != 0 {
		t.Fatalf("cursor without an instance: keys=%q cursor=%+v", keys, cursor)
	}
	if keys, cursor = poll(old, cursor); len(keys) != 0 {
		t.Fatalf("after the verification keys=%q", keys)
	}
	_, moved := newPaperlessInventory(t, paperlessSizes(1, 3, 64))
	cursor.Page, cursor.PaperlessRejected, cursor.PaperlessPassed, cursor.PaperlessFailed = 7, []int64{3}, []int64{1}, []int64{9}
	keys, cursor = poll(moved, cursor)
	if !slices.Equal(keys, []string{"1", "2", "3"}) || cursor.PaperlessSource != testPaperlessInstance(t, moved) || len(cursor.PaperlessRejected) != 0 || len(cursor.PaperlessPassed) != 0 || len(cursor.PaperlessFailed) != 0 || cursor.Page != 1 {
		t.Fatalf("moved keys=%q cursor=%+v", keys, cursor)
	}
	// What it imported from the new instance counts from then on.
	if keys, _ = poll(moved, cursor); len(keys) != 0 {
		t.Fatalf("after the move keys=%q", keys)
	}
}

// A key names the document, its instance and its revision,
// "<id>/<instance digest>/<revision>". The source is asked only about keys
// of the current instance; the original is downloaded by its id, and the
// cursor remembers a passed document by its id from a key of any form.
func TestPaperlessKeysNameTheInstance(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 2, 64))
	instance := testPaperlessInstance(t, cfg)
	var asked []string
	rows, _, err := Paperless(t.Context(), cfg, Cursor{Page: 1, PaperlessSource: instance}, func(keys []string) (map[string]bool, error) {
		asked = append(asked, keys...)
		// A receipt by id alone does not answer for this instance.
		return map[string]bool{"1": true}, nil
	})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"1/" + instance + inventory.revision(1), "2/" + instance + inventory.revision(2)}) || inventory.downloaded(1) != 1 || inventory.downloaded(2) != 1 {
		t.Fatalf("rows=%q err=%v", candidateKeys(rows), err)
	}
	if len(asked) == 0 || slices.ContainsFunc(asked, func(key string) bool {
		_, rest, _ := strings.Cut(key, "/")
		return !strings.HasPrefix(rest, instance+"/")
	}) {
		t.Fatalf("asked for %q", asked)
	}
	var cursor Cursor
	cursor.PassPaperless("8/" + instance + "/1764579600123456")
	cursor.PassPaperless("8/" + instance)
	cursor.PassPaperless("9")
	if !slices.Equal(cursor.PaperlessPassed, []int64{8, 9}) {
		t.Fatalf("cursor %+v", cursor)
	}
	for _, key := range []string{"42/" + instance + "/1764579600123456", "42/" + instance, "42"} {
		if PaperlessDocumentKey(key) != "42" {
			t.Fatalf("the document key of %q is %q", key, PaperlessDocumentKey(key))
		}
	}
}

// A key names the revision by the time of the document's last change in
// microseconds since 1970, so the same time in another zone names the same
// revision. A document listed without that time in RFC 3339 form keeps the
// key without a revision; since round 12 of the PR #51 review the poll
// reports that as a partial poll, with the same candidates.
func TestPaperlessKeysNameTheRevision(t *testing.T) {
	t.Parallel()
	modified := []string{`"2026-12-01T10:00:00.123456+01:00"`, `"2026-12-01T09:00:00.123456Z"`, `"2026-12-01T10:00:00+01:00"`, `null`, `""`, `"2026-12-01 09:00:00"`, `1764579600`, `{"at":"2026-12-01"}`}
	var list strings.Builder
	list.WriteString(`{"next":null,"results":[`)
	for i, value := range modified {
		fmt.Fprintf(&list, `{"id":%d,"original_file_name":"%d.pdf","modified":%s},`, i+1, i+1, value)
	}
	fmt.Fprintf(&list, `{"id":%d,"original_file_name":"%d.pdf"}]}`, len(modified)+1, len(modified)+1)
	cfg := paperlessTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/documents/":
			_, _ = io.WriteString(w, list.String())
		case strings.HasSuffix(r.URL.Path, "/download/"):
			_, _ = io.WriteString(w, "%PDF-1.4\noriginal\n")
		default:
			http.NotFound(w, r)
		}
	})
	instance := testPaperlessInstance(t, cfg)
	rows, _, err := Paperless(t.Context(), cfg, Cursor{Page: 1}, nil)
	revision := func(at time.Time) string { return "/" + strconv.FormatInt(at.UnixMicro(), 10) }
	same := revision(time.Date(2026, 12, 1, 9, 0, 0, 123456000, time.UTC))
	want := []string{"1/" + instance + same, "2/" + instance + same, "3/" + instance + revision(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))}
	for id := len(modified) - 4; id <= len(modified)+1; id++ {
		want = append(want, strconv.Itoa(id)+"/"+instance)
	}
	var partial *PartialError
	if !errors.As(err, &partial) || !errors.Is(err, errPaperlessNoRevision) || !slices.Equal(candidateKeys(rows), want) {
		t.Fatalf("keys=%q err=%v, want %q", candidateKeys(rows), err, want)
	}
}

// A document that Paperless lists without a readable time of its last change
// has a key without a revision, so a later change of its original would pass
// unnoticed, and the source showed ready (PR #51, CodeRabbit review round
// 12). The poll now reports that as a failure while its other work stands:
// such a document that was imported is not downloaded again, a new one is,
// and the sweep moves on.
func TestPaperlessReportsADocumentListedWithoutARevision(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var downloads []string
	cfg := paperlessTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/documents/":
			_, _ = io.WriteString(w, `{"next":"https://paperless.invalid/api/documents/?page=2","results":[{"id":1,"original_file_name":"1.pdf"},{"id":2,"original_file_name":"2.pdf","modified":"2026-12-01T10:00:00.123456+01:00"}]}`)
		case strings.HasSuffix(r.URL.Path, "/download/"):
			mu.Lock()
			downloads = append(downloads, r.URL.Path)
			mu.Unlock()
			_, _ = io.WriteString(w, "%PDF-1.4\noriginal\n")
		default:
			http.NotFound(w, r)
		}
	})
	instance := testPaperlessInstance(t, cfg)
	imported := func([]string) (map[string]bool, error) {
		return map[string]bool{"1/" + instance: true}, nil
	}
	rows, cursor, err := Paperless(t.Context(), cfg, Cursor{Page: 1}, imported)
	want := []string{"2/" + instance + "/" + strconv.FormatInt(time.Date(2026, 12, 1, 9, 0, 0, 123456000, time.UTC).UnixMicro(), 10)}
	var partial *PartialError
	if !errors.As(err, &partial) || !errors.Is(err, errPaperlessNoRevision) || !slices.Equal(candidateKeys(rows), want) || cursor.Page != 2 {
		t.Fatalf("keys=%q cursor=%+v err=%v, want keys %q on page 2", candidateKeys(rows), cursor, err, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(downloads, []string{"/api/documents/2/download/"}) {
		t.Fatalf("downloads %q", downloads)
	}
}

// A document listed without a revision set the failure of the poll, so a
// poll that downloaded nothing and whose sweep did not move, here because
// the slow list of the newest documents left no time for the sweep, failed
// as a whole: the worker kept its cursor and waited the growing delay of
// failed polls, up to an hour, before the next poll (PR #51, found while
// fixing CodeRabbit review round 12). Such a document now fails no poll: the
// poll is partial, with the cursor it reached.
func TestPaperlessDocumentWithoutARevisionFailsNoPoll(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
	inventory.setUnrevised(12, true)
	imported := map[string]bool{}
	for id := 1; id <= 12; id++ {
		imported[strconv.Itoa(id)] = true
	}
	clock := inventory.timed(t, 40*time.Second, func(request string) time.Duration {
		if request == "list -id 1" {
			return 25 * time.Second
		}
		return 0
	})
	keys, cursor, err := inventory.pollFailing(t, clock, cfg, Cursor{Page: 2}, imported)
	if !isPartial(err) || !errors.Is(err, errPaperlessNoRevision) || len(keys) != 0 || cursor.Page != 2 || !cursor.PaperlessSweepFirst || !slices.Equal(inventory.seen(), []string{"list -id 1"}) {
		t.Fatalf("keys=%q cursor=%+v err=%v requests=%q", keys, cursor, err, inventory.seen())
	}
}

// A poll reported a document listed without a revision only when it listed
// the document, so with the document on the first of two pages the source
// showed input_failed on the poll that read that page and ready on the next,
// and each return to input_failed notified the approving admin anew (PR #51,
// CodeRabbit review round 13). The report now holds from page to page until
// a sweep through all tagged documents has ended without listing such a
// document.
func TestPaperlessKeepsReportingADocumentWithoutARevisionAcrossTheSweep(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
	inventory.setUnrevised(1, true)
	imported := map[string]bool{}
	for id := 1; id <= 12; id++ {
		imported[strconv.Itoa(id)] = true
	}
	cursor := Cursor{Page: 1}
	for poll, want := range []struct {
		page     int
		reported bool
	}{
		{2, true},  // page 1 lists the document without a revision
		{1, true},  // page 2 ends the sweep that listed it
		{2, true},  // the next sweep lists it again
		{1, true},  // and ends
		{2, true},  // page 1 lists it with a revision now
		{1, false}, // a sweep ended without listing a document without one
	} {
		if poll == 4 {
			inventory.setUnrevised(1, false)
		}
		var err error
		_, cursor, err = inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
		reported := isPartial(err) && errors.Is(err, errPaperlessNoRevision)
		if reported != want.reported || !reported && err != nil || cursor.Page != want.page {
			t.Fatalf("poll %d: cursor=%+v err=%v, want page %d and reported=%v", poll+1, cursor, err, want.page, want.reported)
		}
	}
}

// A poll reported an original that keeps failing only when it asked for it
// again, so with the original on the first of two sweep pages the source
// showed input_failed on the poll that read that page and ready on the next,
// and each return to input_failed notified the approving admin anew (PR #51,
// found while fixing CodeRabbit review round 13). The report now holds from
// page to page while the cursor remembers the original, until a sweep has
// ended without a failed download: it ends once the original comes, or after
// the sweep's end once Paperless no longer lists it.
func TestPaperlessKeepsReportingAnOriginalThatKeepsFailingAcrossTheSweep(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"the original comes", "the document is untagged"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
			inventory.setFailing("download 1", true)
			imported := map[string]bool{}
			for id := 2; id <= 12; id++ {
				imported[strconv.Itoa(id)] = true
			}
			cursor := Cursor{Page: 1}
			for poll, want := range []struct {
				page    int
				outcome string
			}{
				{1, "whole"},   // the failed original holds page 1
				{2, "partial"}, // asked for again and failed: page 1 is done
				{1, "partial"}, // page 2 ends the sweep, the original is reported
				{2, "partial"},
				{1, "partial"},
			} {
				var err error
				_, cursor, err = inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
				outcome := "ok"
				switch {
				case isPartial(err):
					outcome = "partial"
				case err != nil:
					outcome = "whole"
				}
				if outcome != want.outcome || cursor.Page != want.page {
					t.Fatalf("poll %d: cursor=%+v err=%v, want page %d and outcome %s", poll+1, cursor, err, want.page, want.outcome)
				}
			}
			if end == "the original comes" {
				inventory.setFailing("download 1", false)
				keys, next, err := inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
				if err != nil || !slices.Equal(keys, []string{"1"}) || next.Page != 2 || len(next.PaperlessFailed) != 0 {
					t.Fatalf("after the original came: keys=%q cursor=%+v err=%v", keys, next, err)
				}
				return
			}
			inventory.remove(1)
			_, cursor, err := inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
			if !isPartial(err) || !errors.Is(err, errPaperlessStillFailing) || cursor.Page != 2 {
				t.Fatalf("in the sweep after the document was untagged: cursor=%+v err=%v", cursor, err)
			}
			_, cursor, err = inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
			if err != nil || cursor.Page != 1 || cursor.PaperlessFailing != 0 {
				t.Fatalf("after the sweep without the document ended: cursor=%+v err=%v", cursor, err)
			}
		})
	}
}

// What a poll listed without a revision counts also when the poll fails as a
// whole, which ends no sweep, and when the worker takes back a sweep's move
// into the next sweep, the sweep it ended has not ended.
func TestPaperlessUnrevisedCountFollowsTheSweep(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 12, 64))
	instance := testPaperlessInstance(t, cfg)
	imported := map[string]bool{}
	for id := 1; id <= 12; id++ {
		imported[strconv.Itoa(id)] = true
	}
	// The newest documents list document 12 without a revision; the sweep's
	// page fails, so the poll completes no work and fails as a whole.
	inventory.setUnrevised(12, true)
	inventory.setFailing("list id 2", true)
	_, cursor, err := inventory.pollFailing(t, t.Context(), cfg, Cursor{Page: 2}, imported)
	if err == nil || isPartial(err) || cursor.Page != 2 || cursor.PaperlessUnrevised != paperlessReportSweeps {
		t.Fatalf("failed poll: cursor=%+v err=%v", cursor, err)
	}
	// The next poll ends the sweep on page 2 and counts one end off.
	inventory.setUnrevised(12, false)
	inventory.setFailing("list id 2", false)
	_, cursor, err = inventory.pollFailing(t, t.Context(), cfg, cursor, imported)
	if !isPartial(err) || !errors.Is(err, errPaperlessNoRevision) || cursor.Page != 1 || cursor.PaperlessUnrevised != 1 {
		t.Fatalf("poll that ends the sweep: cursor=%+v err=%v", cursor, err)
	}
	// The worker could not store an original of page 2: the sweep stays on
	// the page, and its end is taken back with it.
	cursor.RetryPaperless("11/" + instance + inventory.revision(11))
	if cursor.Page != 2 || cursor.PaperlessUnrevised != paperlessReportSweeps {
		t.Fatalf("after the move was taken back: cursor=%+v", cursor)
	}
}

// The instance is told by its normalized address, never by its credentials.
func TestPaperlessInstanceNormalizesTheAddress(t *testing.T) {
	t.Parallel()
	instance := func(raw string) string {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return paperlessInstance(u)
	}
	want := instance("https://paperless.example")
	for _, raw := range []string{"https://PAPERLESS.example/", "HTTPS://paperless.example:443", "https://user:secret@paperless.example"} {
		if instance(raw) != want {
			t.Errorf("%s names another instance", raw)
		}
	}
	for _, raw := range []string{"https://paperless.example:8443", "https://archive.example", "https://paperless.example/archive"} {
		if instance(raw) == want {
			t.Errorf("%s names the same instance", raw)
		}
	}
}

// The source's cursor column allows 4000 bytes of JSON text. A Paperless
// cursor with all three document lists full, of rejected keys and of the
// largest ids, and with every other field set, stays below that.
func TestPaperlessCursorFitsItsColumn(t *testing.T) {
	t.Parallel()
	instance := paperlessInstance(&url.URL{Scheme: "https", Host: "paperless.example"})
	cursor := Cursor{Page: 10000, PaperlessSource: instance, PaperlessSweepFirst: true, PaperlessUnrevised: paperlessReportSweeps, PaperlessFailing: paperlessReportSweeps}
	for i := range paperlessMemory + 5 {
		key := strconv.FormatInt(math.MaxInt64-int64(i), 10) + "/" + instance
		cursor.RejectPaperless(key)
		cursor.PassPaperless(key)
		cursor.PaperlessFailed = failPaperless(cursor.PaperlessFailed, math.MaxInt64-int64(i))
	}
	if len(cursor.PaperlessRejected) != paperlessMemory || len(cursor.PaperlessPassed) != paperlessMemory || len(cursor.PaperlessFailed) != paperlessMemory {
		t.Fatalf("lists hold %d, %d and %d documents", len(cursor.PaperlessRejected), len(cursor.PaperlessPassed), len(cursor.PaperlessFailed))
	}
	raw, err := json.Marshal(cursor)
	if err != nil {
		t.Fatal(err)
	}
	// PostgreSQL prints jsonb with a space after each colon and comma; this
	// bound adds one for every colon and comma in the text.
	if size := len(raw) + bytes.Count(raw, []byte(",")) + bytes.Count(raw, []byte(":")); size > 4000 {
		t.Fatalf("cursor text up to %d bytes: %s", size, raw)
	}
}

// The pass whose turn it is keeps the time of one download after a list as
// slow as the request timeout, but the look-up of the source's imports between
// its list and that download takes time too. When the look-up took it, the
// poll returned no download and no error, the worker marked the source ready,
// and every poll whose look-up was as slow did the same, whichever pass went
// first (PR #51, CodeRabbit review round 10). Such a poll now reports that its
// turn ran out of time, as a failure that hands the turn on, and a poll with a
// quick look-up downloads again.
func TestPaperlessReportsATurnThatASlowLookupUsedUp(t *testing.T) {
	t.Parallel()
	inventory, cfg := newPaperlessInventory(t, paperlessSizes(1, 40, 64))
	imported := map[string]bool{}
	for id := 1; id <= 40; id++ {
		imported[strconv.Itoa(id)] = id != 3
	}
	inventory.add(101, 64)
	// Each list takes 14.5 of the worker's 48 seconds.
	slow := func(request string) time.Duration {
		if strings.HasPrefix(request, "list ") {
			return 14500 * time.Millisecond
		}
		return 4 * time.Second
	}
	inventory.mu.Lock()
	inventory.lookup = 14 * time.Second
	inventory.mu.Unlock()
	cursor := Cursor{Page: 1}
	for i, want := range []string{"list -id 1", "list id 1"} {
		keys, next, err := inventory.pollFailing(t, inventory.timed(t, 48*time.Second, slow), cfg, cursor, imported)
		if !errors.Is(err, errPaperlessNoTime) || isPartial(err) || len(keys) != 0 || next.Page != 1 || next.PaperlessSweepFirst == cursor.PaperlessSweepFirst || !slices.Equal(inventory.seen(), []string{want}) {
			t.Fatalf("poll %d with a slow look-up: keys=%q cursor=%+v err=%v requests=%q", i+1, keys, next, err, inventory.seen())
		}
		cursor = next
	}
	inventory.mu.Lock()
	inventory.lookup = 0
	inventory.mu.Unlock()
	keys, next, err := inventory.pollFailing(t, inventory.timed(t, 48*time.Second, slow), cfg, cursor, imported)
	// The sweep still lists after it, but too little time is left for its
	// download, which waits for its own turn.
	if err != nil || !slices.Equal(keys, []string{"101"}) || !slices.Equal(inventory.seen(), []string{"list -id 1", "download 101", "list id 1"}) {
		t.Fatalf("poll with a quick look-up: keys=%q cursor=%+v err=%v requests=%q", keys, next, err, inventory.seen())
	}
}
