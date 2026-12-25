//go:build integration

package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"household/internal/store"
	"household/internal/value"
	"household/internal/worker"
)

// commitHoldLock is the advisory lock a test trigger waits on at commit.
const commitHoldLock = 4242

// holdCommits installs a deferred constraint trigger on table, which runs when
// a transaction commits. For rows matching when it waits on commitHoldLock;
// a client that gives up on the commit sends a cancel request, which the
// trigger ignores, standing in for a commit the server finished before the
// cancel request arrived. For rows matching reject it rejects the commit.
func holdCommits(t *testing.T, f *integrationFixture, table, when, reject string) {
	t.Helper()
	if _, err := f.owner.Exec(f.ctx, fmt.Sprintf(`CREATE FUNCTION core.test_hold_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF %s THEN RAISE EXCEPTION 'test rejects this commit' USING ERRCODE='P0001'; END IF;
 BEGIN
  PERFORM pg_advisory_xact_lock(%d);
 EXCEPTION WHEN query_canceled THEN
  NULL;
 END;
 RETURN NULL;
END$$;
CREATE CONSTRAINT TRIGGER test_hold_commit AFTER INSERT ON %s DEFERRABLE INITIALLY DEFERRED
 FOR EACH ROW WHEN ((%s) OR (%s)) EXECUTE FUNCTION core.test_hold_commit()`, reject, commitHoldLock, table, when, reject)); err != nil {
		t.Fatal(err)
	}
}

// heldCommit holds commitHoldLock until the returned release is called.
func heldCommit(t *testing.T, f *integrationFixture) (release func()) {
	t.Helper()
	conn, err := f.owner.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Exec(f.ctx, "SELECT pg_advisory_lock($1)", commitHoldLock); err != nil {
		conn.Release()
		t.Fatal(err)
	}
	released := false
	release = func() {
		if released {
			return
		}
		released = true
		if _, err := conn.Exec(context.WithoutCancel(f.ctx), "SELECT pg_advisory_unlock($1)", commitHoldLock); err != nil {
			t.Error("release commit hold", err)
		}
		conn.Release()
	}
	t.Cleanup(release)
	return release
}

// waitForCommitHold waits until a commit waits on commitHoldLock.
func waitForCommitHold(t *testing.T, f *integrationFixture) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var waiting bool
		if err := f.owner.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='advisory' AND classid=0 AND objid=$1 AND objsubid=1 AND NOT granted)`, commitHoldLock).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no commit reached the hold")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// uploadedKeys lists the files in the upload directory.
func uploadedKeys(t *testing.T, f *integrationFixture) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(f.app.Cfg.UploadDir)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, entry := range entries {
		if value.ValidUUID(entry.Name()) {
			keys[entry.Name()] = true
		}
	}
	return keys
}

// uploadOriginal posts image as the original of a new document named name.
func uploadOriginal(ctx context.Context, f *integrationFixture, generation int64, document, name string, image []byte) (int, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	csrf := f.app.Auth.CSRF(f.token, "session")
	for key, text := range map[string]string{"csrf": csrf, "generation": strconv.FormatInt(generation, 10), "capture": "false", "document_version": "1", "current": "true"} {
		if err := form.WriteField(key, text); err != nil {
			return 0, err
		}
	}
	part, err := form.CreateFormFile("file", name)
	if err == nil {
		_, err = part.Write(image)
	}
	if err == nil {
		err = form.Close()
	}
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.server.URL+"/api/v1/documents/"+document+"/original", &body)
	if err != nil {
		return 0, err
	}
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set("X-CSRF-Token", csrf)
	request.Header.Set("Idempotency-Key", value.UUID())
	response, err := f.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	_, err = io.Copy(io.Discard, response.Body)
	return response.StatusCode, err
}

func enableDocumentsForUpload(t *testing.T, f *integrationFixture) int64 {
	t.Helper()
	state := f.app.Store.States()["documents"]
	if state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "documents", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}
	return f.app.Store.States()["documents"].Generation
}

// A closed request cut the upload commit short. The cancel request pgx then
// sends can arrive after the server finished the commit, and the handler had
// removed the file the committed attachment row refers to (G003). A commit
// the server rejects still removes the file (G117.23).
func TestUploadCommitKeepsTheFileUnlessTheCommitCertainlyFailed(t *testing.T) {
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	image := financeReceiptTestImage(t)
	holdCommits(t, f, "core.attachments", "NEW.original_name='held-commit.png'", "NEW.original_name='rejected-commit.png'")

	t.Run("rejected commit removes the file", func(t *testing.T) {
		document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Rejected commit"})
		before := uploadedKeys(t, f)
		status, err := uploadOriginal(f.ctx, f, generation, store.String(document["id"]), "rejected-commit.png", image)
		if err != nil || status < http.StatusBadRequest {
			t.Fatal("rejected commit reported", status, err)
		}
		var rows int
		if err = f.owner.QueryRow(f.ctx, `SELECT count(*) FROM core.attachments WHERE original_name='rejected-commit.png'`).Scan(&rows); err != nil || rows != 0 {
			t.Fatal("rejected commit stored rows", rows, err)
		}
		if after := uploadedKeys(t, f); len(after) != len(before) {
			t.Fatalf("rejected commit left a file: %d files before, %d after", len(before), len(after))
		}
	})

	t.Run("commit cut short by a closed request keeps the file", func(t *testing.T) {
		document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Held commit"})
		release := heldCommit(t, f)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := uploadOriginal(ctx, f, generation, store.String(document["id"]), "held-commit.png", image)
			done <- err
		}()
		waitForCommitHold(t, f)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal("the closed request did not end", err)
		}
		// A handler that gives up on the commit removes its file now; give it
		// the time before the commit completes.
		time.Sleep(time.Second)
		release()
		key := committedKey(t, f, `SELECT storage_key FROM core.attachments WHERE original_name='held-commit.png'`)
		if _, err := os.Stat(filepath.Join(f.app.Cfg.UploadDir, key)); err != nil {
			t.Fatal("the committed attachment lost its file", err)
		}
	})
}

// committedKey waits until query returns the storage key of a committed row.
func committedKey(t *testing.T, f *integrationFixture, query string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var key string
		err := f.owner.QueryRow(f.ctx, query).Scan(&key)
		if err == nil {
			return key
		}
		if time.Now().After(deadline) {
			t.Fatal("the held commit did not complete", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A worker stopping during the thumbnail commit removed the thumbnail even
// when the server still finished the commit and stored its derivative row
// (G003).
func TestThumbnailCommitCutShortKeepsTheThumbnail(t *testing.T) {
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Thumbnail commit"})
	if status, err := uploadOriginal(f.ctx, f, generation, store.String(document["id"]), "thumbnail-source.png", financeReceiptTestImage(t)); err != nil || status != http.StatusCreated {
		t.Fatal("upload thumbnail source", status, err)
	}
	holdCommits(t, f, "core.attachment_derivatives", "NEW.variant='preview'", "false")
	release := heldCommit(t, f)
	w := &worker.Worker{Pool: f.pool, Cfg: f.app.Cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() { _ = w.Close() })
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Tick(ctx) }()
	waitForCommitHold(t, f)
	cancel()
	// A worker that gives up on the commit removes the thumbnail now; give it
	// the time before the commit completes.
	time.Sleep(time.Second)
	release()
	if err := <-done; err != nil {
		// The cancelled tick may end other steps with an error; the commit
		// outcome is checked below.
		t.Log("worker tick ended", err)
	}
	key := committedKey(t, f, `SELECT d.storage_key FROM core.attachment_derivatives d JOIN core.attachments a ON a.id=d.attachment_id WHERE a.original_name='thumbnail-source.png' AND d.variant='preview'`)
	if _, err := os.Stat(filepath.Join(f.app.Cfg.UploadDir, key)); err != nil {
		t.Fatal("the committed thumbnail lost its file", err)
	}
}

// Every concurrent upload parsed its whole multipart body into memory before
// any limit applied (G036). An upload waits for one of four parse slots and
// holds it until its handler returns.
func TestUploadWaitsForAParseSlot(t *testing.T) {
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Parse slot"})
	held := 0
	defer func() {
		for ; held > 0; held-- {
			<-uploadParses
		}
	}()
	for ; held < cap(uploadParses); held++ {
		uploadParses <- struct{}{}
	}
	type result struct {
		status int
		err    error
	}
	image := financeReceiptTestImage(t)
	done := make(chan result, 1)
	go func() {
		status, err := uploadOriginal(f.ctx, f, generation, store.String(document["id"]), "parse-slot.png", image)
		done <- result{status, err}
	}()
	select {
	case got := <-done:
		t.Fatal("the upload did not wait for a parse slot", got.status, got.err)
	case <-time.After(time.Second):
	}
	<-uploadParses
	held--
	got := <-done
	if got.err != nil || got.status != http.StatusCreated {
		t.Fatal("upload after a slot freed", got.status, got.err)
	}
	if len(uploadParses) != held {
		t.Fatalf("the upload kept its parse slot: %d slots taken, want %d", len(uploadParses), held)
	}
}

// firstRead closes read when the server first reads the wrapped body.
type firstRead struct {
	io.Reader
	once sync.Once
	read chan struct{}
}

func (b *firstRead) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.read) })
	return b.Reader.Read(p)
}

// nativeUpload builds the request a native document form sends: the CSRF
// token is a form field and no X-CSRF-Token header is set. The test passes it
// to the server's handler, so only the server reads the body wrap returns.
func nativeUpload(t *testing.T, f *integrationFixture, generation int64, document, name string, data []byte, wrap func(io.Reader) io.Reader) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for key, text := range map[string]string{"csrf": f.app.Auth.CSRF(f.token, "session"), "generation": strconv.FormatInt(generation, 10), "capture": "false", "document_version": "1", "current": "true"} {
		if err := form.WriteField(key, text); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("file", name)
	if err == nil {
		_, err = part.Write(data)
	}
	if err == nil {
		err = form.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	server, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(f.ctx, http.MethodPost, "/api/v1/documents/"+document+"/original", wrap(&body))
	request.Host = server.Host
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set("Idempotency-Key", value.UUID())
	return request
}

// A native form sends its CSRF token inside the multipart body, and require
// parsed that body for the token before the upload waited for a parse slot, so
// native uploads escaped the four-slot bound (PR #51). The body now stays
// unread until a native upload slot is free; after its write check the upload
// holds an upload slot of its own, and both are free again when it returns.
func TestNativeUploadWaitsForAParseSlotBeforeItsBodyIsRead(t *testing.T) {
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Native parse slot"})
	held := 0
	defer func() {
		for ; held > 0; held-- {
			<-nativeUploadParses
		}
	}()
	for ; held < cap(nativeUploadParses); held++ {
		nativeUploadParses <- struct{}{}
	}
	read := make(chan struct{})
	request := nativeUpload(t, f, generation, store.String(document["id"]), "native-slot.png", financeReceiptTestImage(t), func(body io.Reader) io.Reader {
		return &firstRead{Reader: body, read: read}
	})
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.server.Config.Handler.ServeHTTP(response, request)
	}()
	select {
	case <-read:
		t.Fatal("the CSRF check read the body before a native upload slot was free")
	case <-done:
		t.Fatal("the upload did not wait for a native upload slot", response.Code, response.Body.String())
	case <-time.After(time.Second):
	}
	<-nativeUploadParses
	held--
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the upload did not finish after a native upload slot freed")
	}
	if response.Code != http.StatusCreated {
		t.Fatal("native upload after a slot freed", response.Code, response.Body.String())
	}
	if len(nativeUploadParses) != held || len(formParses) != 0 || len(uploadParses) != 0 {
		t.Fatalf("the upload kept a slot: %d native upload slots taken, want %d; %d form and %d upload slots taken, want 0", len(nativeUploadParses), held, len(formParses), len(uploadParses))
	}
}

// net/http removes the temporary files of the request it served, but require
// parses a native form on a copy of that request, so a file part beyond the
// 2 MiB the CSRF parse keeps in memory stayed in the temporary directory after
// every such upload (PR #51).
func TestNativeUploadRemovesItsTemporaryFiles(t *testing.T) {
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Spilled native upload"})
	original := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("0"), 3<<20)...)
	request := nativeUpload(t, f, generation, store.String(document["id"]), "spilled.pdf", original, func(body io.Reader) io.Reader { return body })
	response := httptest.NewRecorder()
	f.server.Config.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatal("native upload", response.Code, response.Body.String())
	}
	entries, err := os.ReadDir(temp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "multipart-") {
			t.Fatal("a temporary multipart file stayed after the upload:", entry.Name())
		}
	}
}
