//go:build integration

package web

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"household/internal/documentinput"
	"household/internal/store"
	"household/internal/value"
	"household/internal/worker"

	"github.com/jackc/pgx/v5"
)

// intakeIMAP is a minimal read-only IMAP4rev1 server for worker tests. It
// answers LOGIN, EXAMINE, UID SEARCH UID <set> and UID FETCH of a message's
// size or body for the given messages, on as many sequential connections as
// the worker opens.
type intakeIMAP struct {
	validity uint32
	messages map[uint32]string
	// oversized messages report a size over the 15 MiB message limit and
	// announce a body literal over it.
	oversized map[uint32]bool
	// inexact messages report a small size but announce a body literal over
	// the limit, as a server may that reports sizes inexactly.
	inexact  map[uint32]bool
	address  string
	roots    *x509.CertPool
	mu       sync.Mutex
	commands []string
}

func startIntakeIMAP(t *testing.T, server *intakeIMAP) *intakeIMAP {
	t.Helper()
	borrowed := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert := borrowed.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(borrowed.Certificate())
	borrowed.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	server.address, server.roots = listener.Addr().String(), roots
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			server.serve(conn)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return server
}

func (s *intakeIMAP) config() documentinput.Config {
	return documentinput.Config{IMAPAddress: s.address, IMAPUser: "reader", IMAPPassword: "intake-test-password", IMAPMailbox: "Household", RootCAs: s.roots}
}

func (s *intakeIMAP) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.commands)
}

func (s *intakeIMAP) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	uids := make([]uint32, 0, len(s.messages)+len(s.oversized)+len(s.inexact))
	for uid := range s.messages {
		uids = append(uids, uid)
	}
	for uid := range s.oversized {
		uids = append(uids, uid)
	}
	for uid := range s.inexact {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	maxUID := uint32(0)
	if len(uids) > 0 {
		maxUID = uids[len(uids)-1]
	}
	writer := bufio.NewWriter(conn)
	reply := func(format string, args ...any) bool {
		_, _ = fmt.Fprintf(writer, format, args...)
		return writer.Flush() == nil
	}
	if !reply("* OK intake test IMAP ready\r\n") {
		return
	}
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		tag, command, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		s.mu.Lock()
		s.commands = append(s.commands, command)
		s.mu.Unlock()
		switch {
		case strings.HasPrefix(command, "LOGIN "):
			reply("%s OK logged in\r\n", tag)
		case strings.HasPrefix(command, "EXAMINE "):
			reply("* %d EXISTS\r\n* OK [UIDVALIDITY %d] stable\r\n* OK [UIDNEXT %d] predicted\r\n%s OK [READ-ONLY] examined\r\n", len(uids), s.validity, maxUID+1, tag)
		case strings.HasPrefix(command, "UID SEARCH UID "):
			low, high, ok := intakeUIDRange(strings.TrimPrefix(command, "UID SEARCH UID "), maxUID)
			if !ok {
				reply("%s BAD invalid UID set\r\n", tag)
				continue
			}
			found := []string{}
			for _, uid := range uids {
				if uid >= low && uid <= high {
					found = append(found, strconv.FormatUint(uint64(uid), 10))
				}
			}
			reply("* SEARCH %s\r\n%s OK searched\r\n", strings.Join(found, " "), tag)
		case strings.HasPrefix(command, "UID FETCH "):
			fields := strings.Fields(strings.TrimPrefix(command, "UID FETCH "))
			uid, parseErr := strconv.ParseUint(fields[0], 10, 32)
			body, exists := s.messages[uint32(uid)]
			sequence := slices.Index(uids, uint32(uid)) + 1
			if parseErr == nil && strings.HasSuffix(command, " (UID RFC822.SIZE)") {
				switch {
				case s.oversized[uint32(uid)]:
					reply("* %d FETCH (UID %d RFC822.SIZE %d)\r\n", sequence, uid, 15<<20+1)
				case s.inexact[uint32(uid)]:
					reply("* %d FETCH (UID %d RFC822.SIZE %d)\r\n", sequence, uid, 4096)
				case exists:
					reply("* %d FETCH (UID %d RFC822.SIZE %d)\r\n", sequence, uid, len(body))
				}
				reply("%s OK fetched\r\n", tag)
				continue
			}
			if parseErr != nil || !strings.Contains(command, "BODY.PEEK[]") {
				reply("%s BAD unsupported fetch\r\n", tag)
				continue
			}
			if s.oversized[uint32(uid)] || s.inexact[uint32(uid)] {
				// A real server would now stream the literal; the reader must
				// refuse it from the announcement alone.
				reply("* %d FETCH (UID %d BODY[] {%d}\r\n", sequence, uid, 15<<20+1)
				return
			}
			if exists {
				if !reply("* %d FETCH (UID %d BODY[] {%d}\r\n", sequence, uid, len(body)) {
					return
				}
				if _, err = io.WriteString(writer, body); err != nil || !reply(")\r\n") {
					return
				}
			}
			reply("%s OK fetched\r\n", tag)
		default:
			reply("%s BAD read-only test server\r\n", tag)
		}
	}
}

// intakeUIDRange parses "a:b" or "a" where either side may be "*", the largest
// UID in use; a range covers the same UIDs in either order (RFC 3501 9).
func intakeUIDRange(set string, maxUID uint32) (uint32, uint32, bool) {
	parse := func(part string) (uint32, bool) {
		if part == "*" {
			return maxUID, true
		}
		number, err := strconv.ParseUint(part, 10, 32)
		return uint32(number), err == nil && number > 0
	}
	first, last, isRange := strings.Cut(set, ":")
	low, okLow := parse(first)
	high := low
	okHigh := true
	if isRange {
		high, okHigh = parse(last)
	}
	if low > high {
		low, high = high, low
	}
	return low, high, okLow && okHigh
}

// intakeMail builds a one-attachment MIME message; disposition carries the
// filename parameter exactly as a sender would.
func intakeMail(disposition string, attachment []byte) string {
	return "MIME-Version: 1.0\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; " + disposition +
		"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(attachment) + "\r\n"
}

type intakeSource struct {
	Status   string
	Failures int
	Cursor   documentinput.Cursor
}

func (f *integrationFixture) intakeSource(t *testing.T, adapter string) intakeSource {
	t.Helper()
	var source intakeSource
	var raw []byte
	if err := f.owner.QueryRow(f.ctx, `SELECT status_code,failures,cursor FROM documents.integration_sources WHERE adapter=$1`, adapter).Scan(&source.Status, &source.Failures, &raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &source.Cursor); err != nil {
		t.Fatal(err)
	}
	return source
}

// intakeTitles lists imported document titles with their attachment names.
func (f *integrationFixture) intakeTitles(t *testing.T) []string {
	t.Helper()
	rows, err := f.owner.Query(f.ctx, `SELECT d.title||' | '||a.original_name FROM documents.documents d JOIN core.attachments a ON a.resource_id=d.id ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	titles, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return titles
}

// intakeReceipts lists the import receipt keys of each imported document by
// its title, sorted.
func (f *integrationFixture) intakeReceipts(t *testing.T) map[string][]string {
	t.Helper()
	rows, err := f.owner.Query(f.ctx, `SELECT d.title,r.remote_key FROM documents.import_receipts r JOIN documents.documents d ON d.id=r.document_id`)
	if err != nil {
		t.Fatal(err)
	}
	pairs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
		var pair [2]string
		err := row.Scan(&pair[0], &pair[1])
		return pair, err
	})
	if err != nil {
		t.Fatal(err)
	}
	receipts := map[string][]string{}
	for _, pair := range pairs {
		receipts[pair[0]] = append(receipts[pair[0]], pair[1])
	}
	for _, keys := range receipts {
		slices.Sort(keys)
	}
	return receipts
}

// intakeWorker enables Documents, approves the adapter and returns a worker
// that polls it with inputs.
func (f *integrationFixture) intakeWorker(t *testing.T, adapter string, inputs documentinput.Config) (*worker.Worker, func(version int64)) {
	t.Helper()
	state := f.app.Store.States()["documents"]
	if state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "documents", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}
	generation := f.app.Store.States()["documents"].Generation
	approve := func(version int64) {
		t.Helper()
		raw := json.RawMessage(`{"adapter":"` + adapter + `","enabled":true}`)
		if _, err := f.app.Store.DocumentWrite(f.ctx, f.identity, value.UUID(), value.UUID(), store.DocumentCommand{Generation: generation, Action: "integration", Version: version, Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := f.app.Cfg
	cfg.DocumentInputs = inputs
	cfg.OCREnabled = false
	w := &worker.Worker{Pool: f.pool, Cfg: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() { _ = w.Close() })
	return w, approve
}

// A NUL byte in one attachment name (RFC 2231 percent-encoding) used to reach
// a PostgreSQL text column, roll back the whole poll and keep the cursor, so
// intake stalled on that message forever (A-N01). The name is cleaned instead.
func TestDocumentInputsWorkerCleansHostileNamesAndAdvances(t *testing.T) {
	f := newIntegrationFixture(t)
	mail := startIntakeIMAP(t, &intakeIMAP{validity: 91, messages: map[uint32]string{
		3: intakeMail("filename*=utf-8''evil%00name.pdf", []byte("%PDF-1.4\nhostile name\n")),
		4: intakeMail(`filename="..\\..\\receipt.pdf"`, []byte("%PDF-1.4\nsecond message\n")),
	}})
	w, approve := f.intakeWorker(t, "imap", mail.config())
	approve(0)
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("intake tick", err)
	}
	if got, want := f.intakeTitles(t), []string{"evilname.pdf | evilname.pdf", "receipt.pdf | receipt.pdf"}; !slices.Equal(got, want) {
		t.Fatalf("imported %q, want %q", got, want)
	}
	if source := f.intakeSource(t, "imap"); source.Status != "ready" || source.Failures != 0 || source.Cursor.UIDValidity != 91 || source.Cursor.LastUID != 4 {
		t.Fatalf("source did not move past the hostile name: %+v", source)
	}
	for _, command := range mail.seen() {
		if !strings.HasPrefix(command, "LOGIN ") && !strings.HasPrefix(command, "EXAMINE ") && !strings.HasPrefix(command, "UID SEARCH UID ") && !strings.HasSuffix(command, " (UID RFC822.SIZE)") && !strings.HasSuffix(command, " (UID BODY.PEEK[])") {
			t.Fatalf("intake sent a command beyond the read-only session: %q", command)
		}
	}
}

// A message over the 15 MiB literal limit used to set the source to
// input_failed on every poll without moving the cursor, so intake stalled on
// it forever (A-N07). The reader then charged any oversized literal to the
// requested message. It now asks for each message's size first: a message
// over the limit is skipped by its own UID and the session goes on. A body
// literal over the limit after a smaller reported size still skips its
// message when its response names it, and ends the session there.
func TestDocumentInputsWorkerSkipsAnOversizedMessage(t *testing.T) {
	f := newIntegrationFixture(t)
	mail := startIntakeIMAP(t, &intakeIMAP{validity: 92, oversized: map[uint32]bool{3: true}, inexact: map[uint32]bool{4: true}, messages: map[uint32]string{
		5: intakeMail(`filename="after.pdf"`, []byte("%PDF-1.4\nafter the large messages\n")),
	}})
	w, approve := f.intakeWorker(t, "imap", mail.config())
	approve(0)
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("intake tick", err)
	}
	if source := f.intakeSource(t, "imap"); source.Status != "ready" || source.Failures != 0 || source.Cursor.LastUID != 4 {
		t.Fatalf("source did not move past the oversized messages: %+v", source)
	}
	if titles := f.intakeTitles(t); len(titles) != 0 {
		t.Fatalf("imported %q from the session that ended at the oversized body", titles)
	}
	if commands := mail.seen(); !slices.Contains(commands, "UID FETCH 3 (UID RFC822.SIZE)") || slices.Contains(commands, "UID FETCH 3 (UID BODY.PEEK[])") || !slices.Contains(commands, "UID FETCH 4 (UID BODY.PEEK[])") {
		t.Fatalf("the oversized message was not skipped by its size: %q", commands)
	}
	approve(1) // a new approval version schedules the next poll at once
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("second intake tick", err)
	}
	if got, want := f.intakeTitles(t), []string{"after.pdf | after.pdf"}; !slices.Equal(got, want) {
		t.Fatalf("imported %q, want %q", got, want)
	}
	if source := f.intakeSource(t, "imap"); source.Status != "ready" || source.Cursor.LastUID != 5 {
		t.Fatalf("second poll source %+v", source)
	}
}

// A document_input job claimed by a worker that cannot poll its adapter (its
// configuration changed after the job was scheduled) used to stay running
// until its lease expired and was then retried up to max_attempts (G064).
func TestDocumentInputsWorkerEndsAJobForAnUnavailableAdapter(t *testing.T) {
	f := newIntegrationFixture(t)
	w, approve := f.intakeWorker(t, "imap", documentinput.Config{})
	approve(0)
	// Enqueue the poll as a worker with IMAP configured would have.
	var job string
	if err := f.owner.QueryRow(f.ctx, `INSERT INTO core.jobs(household_id,module_id,module_generation,kind,payload,dedupe_key)
 SELECT household_id,'documents',module_generation,'document_input',jsonb_build_object('source_id',id,'source_version',version),'document-input/'||id::text||'/'||version::text||'/unavailable'
 FROM documents.integration_sources WHERE adapter='imap' RETURNING id`).Scan(&job); err != nil {
		t.Fatal(err)
	}
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("intake tick", err)
	}
	var state string
	var leased, finished bool
	var jobs int
	if err := f.owner.QueryRow(f.ctx, `SELECT state,lease_token IS NOT NULL,finished_at IS NOT NULL,(SELECT count(*) FROM core.jobs WHERE kind='document_input') FROM core.jobs WHERE id=$1`, job).Scan(&state, &leased, &finished, &jobs); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || leased || !finished || jobs != 1 {
		t.Fatalf("job state=%s leased=%v finished=%v document_input jobs=%d", state, leased, finished, jobs)
	}
	if source := f.intakeSource(t, "imap"); source.Status == "input_failed" || source.Failures != 0 {
		t.Fatalf("an unavailable adapter counted as an input failure: %+v", source)
	}
}

// Every Paperless poll downloaded the originals on its page again and
// discarded them as duplicates (G032). The worker passes its import receipts,
// so a document it imported is not downloaded again, and it remembers a
// document it rejected (here a plain text original).
func TestDocumentInputsWorkerDoesNotDownloadImportedPaperlessDocuments(t *testing.T) {
	f := newIntegrationFixture(t)
	var mu sync.Mutex
	downloads := map[string]int{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/documents/":
			_, _ = io.WriteString(w, `{"next":null,"results":[{"id":42,"title":"Receipt","original_file_name":"receipt.pdf","modified":"2026-12-01T10:00:00+01:00"},{"id":43,"title":"Note","original_file_name":"note.txt","modified":"2026-12-01T10:00:00+01:00"}]}`)
		case "/api/documents/42/download/", "/api/documents/43/download/":
			mu.Lock()
			downloads[r.URL.Path]++
			mu.Unlock()
			if strings.Contains(r.URL.Path, "/42/") {
				_, _ = io.WriteString(w, "%PDF-1.4\npaperless original\n")
			} else {
				_, _ = io.WriteString(w, "plain text is not a document original")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	w, approve := f.intakeWorker(t, "paperless", documentinput.Config{PaperlessURL: server.URL, PaperlessToken: "paperless-test-token", PaperlessTag: 17, RootCAs: roots})
	approve(0)
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("first poll", err)
	}
	approve(1) // a new approval version schedules the next poll at once
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("second poll", err)
	}
	var documents, polls int
	if err := f.owner.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM documents.documents),(SELECT count(*) FROM core.jobs WHERE kind='document_input' AND state='done')`).Scan(&documents, &polls); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if documents != 1 || polls != 2 || downloads["/api/documents/42/download/"] != 1 || downloads["/api/documents/43/download/"] != 1 {
		t.Fatalf("documents=%d finished polls=%d downloads=%v", documents, polls, downloads)
	}
}

// A Paperless document listed without a readable time of its last change has
// an import key without a revision, so a later change of its original would
// pass unnoticed while the source showed ready (PR #51, CodeRabbit review
// round 12). The source now shows input_failed and the log tells why, while
// intake goes on: such a document is imported once and not downloaded again,
// and the next poll still comes after the usual minute.
func TestDocumentInputsWorkerReportsAPaperlessDocumentListedWithoutARevision(t *testing.T) {
	f := newIntegrationFixture(t)
	var mu sync.Mutex
	downloads := map[string]int{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/documents/":
			_, _ = io.WriteString(w, `{"next":null,"results":[{"id":42,"title":"Receipt","original_file_name":"receipt.pdf","modified":"2026-12-01T10:00:00+01:00"},{"id":44,"title":"Revisionless","original_file_name":"revisionless.pdf"}]}`)
		case "/api/documents/42/download/", "/api/documents/44/download/":
			mu.Lock()
			downloads[r.URL.Path]++
			mu.Unlock()
			_, _ = io.WriteString(w, "%PDF-1.4\npaperless original "+r.URL.Path+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	w, approve := f.intakeWorker(t, "paperless", documentinput.Config{PaperlessURL: server.URL, PaperlessToken: "paperless-test-token", PaperlessTag: 17, RootCAs: roots})
	logs := &intakeLog{}
	w.Log = slog.New(slog.NewTextHandler(logs, nil))
	for poll := range 2 {
		approve(int64(poll)) // a new approval version schedules the poll at once
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("poll", poll+1, err)
		}
		var due float64
		if err := f.owner.QueryRow(f.ctx, `SELECT extract(epoch FROM next_poll_at-clock_timestamp())::float8 FROM documents.integration_sources WHERE adapter='paperless'`).Scan(&due); err != nil {
			t.Fatal(err)
		}
		source, documents := f.intakeSource(t, "paperless"), len(f.intakeTitles(t))
		reported := logs.lines("document input poll partly failed")
		if source.Status != "input_failed" || source.Failures != poll+1 || due <= 0 || due > 60 || documents != 2 ||
			len(reported) != poll+1 || !strings.Contains(reported[poll], "without a readable modification time") {
			t.Fatalf("after poll %d: source=%+v next poll in %.1f s documents=%d reported %q", poll+1, source, due, documents, reported)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if downloads["/api/documents/42/download/"] != 1 || downloads["/api/documents/44/download/"] != 1 {
		t.Fatalf("downloads %v, want one of each original", downloads)
	}
}

// A Paperless poll reported a document listed without a revision, or an
// original that keeps failing, only when it listed the document or asked for
// the original again, so with the document on the first of two pages the
// source showed input_failed on the poll that read that page and ready on the
// next, and each return to input_failed began a new notification event for
// the approving admin (PR #51, CodeRabbit review round 13). Both reports now
// hold from page to page until a sweep has ended without them: the source
// stays input_failed, and the notification event stays the first one.
func TestDocumentInputsWorkerKeepsPaperlessReportsAcrossTheSweep(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	for id := int64(1); id <= 12; id++ {
		paperless.add(id, fmt.Sprintf("doc-%02d.pdf", id), fmt.Sprintf("%%PDF-1.4\npaperless original %d\n", id))
	}
	paperless.setUnrevised(1, true)
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	approve(0)
	// Polls 1 to 3 read page 1, end the sweep on page 2 and read page 1 again,
	// with document 1 listed without a revision. Then it is listed with one,
	// so its original is due again, and that download keeps failing: poll 4
	// ends the sweep, poll 5 fails on page 1 as a whole, poll 6 moves past the
	// failed original, and polls 7 and 8 end the sweep and fail again.
	for poll, page := range []int{2, 1, 2, 1, 1, 2, 1, 2} {
		if poll == 3 {
			paperless.setUnrevised(1, false)
			paperless.setBroken(1, true)
		}
		if poll > 0 {
			// The scheduler enqueues one poll per source version and minute,
			// so the next poll is enqueued as it would be in a later minute.
			// Nothing else of the source changes, so its notification event
			// changes only with its status.
			if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.jobs(household_id,module_id,module_generation,kind,payload,dedupe_key)
 SELECT household_id,'documents',module_generation,'document_input',jsonb_build_object('source_id',id,'source_version',version),'document-input/'||id::text||'/'||version::text||'/poll-'||$1::text
 FROM documents.integration_sources WHERE adapter='paperless'`, fmt.Sprint(poll+1)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("poll", poll+1, err)
		}
		source := f.intakeSource(t, "paperless")
		var epoch int64
		var active bool
		if err := f.owner.QueryRow(f.ctx, `SELECT e.epoch,e.active FROM documents.notification_import_events e JOIN documents.integration_sources s ON s.household_id=e.household_id AND s.id=e.id WHERE s.adapter='paperless'`).Scan(&epoch, &active); err != nil {
			t.Fatal("poll", poll+1, err)
		}
		if source.Status != "input_failed" || source.Cursor.Page != page || epoch != 1 || !active {
			t.Fatalf("after poll %d: source=%+v notification epoch=%d active=%v", poll+1, source, epoch, active)
		}
	}
	if documents := len(f.intakeTitles(t)); documents != 12 {
		t.Fatalf("%d documents imported, want 12", documents)
	}
}

// intakeLog collects the lines a worker logs.
type intakeLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *intakeLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

// lines returns the logged lines with the message msg.
func (l *intakeLog) lines(msg string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var found []string
	for _, line := range strings.Split(l.text.String(), "\n") {
		if strings.Contains(line, `msg="`+msg+`"`) {
			found = append(found, line)
		}
	}
	return found
}

// intakePaperless is a fake Paperless instance: tagged documents by id with
// their name, original and the time of their last change, the scoped list in
// id order with page_size and page as Paperless serves them, and original
// downloads, which it counts. A gone document is listed, but its original
// answers 404; a broken one's original answers with a server error; an
// unrevised one is listed without the time of its last change. A test
// can have each download run a function before its original is sent. A slow
// instance sends the headers of each list and original at once and the body
// after the delay; a broken original then breaks off instead.
type intakePaperless struct {
	mu          sync.Mutex
	names       map[int64]string
	originals   map[int64]string
	modified    map[int64]time.Time
	gone        map[int64]bool
	broken      map[int64]bool
	unrevised   map[int64]bool
	downloads   map[int64]int
	downloading func(id int64)
	slow        time.Duration
	server      *httptest.Server
}

func startIntakePaperless(t *testing.T) *intakePaperless {
	t.Helper()
	p := &intakePaperless{names: map[int64]string{}, originals: map[int64]string{}, modified: map[int64]time.Time{}, gone: map[int64]bool{}, broken: map[int64]bool{}, unrevised: map[int64]bool{}, downloads: map[int64]int{}}
	p.server = httptest.NewTLSServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.server.Close)
	return p
}

func (p *intakePaperless) config() documentinput.Config {
	roots := x509.NewCertPool()
	roots.AddCert(p.server.Certificate())
	return documentinput.Config{PaperlessURL: p.server.URL, PaperlessToken: "paperless-test-token", PaperlessTag: 17, RootCAs: roots}
}

// add tags the document id with name and original. A new document is listed
// as last changed at a time of its own.
func (p *intakePaperless) add(id int64, name, original string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.names[id], p.originals[id] = name, original
	if _, ok := p.modified[id]; !ok {
		p.modified[id] = time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.FixedZone("CET", 3600)).Add(time.Duration(id) * time.Second)
	}
}

// change changes the document id in Paperless, which lists it as changed an
// hour later. A new name or original replaces the old one; empty ones keep
// it, as a change of the document's metadata alone does.
func (p *intakePaperless) change(id int64, name, original string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if name != "" {
		p.names[id] = name
	}
	if original != "" {
		p.originals[id] = original
	}
	p.modified[id] = p.modified[id].Add(time.Hour)
}

// revision is the part of the document's import key that names its revision,
// the time of its last change in microseconds since 1970, with its separator.
func (p *intakePaperless) revision(id int64) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return "/" + strconv.FormatInt(p.modified[id].UnixMicro(), 10)
}

func (p *intakePaperless) setGone(id int64, gone bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gone[id] = gone
}

func (p *intakePaperless) setBroken(id int64, broken bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.broken[id] = broken
}

func (p *intakePaperless) setUnrevised(id int64, unrevised bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unrevised[id] = unrevised
}

// onDownload has each later download run hook before its original is sent.
func (p *intakePaperless) onDownload(hook func(id int64)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.downloading = hook
}

// setSlow has each later list and original send its body delay after its
// headers, within the poll's request timeout and after the response header
// timeout.
func (p *intakePaperless) setSlow(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.slow = delay
}

// pace sends the headers of a slow instance's answer and waits until its body
// is due.
func (p *intakePaperless) pace(w http.ResponseWriter) {
	if p.slow <= 0 {
		return
	}
	w.WriteHeader(http.StatusOK)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	time.Sleep(p.slow)
}

func (p *intakePaperless) requested(id int64) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.downloads[id]
}

func (p *intakePaperless) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var id int64
	if _, err := fmt.Sscanf(r.URL.Path, "/api/documents/%d/download/", &id); err == nil {
		original, ok := p.originals[id]
		if ok {
			p.downloads[id]++
		}
		if !ok || p.gone[id] || r.URL.Query().Get("original") != "true" {
			http.NotFound(w, r)
			return
		}
		if p.broken[id] && p.slow <= 0 {
			http.Error(w, "original unavailable", http.StatusInternalServerError)
			return
		}
		if p.downloading != nil {
			p.downloading(id)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(original)))
		p.pace(w)
		if p.broken[id] {
			// Less than the declared length: the download breaks off.
			_, _ = io.WriteString(w, original[:len(original)/2])
			return
		}
		_, _ = io.WriteString(w, original)
		return
	}
	query := r.URL.Query()
	if r.URL.Path != "/api/documents/" || query.Get("tags__id__all") != "17" || query.Get("page_size") != "10" {
		http.Error(w, "unscoped request", http.StatusBadRequest)
		return
	}
	ids := slices.Sorted(maps.Keys(p.originals))
	if query.Get("ordering") == "-id" {
		slices.Reverse(ids)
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
		document := map[string]any{"id": id, "title": "Document", "original_file_name": p.names[id], "modified": p.modified[id].Format(time.RFC3339Nano)}
		if p.unrevised[id] {
			delete(document, "modified")
		}
		results = append(results, document)
	}
	var next any
	if end < len(ids) {
		next = "https://paperless.invalid/api/documents/?page=" + strconv.Itoa(page+1)
	}
	p.pace(w)
	_ = json.NewEncoder(w).Encode(map[string]any{"next": next, "results": results})
}

// A failing download of one of the newest Paperless documents failed the
// whole poll before the sweep read its page: a repeatable failure of one new
// original held back every other document, and the poll dropped what it had
// downloaded. The worker now stores what the poll completed with its cursor
// and records the failure on the source in the same transaction, so the
// failure stays visible. The failed original is asked for again after the
// other originals of its pass: here the second poll's downloads are used up
// before it, so that poll still reports it, and the third poll imports it.
func TestDocumentInputsWorkerKeepsWhatAPaperlessPollCompleted(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	for id := int64(1); id <= 20; id++ {
		paperless.add(id, fmt.Sprintf("doc-%02d.pdf", id), fmt.Sprintf("%%PDF-1.4\npaperless original %d\n", id))
	}
	paperless.setBroken(13, true)
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	titles := func(ids ...int) []string {
		want := []string{}
		for _, id := range ids {
			name := fmt.Sprintf("doc-%02d.pdf", id)
			want = append(want, name+" | "+name)
		}
		slices.Sort(want)
		return want
	}
	jobs := func() (failed, done int) {
		t.Helper()
		if err := f.owner.QueryRow(f.ctx, `SELECT count(*) FILTER (WHERE state='failed' AND last_error='document input failed'),count(*) FILTER (WHERE state='done') FROM core.jobs WHERE kind='document_input'`).Scan(&failed, &done); err != nil {
			t.Fatal(err)
		}
		return failed, done
	}
	approve(0)
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("first poll", err)
	}
	if got, want := f.intakeTitles(t), titles(1, 2, 3, 4, 5, 11, 12, 14, 15); !slices.Equal(got, want) {
		t.Fatalf("first poll imported %q, want %q", got, want)
	}
	rows, err := f.owner.Query(f.ctx, `SELECT storage_key FROM core.attachments WHERE module_id='documents'`)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if _, err := os.Stat(filepath.Join(f.app.Cfg.UploadDir, key)); err != nil {
			t.Fatalf("stored original of the first poll: %v", err)
		}
	}
	source := f.intakeSource(t, "paperless")
	failed, done := jobs()
	if len(keys) != 9 || source.Status != "input_failed" || source.Failures != 1 || source.Cursor.Page != 1 || source.Cursor.PaperlessSource == "" || failed != 1 || done != 0 || paperless.requested(13) != 1 {
		t.Fatalf("after the first poll: originals=%d source=%+v failed jobs=%d done=%d requests of 13=%d", len(keys), source, failed, done, paperless.requested(13))
	}
	paperless.setBroken(13, false)
	approve(1) // a new approval version schedules the next poll at once
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("second poll", err)
	}
	if got, want := f.intakeTitles(t), titles(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 14, 15, 16, 17, 18, 19, 20); !slices.Equal(got, want) {
		t.Fatalf("second poll imported %q, want %q", got, want)
	}
	source = f.intakeSource(t, "paperless")
	failed, done = jobs()
	if source.Status != "input_failed" || source.Failures != 2 || source.Cursor.Page != 2 || failed != 2 || done != 0 || paperless.requested(13) != 1 {
		t.Fatalf("after the second poll: source=%+v failed jobs=%d done=%d requests of 13=%d", source, failed, done, paperless.requested(13))
	}
	approve(2)
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("third poll", err)
	}
	if got, want := f.intakeTitles(t), titles(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20); !slices.Equal(got, want) {
		t.Fatalf("third poll imported %q, want %q", got, want)
	}
	source = f.intakeSource(t, "paperless")
	failed, done = jobs()
	if source.Status != "ready" || source.Failures != 0 || source.Cursor.Page != 1 || len(source.Cursor.PaperlessFailed) != 0 || failed != 2 || done != 1 || paperless.requested(13) != 2 {
		t.Fatalf("after the third poll: source=%+v failed jobs=%d done=%d requests of 13=%d", source, failed, done, paperless.requested(13))
	}
}

// A poll that failed after it completed work delayed the next poll as a
// failed poll does, a minute longer for each failure in a row up to an hour,
// so one of the newest Paperless originals that kept failing slowed down a
// sweep that went on with every poll. Such a poll still fails its job, and
// the source shows and counts the failure, but its next poll comes after the
// usual minute.
func TestDocumentInputsWorkerPollsAgainSoonAfterAPartialPoll(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	for id := int64(1); id <= 12; id++ {
		paperless.add(id, fmt.Sprintf("doc-%02d.pdf", id), fmt.Sprintf("%%PDF-1.4\npaperless original %d\n", id))
	}
	// The oldest of the ten newest documents, which the newest documents
	// download first. It is also on the sweep's first page, which it holds
	// after its first failure but no longer after its second.
	paperless.setBroken(3, true)
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	for poll, want := range []struct{ page, documents int }{{1, 9}, {2, 11}} {
		// A new approval version schedules the next poll at once; it keeps
		// the failures counted so far.
		approve(int64(poll))
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("poll", poll+1, err)
		}
		var due float64
		var failed int
		if err := f.owner.QueryRow(f.ctx, `SELECT extract(epoch FROM next_poll_at-clock_timestamp())::float8,
 (SELECT count(*) FROM core.jobs WHERE kind='document_input' AND state='failed' AND last_error='document input failed')
 FROM documents.integration_sources WHERE adapter='paperless'`).Scan(&due, &failed); err != nil {
			t.Fatal(err)
		}
		source := f.intakeSource(t, "paperless")
		documents := len(f.intakeTitles(t))
		if source.Status != "input_failed" || source.Failures != poll+1 || failed != poll+1 || source.Cursor.Page != want.page || documents != want.documents || due <= 0 || due > 60 {
			t.Fatalf("after poll %d: source=%+v failed jobs=%d documents=%d next poll in %.1f s", poll+1, source, failed, documents, due)
		}
	}
	if got := paperless.requested(3); got != 2 {
		t.Fatalf("the failing original was requested %d times, want once per poll", got)
	}
}

// A Paperless original that the household's storage quota had no room for
// failed the whole poll: the worker rolled back every original the poll had
// downloaded, also those that fit, so one of the newest originals that did
// not fit held back the sweep through all older documents. The originals
// that fit are now stored. The refused one gets no receipt and is remembered
// neither as rejected nor as passed, so later polls download it again, and
// the sweep does not move past a page that lists it. The source shows the
// failure; while polls make progress, the next one comes after the usual
// minute, and one that made none waits the growing delay of a failed poll.
func TestDocumentInputsWorkerStoresThePaperlessOriginalsThatFitTheQuota(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	for id := int64(1); id <= 25; id++ {
		original := fmt.Sprintf("%%PDF-1.4\npaperless original %d\n", id)
		if id == 16 {
			// The oldest of the ten newest documents, which they download
			// first; it is listed on the sweep's second page.
			original = "%PDF-1.4\n" + strings.Repeat("large paperless original\n", 400)
		}
		paperless.add(id, fmt.Sprintf("doc-%02d.pdf", id), original)
	}
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	var used int64
	if err := f.owner.QueryRow(f.ctx, store.UploadQuotaUsedQuery, f.identity.HouseholdID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	// Room for all 24 small originals, but never for the large one.
	w.Cfg.UploadQuota = used + 4000
	receipts16 := func() int {
		t.Helper()
		var n int
		if err := f.owner.QueryRow(f.ctx, `SELECT count(*) FROM documents.import_receipts WHERE split_part(remote_key,'/',1)='16'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	poll := func(n int) (source intakeSource, documents int, due float64, failed, done, open int) {
		t.Helper()
		// A new approval version schedules the poll at once; it keeps the
		// failures counted so far.
		approve(int64(n - 1))
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("poll", n, err)
		}
		if err := f.owner.QueryRow(f.ctx, `SELECT extract(epoch FROM next_poll_at-clock_timestamp())::float8,
 (SELECT count(*) FROM core.jobs WHERE kind='document_input' AND state='failed' AND last_error='document input failed'),
 (SELECT count(*) FROM core.jobs WHERE kind='document_input' AND state='done'),
 (SELECT count(*) FROM core.jobs WHERE kind='document_input' AND state IN('pending','running'))
 FROM documents.integration_sources WHERE adapter='paperless'`).Scan(&due, &failed, &done, &open); err != nil {
			t.Fatal(err)
		}
		return f.intakeSource(t, "paperless"), len(f.intakeTitles(t)), due, failed, done, open
	}
	for i, want := range []struct {
		documents, page int
		soon            bool
	}{
		{9, 1, true},   // the newest 17-20, then the sweep's 1-5: its page is not finished
		{18, 2, true},  // the sweep's 6-10, then the newest 21-24: 16 is not on page 1
		{24, 2, true},  // the newest 25, then the sweep's 11-15: 16 is on page 2
		{24, 2, false}, // only 16 was new: no progress
	} {
		source, documents, due, failed, done, open := poll(i + 1)
		if source.Status != "input_failed" || source.Failures != i+1 || source.Cursor.Page != want.page || documents != want.documents ||
			len(source.Cursor.PaperlessRejected) != 0 || len(source.Cursor.PaperlessPassed) != 0 || due <= 0 || (due <= 60) != want.soon ||
			failed != i+1 || done != 0 || open != 0 || receipts16() != 0 || paperless.requested(16) != i+1 {
			t.Fatalf("after poll %d: source=%+v documents=%d next poll in %.1f s failed jobs=%d done=%d open=%d receipts of 16=%d requests of 16=%d",
				i+1, source, documents, due, failed, done, open, receipts16(), paperless.requested(16))
		}
	}
	w.Cfg.UploadQuota = used + 1<<20
	source, documents, due, failed, done, open := poll(5)
	if source.Status != "ready" || source.Failures != 0 || source.Cursor.Page != 3 || documents != 25 || due <= 0 || due > 60 ||
		failed != 4 || done != 1 || open != 0 || receipts16() != 2 || paperless.requested(16) != 5 {
		t.Fatalf("after the quota grew: source=%+v documents=%d next poll in %.1f s failed jobs=%d done=%d open=%d receipts of 16=%d requests of 16=%d",
			source, documents, due, failed, done, open, receipts16(), paperless.requested(16))
	}
}

// The newest Paperless documents always came first among a poll's originals,
// so when the storage quota had room for one of two, a new original took it
// from one on the sweep's page: the sweep stayed on that page until the room
// grew. The newest documents and the sweep now take turns going first, and
// the originals are stored in that order, so in its turn the sweep's original
// gets the room and its page is finished; the new one is stored by a later
// poll once there is room for it.
func TestDocumentInputsWorkerGivesScarceRoomToThePaperlessPassWhoseTurnItIs(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	large := "%PDF-1.4\n" + strings.Repeat("large paperless original\n", 400)
	for id := int64(1); id <= 20; id++ {
		original := fmt.Sprintf("%%PDF-1.4\npaperless original %d\n", id)
		if id == 10 || id == 16 {
			// 10 is listed on the sweep's first page only, 16 among the ten
			// newest documents.
			original = large
		}
		paperless.add(id, fmt.Sprintf("doc-%02d.pdf", id), original)
	}
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	received := func(id string) bool {
		t.Helper()
		var found bool
		if err := f.owner.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM documents.import_receipts WHERE split_part(remote_key,'/',1)=$1)`, id).Scan(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	poll := func(n int) (source intakeSource, documents int, due float64) {
		t.Helper()
		approve(int64(n - 1)) // a new approval version schedules the poll at once
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("poll", n, err)
		}
		if err := f.owner.QueryRow(f.ctx, `SELECT extract(epoch FROM next_poll_at-clock_timestamp())::float8 FROM documents.integration_sources WHERE adapter='paperless'`).Scan(&due); err != nil {
			t.Fatal(err)
		}
		return f.intakeSource(t, "paperless"), len(f.intakeTitles(t)), due
	}
	// The newest documents' 11-15 and the sweep's 1-5.
	if source, documents, _ := poll(1); source.Status != "ready" || source.Cursor.Page != 1 || documents != 10 || paperless.requested(10) != 0 || paperless.requested(16) != 0 {
		t.Fatalf("after poll 1: source=%+v documents=%d requests of 10=%d and of 16=%d", source, documents, paperless.requested(10), paperless.requested(16))
	}
	var used int64
	if err := f.owner.QueryRow(f.ctx, store.UploadQuotaUsedQuery, f.identity.HouseholdID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	// Room for the small originals and one large one, not for both.
	w.Cfg.UploadQuota = used + 12000
	// The sweep's 6-10 come first now, then the newest documents' 16-20.
	source, documents, due := poll(2)
	if !received("10") || received("16") || source.Status != "input_failed" || source.Failures != 1 || source.Cursor.Page != 2 || documents != 19 || due <= 0 || due > 60 ||
		paperless.requested(10) != 1 || paperless.requested(16) != 1 {
		t.Fatalf("after poll 2: receipts of 10=%v and of 16=%v source=%+v documents=%d next poll in %.1f s requests of 10=%d and of 16=%d",
			received("10"), received("16"), source, documents, due, paperless.requested(10), paperless.requested(16))
	}
	w.Cfg.UploadQuota = used + 1<<20
	source, documents, _ = poll(3)
	if !received("16") || source.Status != "ready" || source.Failures != 0 || documents != 20 || paperless.requested(10) != 1 || paperless.requested(16) != 2 {
		t.Fatalf("after poll 3: receipts of 16=%v source=%+v documents=%d requests of 10=%d and of 16=%d",
			received("16"), source, documents, paperless.requested(10), paperless.requested(16))
	}
}

// A Paperless poll that failed as a whole kept its cursor, the turn of its two
// passes included, so an original that kept failing in the pass that went
// first could keep the other pass from ever going first. The worker now stores
// the cursor such a poll returns, the one it started from with the turn handed
// on: the sweep stays on its page, and the delay still grows with each failure
// in a row. The log tells the reason of each failure, which the source does
// not show (PR #51, CodeRabbit review round 12).
func TestDocumentInputsWorkerHandsOnThePaperlessTurnAfterAFailedPoll(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	for id := int64(1); id <= 3; id++ {
		paperless.add(id, fmt.Sprintf("doc-%02d.pdf", id), fmt.Sprintf("%%PDF-1.4\npaperless original %d\n", id))
	}
	paperless.setBroken(2, true)
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	logs := &intakeLog{}
	w.Log = slog.New(slog.NewTextHandler(logs, nil))
	for poll, want := range []struct {
		failures       int
		sweepFirst     bool
		delay          float64
		partly, failed int
	}{
		{1, true, 60, 1, 0},   // 1 and 3 are stored, so the next poll comes after the usual minute
		{2, false, 120, 1, 1}, // only 2 was new: the poll failed as a whole
		{3, true, 180, 1, 2},
	} {
		approve(int64(poll)) // a new approval version schedules the poll at once
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("poll", poll+1, err)
		}
		var due float64
		if err := f.owner.QueryRow(f.ctx, `SELECT extract(epoch FROM next_poll_at-clock_timestamp())::float8 FROM documents.integration_sources WHERE adapter='paperless'`).Scan(&due); err != nil {
			t.Fatal(err)
		}
		source, documents := f.intakeSource(t, "paperless"), len(f.intakeTitles(t))
		if source.Status != "input_failed" || source.Failures != want.failures || source.Cursor.Page != 1 || source.Cursor.PaperlessSweepFirst != want.sweepFirst ||
			due <= want.delay-30 || due > want.delay || documents != 2 || paperless.requested(1) != 1 || paperless.requested(2) != poll+1 || paperless.requested(3) != 1 {
			t.Fatalf("after poll %d: source=%+v next poll in %.1f s documents=%d requests of 1=%d, of 2=%d and of 3=%d",
				poll+1, source, due, documents, paperless.requested(1), paperless.requested(2), paperless.requested(3))
		}
		if partly, failed := logs.lines("document input poll partly failed"), logs.lines("document input poll failed"); len(partly) != want.partly || len(failed) != want.failed {
			t.Fatalf("after poll %d: logged partial failures %q and failures %q", poll+1, partly, failed)
		}
	}
}

// intakePaperlessPolls runs n more polls of the source, each scheduled at once
// by a new approval version after version.
func (f *integrationFixture) intakePaperlessPolls(t *testing.T, w *worker.Worker, approve func(int64), version *int64, n int) {
	t.Helper()
	for range n {
		approve(*version)
		*version++
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("poll", *version, err)
		}
	}
}

// A Paperless document the source had imported was never downloaded again,
// so a later change of its original, such as a new version with a rotated
// page, never reached Household. Import keys now name the document's
// revision, the time of its last change that Paperless lists: the changed
// original is downloaded with the next poll and imported as a new document,
// and the document imported before stays as it is.
func TestDocumentInputsWorkerImportsAChangedPaperlessOriginal(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	paperless.add(1, "contract.pdf", "%PDF-1.4\ncontract, first version\n")
	paperless.add(2, "invoice.pdf", "%PDF-1.4\ninvoice\n")
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	version := int64(0)
	f.intakePaperlessPolls(t, w, approve, &version, 1)
	first := paperless.revision(1)
	paperless.change(1, "contract-v2.pdf", "%PDF-1.4\ncontract, second version\n")
	// The second poll downloads the changed original, the third nothing.
	f.intakePaperlessPolls(t, w, approve, &version, 2)
	want := []string{"contract-v2.pdf | contract-v2.pdf", "contract.pdf | contract.pdf", "invoice.pdf | invoice.pdf"}
	if got := f.intakeTitles(t); !slices.Equal(got, want) {
		t.Fatalf("imported %q, want %q", got, want)
	}
	if got := [2]int{paperless.requested(1), paperless.requested(2)}; got != [2]int{2, 1} {
		t.Fatalf("documents 1 and 2 downloaded %v times, want [2 1]", got)
	}
	source := f.intakeSource(t, "paperless")
	if source.Status != "ready" || source.Failures != 0 {
		t.Fatalf("source %+v", source)
	}
	instance := source.Cursor.PaperlessSource
	receipts := map[string][]string{
		"contract.pdf":    {"1", "1/" + instance + first},
		"contract-v2.pdf": {"1", "1/" + instance + paperless.revision(1)},
		"invoice.pdf":     {"2", "2/" + instance + paperless.revision(2)},
	}
	if got := f.intakeReceipts(t); !maps.EqualFunc(got, receipts, slices.Equal) {
		t.Fatalf("receipts %v, want %v", got, receipts)
	}
}

// A change in Paperless that leaves the original as it was, such as a new
// title or tag, gives the document a new revision as well. Its original is
// downloaded once more, found identical to the imported one and kept with a
// receipt for the new revision: no second document is imported, and later
// polls do not download it again.
func TestDocumentInputsWorkerKeepsAnUnchangedPaperlessOriginal(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	paperless.add(1, "contract.pdf", "%PDF-1.4\ncontract\n")
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	version := int64(0)
	f.intakePaperlessPolls(t, w, approve, &version, 1)
	first := paperless.revision(1)
	paperless.change(1, "", "")
	f.intakePaperlessPolls(t, w, approve, &version, 2)
	if got := f.intakeTitles(t); !slices.Equal(got, []string{"contract.pdf | contract.pdf"}) {
		t.Fatalf("imported %q", got)
	}
	if got := paperless.requested(1); got != 2 {
		t.Fatalf("document downloaded %d times, want twice", got)
	}
	source := f.intakeSource(t, "paperless")
	if source.Status != "ready" || source.Failures != 0 {
		t.Fatalf("source %+v", source)
	}
	instance := source.Cursor.PaperlessSource
	receipts := map[string][]string{"contract.pdf": {"1", "1/" + instance + first, "1/" + instance + paperless.revision(1)}}
	slices.Sort(receipts["contract.pdf"])
	if got := f.intakeReceipts(t); !maps.EqualFunc(got, receipts, slices.Equal) {
		t.Fatalf("receipts %v, want %v", got, receipts)
	}
}

// Every import receipt counted as proof that a Paperless document had been
// imported. After the operator pointed the source at another Paperless
// instance, whose ids name other documents, a document whose id had been
// imported from the old one was never downloaded. An original that answered
// 404 once was skipped for good. Then receipts counted from the time the
// source moved, and an original the new instance shares with the old one was
// downloaded again in every sweep. Receipts now name the instance: a shared
// original is downloaded once, compared and kept with a receipt for the new
// instance, and a 404 is tried again in the next sweep. Each import also
// keeps a receipt by document id alone for an image rolled back to.
func TestDocumentInputsWorkerFollowsThePaperlessInstance(t *testing.T) {
	f := newIntegrationFixture(t)
	documents := func() map[string]int {
		t.Helper()
		rows, err := f.owner.Query(f.ctx, `SELECT title FROM documents.documents`)
		if err != nil {
			t.Fatal(err)
		}
		titles, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		counts := map[string]int{}
		for _, title := range titles {
			counts[title]++
		}
		return counts
	}
	version := int64(0)
	poll := func(w *worker.Worker, approve func(int64)) {
		t.Helper()
		approve(version) // a new approval version schedules the next poll at once
		version++
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]int{}
	old := startIntakePaperless(t)
	for id := int64(1); id <= 12; id++ {
		name := "paperless-" + strconv.FormatInt(id, 10) + ".pdf"
		old.add(id, name, "%PDF-1.4\nold instance "+strconv.FormatInt(id, 10)+"\n")
		want[name] = 1
	}
	w, approve := f.intakeWorker(t, "paperless", old.config())
	for range 3 {
		poll(w, approve)
	}
	if got := documents(); !maps.Equal(got, want) {
		t.Fatalf("old instance documents %v", got)
	}
	oldInstance := f.intakeSource(t, "paperless").Cursor.PaperlessSource

	moved := startIntakePaperless(t)
	for id := int64(1); id <= 11; id++ {
		// The same documents, now served from the new address.
		moved.add(id, "paperless-"+strconv.FormatInt(id, 10)+".pdf", "%PDF-1.4\nold instance "+strconv.FormatInt(id, 10)+"\n")
	}
	for id := int64(12); id <= 14; id++ {
		name := "moved-" + strconv.FormatInt(id, 10) + ".pdf"
		moved.add(id, name, "%PDF-1.4\nnew instance "+strconv.FormatInt(id, 10)+"\n")
		want[name] = 1
	}
	moved.setGone(14, true)
	w, approve = f.intakeWorker(t, "paperless", moved.config())
	for range 8 {
		poll(w, approve)
		if moved.requested(14) > 0 {
			// Paperless serves the original from now on.
			moved.setGone(14, false)
		}
		if maps.Equal(documents(), want) {
			break
		}
	}
	if got := documents(); !maps.Equal(got, want) {
		t.Fatalf("new instance documents %v, want %v", got, want)
	}
	// Two more polls go once through the sweep: nothing is downloaded again.
	for range 2 {
		poll(w, approve)
	}
	for id := int64(1); id <= 14; id++ {
		downloads := 1
		if id == 14 {
			downloads = 2 // once gone, once served
		}
		if got := moved.requested(id); got != downloads {
			t.Errorf("new instance document %d downloaded %d times, want %d", id, got, downloads)
		}
	}
	source := f.intakeSource(t, "paperless")
	if source.Status != "ready" || source.Failures != 0 || source.Cursor.PaperlessSource == oldInstance {
		t.Fatalf("source %+v", source)
	}
	newInstance := source.Cursor.PaperlessSource
	receipts := map[string][]string{"paperless-12.pdf": {"12", "12/" + oldInstance + old.revision(12)}}
	for id := int64(1); id <= 11; id++ {
		key := strconv.FormatInt(id, 10)
		receipts["paperless-"+key+".pdf"] = []string{key, key + "/" + oldInstance + old.revision(id), key + "/" + newInstance + moved.revision(id)}
	}
	for id := int64(12); id <= 14; id++ {
		key := strconv.FormatInt(id, 10)
		receipts["moved-"+key+".pdf"] = []string{key, key + "/" + newInstance + moved.revision(id)}
	}
	for _, keys := range receipts {
		slices.Sort(keys)
	}
	if got := f.intakeReceipts(t); !maps.EqualFunc(got, receipts, slices.Equal) {
		t.Fatalf("receipts %v, want %v", got, receipts)
	}
	// The fullest cursor the source can write passes the column's check. Each
	// count of sweeps that keep a report holds two at most.
	full := source.Cursor
	full.Page, full.PaperlessSweepFirst, full.PaperlessUnrevised, full.PaperlessFailing = 10000, true, 2, 2
	for i := range int64(60) {
		key := strconv.FormatInt(math.MaxInt64-i, 10)
		full.RejectPaperless(key)
		full.PassPaperless(key)
	}
	// The cursor remembers at most 50 failed originals.
	for i := range int64(50) {
		full.PaperlessFailed = append(full.PaperlessFailed, math.MaxInt64-i)
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.owner.Exec(f.ctx, `UPDATE documents.integration_sources SET cursor=$1 WHERE adapter='paperless'`, raw); err != nil {
		t.Fatal("the fullest Paperless cursor does not fit its column:", err)
	}
}

// A source from an image before receipts named their Paperless instance has
// receipts by document id alone and a cursor that names no instance. When it
// was pointed at another instance on its upgrade, those receipts counted for
// the documents that the same ids name there, so they were never downloaded.
// Receipts by id alone no longer count: one verification sweep downloads each
// such document once, imports what differs and keeps what does not with a
// receipt for the new instance.
func TestDocumentInputsWorkerVerifiesLegacyReceiptsAfterAMove(t *testing.T) {
	f := newIntegrationFixture(t)
	old := startIntakePaperless(t)
	for id := int64(1); id <= 3; id++ {
		key := strconv.FormatInt(id, 10)
		old.add(id, "old-"+key+".pdf", "%PDF-1.4\nold instance "+key+"\n")
	}
	w, approve := f.intakeWorker(t, "paperless", old.config())
	approve(0)
	if err := w.Tick(f.ctx); err != nil {
		t.Fatal("old instance poll", err)
	}
	if got := f.intakeTitles(t); len(got) != 3 {
		t.Fatalf("old instance imported %q", got)
	}
	// What the earlier image left: receipts by id alone and a cursor without
	// the instance or its document lists.
	if _, err := f.owner.Exec(f.ctx, `DELETE FROM documents.import_receipts WHERE remote_key LIKE '%/%'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, `UPDATE documents.integration_sources SET cursor=cursor-'paperless_source'-'paperless_since'-'paperless_rejected'-'paperless_passed' WHERE adapter='paperless'`); err != nil {
		t.Fatal(err)
	}

	moved := startIntakePaperless(t)
	moved.add(1, "old-1.pdf", "%PDF-1.4\nold instance 1\n")
	for id := int64(2); id <= 4; id++ {
		key := strconv.FormatInt(id, 10)
		moved.add(id, "moved-"+key+".pdf", "%PDF-1.4\nnew instance "+key+"\n")
	}
	w, approve = f.intakeWorker(t, "paperless", moved.config())
	for version := int64(1); version <= 3; version++ {
		approve(version) // a new approval version schedules the next poll at once
		if err := w.Tick(f.ctx); err != nil {
			t.Fatal("new instance poll", version, err)
		}
	}
	want := []string{"moved-2.pdf | moved-2.pdf", "moved-3.pdf | moved-3.pdf", "moved-4.pdf | moved-4.pdf", "old-1.pdf | old-1.pdf", "old-2.pdf | old-2.pdf", "old-3.pdf | old-3.pdf"}
	if got := f.intakeTitles(t); !slices.Equal(got, want) {
		t.Fatalf("imported %q, want %q", got, want)
	}
	for id := int64(1); id <= 4; id++ {
		if got := moved.requested(id); got != 1 {
			t.Errorf("new instance document %d downloaded %d times, want once", id, got)
		}
	}
	source := f.intakeSource(t, "paperless")
	if source.Status != "ready" || source.Failures != 0 || len(source.Cursor.PaperlessSource) != 32 {
		t.Fatalf("source %+v", source)
	}
	instance := source.Cursor.PaperlessSource
	receipts := map[string][]string{
		"old-1.pdf":   {"1", "1/" + instance + moved.revision(1)},
		"old-2.pdf":   {"2"},
		"old-3.pdf":   {"3"},
		"moved-2.pdf": {"2", "2/" + instance + moved.revision(2)},
		"moved-3.pdf": {"3", "3/" + instance + moved.revision(3)},
		"moved-4.pdf": {"4", "4/" + instance + moved.revision(4)},
	}
	if got := f.intakeReceipts(t); !maps.EqualFunc(got, receipts, slices.Equal) {
		t.Fatalf("receipts %v, want %v", got, receipts)
	}
}

// A look-up of the source's imports that ran into the poll's deadline lost
// the poll: the worker returned on the expired context before its store. A
// poll that failed this way kept neither the turn of its two passes nor the
// originals whose download failed, and one that had downloaded originals did
// not keep them, so every poll with an equally slow look-up could download and
// lose them again (PR #51, CodeRabbit review round 11). The store of a
// Paperless poll now gets time of its own. Each database session ends a
// statement after 10 seconds, so only a look-up that starts less than 10
// seconds before the poll's 48-second deadline runs into it. Paperless sends
// each list and original 13 seconds after the request, within the 15-second
// request timeout, so the second pass lists 26 seconds into the poll, with
// its 20-second reserve left, and looks up its documents 39 seconds into it.
// A table lock, taken during the first pass's download and ended a second
// and a half after the deadline, makes that look-up wait. In the first poll
// the original breaks off, so the poll fails as a whole; in the second it
// comes, so the poll is partial.
func TestDocumentInputsWorkerStoresAPaperlessPollWhoseLookupRanOutOfTime(t *testing.T) {
	f := newIntegrationFixture(t)
	paperless := startIntakePaperless(t)
	paperless.add(1, "doc-01.pdf", "%PDF-1.4\npaperless original 1\n")
	paperless.setBroken(1, true)
	paperless.setSlow(13 * time.Second)
	w, approve := f.intakeWorker(t, "paperless", paperless.config())
	// lock takes the import receipts from every other session until the
	// lock's transaction ends; its session does not end it for being idle.
	lock := func() (pgx.Tx, error) {
		tx, err := f.owner.Begin(f.ctx)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(f.ctx, `SET LOCAL idle_in_transaction_session_timeout = 0`); err != nil {
			_ = tx.Rollback(f.ctx)
			return nil, err
		}
		if _, err = tx.Exec(f.ctx, `LOCK TABLE documents.import_receipts IN ACCESS EXCLUSIVE MODE`); err != nil {
			_ = tx.Rollback(f.ctx)
			return nil, err
		}
		return tx, nil
	}
	// watched reports whether a session waited for the import receipts.
	type watched struct {
		waited bool
		err    error
	}
	// poll runs a poll of the source at version. The poll's first download
	// takes the lock, which ends a second and a half after the poll's
	// deadline: the poll's 48 seconds start with the job's 60-second lease.
	poll := func(version int64) (watched, error) {
		t.Helper()
		held := make(chan watched, 1)
		var once sync.Once
		paperless.onDownload(func(int64) {
			once.Do(func() {
				tx, err := lock()
				if err != nil {
					held <- watched{err: err}
					return
				}
				go func() {
					var result watched
					defer func() {
						_ = tx.Rollback(context.WithoutCancel(f.ctx))
						held <- result
					}()
					var wait float64
					if result.err = f.owner.QueryRow(f.ctx, `SELECT extract(epoch FROM lease_until - interval '10.5 seconds' - clock_timestamp()) FROM core.jobs WHERE kind='document_input' AND state='running'`).Scan(&wait); result.err != nil {
						return
					}
					for until := time.Now().Add(time.Duration(wait * float64(time.Second))); time.Now().Before(until); time.Sleep(min(50*time.Millisecond, time.Until(until))) {
						if !result.waited {
							var waiting int
							if result.err = f.owner.QueryRow(f.ctx, `SELECT count(*) FROM pg_locks WHERE relation='documents.import_receipts'::regclass AND NOT granted`).Scan(&waiting); result.err != nil {
								return
							}
							result.waited = waiting > 0
						}
					}
				}()
			})
		})
		approve(version)
		tickErr := w.Tick(f.ctx)
		select {
		case lookup := <-held:
			return lookup, tickErr
		case <-time.After(60 * time.Second):
			t.Fatal("the poll's first download did not come, or its lock did not end")
			return watched{}, tickErr
		}
	}
	// The first poll: the newest pass's download breaks off, and the sweep's
	// look-up runs into the deadline. The poll fails as a whole: the sweep
	// goes first in the next poll, and the original is remembered.
	lookup, tickErr := poll(0)
	if lookup.err != nil || !lookup.waited {
		t.Fatalf("the first poll's look-up did not wait for the lock: waited=%v err=%v", lookup.waited, lookup.err)
	}
	if tickErr != nil {
		t.Error("first poll:", tickErr)
	}
	source := f.intakeSource(t, "paperless")
	if source.Status != "input_failed" || source.Failures != 1 || source.Cursor.Page != 1 || !source.Cursor.PaperlessSweepFirst || !slices.Equal(source.Cursor.PaperlessFailed, []int64{1}) {
		t.Errorf("after the first poll: source=%+v", source)
	}
	// The second poll: the original comes in the first pass, and the second
	// pass's look-up runs into the deadline. The poll is partial: the
	// original is stored with a receipt, and the failure counts.
	paperless.setBroken(1, false)
	lookup, tickErr = poll(1)
	if lookup.err != nil || !lookup.waited {
		t.Fatalf("the second poll's look-up did not wait for the lock: waited=%v err=%v", lookup.waited, lookup.err)
	}
	if tickErr != nil {
		t.Error("second poll:", tickErr)
	}
	if got, want := f.intakeTitles(t), []string{"doc-01.pdf | doc-01.pdf"}; !slices.Equal(got, want) {
		t.Errorf("second poll imported %q, want %q", got, want)
	}
	source = f.intakeSource(t, "paperless")
	if source.Status != "input_failed" || source.Failures != 2 || source.Cursor.Page != 1 || source.Cursor.PaperlessSweepFirst || len(source.Cursor.PaperlessFailed) != 0 {
		t.Errorf("after the second poll: source=%+v", source)
	}
	if got := paperless.requested(1); got != 2 {
		t.Errorf("the original was asked for %d times, want 2", got)
	}
}
