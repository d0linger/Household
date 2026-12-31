//go:build integration

package web

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/store"
	"household/internal/value"
)

// stalledBody signals its first read and then blocks until release is
// closed, after which it fails. A request that parses it holds its parse slot
// until the test lets it go.
type stalledBody struct {
	read    chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (b *stalledBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.read) })
	<-b.release
	return 0, io.ErrUnexpectedEOF
}

// require parsed native forms under the four slots that authorized uploads
// need, before it checked the form's CSRF token or the user's write
// permission, so four stalled native forms, even of users who cannot upload,
// made every upload wait (PR #51). Native forms now parse under slots of their
// own, and an upload takes an upload slot only after its write check.
func TestNativeFormParsesDoNotHoldTheUploadSlots(t *testing.T) {
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Separate upload slots"})
	image := financeReceiptTestImage(t)
	release := make(chan struct{})
	var once sync.Once
	releaseStalled := func() { once.Do(func() { close(release) }) }
	var stalled sync.WaitGroup
	defer func() {
		releaseStalled()
		stalled.Wait()
	}()
	for i := 0; i < cap(uploadParses); i++ {
		body := &stalledBody{read: make(chan struct{}), release: release}
		request := nativeUpload(t, f, generation, store.String(document["id"]), "stalled.png", nil, func(io.Reader) io.Reader { return body })
		stalled.Add(1)
		go func() {
			defer stalled.Done()
			f.server.Config.Handler.ServeHTTP(httptest.NewRecorder(), request)
		}()
		select {
		case <-body.read:
		case <-time.After(30 * time.Second):
			t.Fatal("a native form was not parsed")
		}
	}
	type result struct {
		status int
		err    error
	}
	done := make(chan result, 1)
	go func() {
		status, err := uploadOriginal(f.ctx, f, generation, store.String(document["id"]), "separate-slots.png", image)
		done <- result{status, err}
	}()
	var got result
	select {
	case got = <-done:
	case <-time.After(30 * time.Second):
		releaseStalled()
		<-done
		t.Fatal("the upload waited for the slots of native forms parsed before their CSRF check")
	}
	if got.err != nil || got.status != http.StatusCreated {
		t.Fatal("the upload beside four stalled native forms did not finish; it waits for their parse slots:", got.status, got.err)
	}
	releaseStalled()
	stalled.Wait()
	if len(uploadParses) != 0 {
		t.Fatalf("%d upload slots are still taken", len(uploadParses))
	}
}

// readerSession signs in a new reader member and returns its session token.
func readerSession(t *testing.T, f *integrationFixture, username string) string {
	t.Helper()
	member := shoppingTestMember(t, f, username, "reader")
	token, _, err := f.app.Auth.Login(f.ctx, member.Username, integrationPassword, "", "127.0.0.1", username)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// nativeCSVPreview returns the request of the native CSV import form of the
// shopping lists, which sends its CSRF token inside the multipart body, as the
// session of token.
func nativeCSVPreview(t *testing.T, f *integrationFixture, token string, csv []byte, wrap func(io.Reader) io.Reader) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	err := form.WriteField("csrf", f.app.Auth.CSRF(token, "session"))
	var part io.Writer
	if err == nil {
		part, err = form.CreateFormFile("file", "lists.csv")
	}
	if err == nil {
		_, err = part.Write(csv)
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
	request := httptest.NewRequestWithContext(f.ctx, http.MethodPost, "/api/v1/m/shopping/lists/import", wrap(&body))
	request.Host = server.Host
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: token})
	request.Header.Set("Content-Type", form.FormDataContentType())
	return request
}

// stagedListImports counts the staged import rows of shopping lists named name.
func stagedListImports(t *testing.T, f *integrationFixture, name string) int {
	t.Helper()
	var staged int
	if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.import_rows r JOIN core.import_batches b ON b.id=r.batch_id WHERE b.module_id='shopping' AND b.entity='lists' AND r.normalized_values->>'name'=$1", name).Scan(&staged); err != nil {
		t.Fatal(err)
	}
	return staged
}

// require parsed the native CSV import, whose CSRF token is inside the body,
// under the four form slots that every native form shares, so four stalled
// native forms, a member's own uploads among them, made every CSV preview
// wait, and the handler parsed an import whose token came in a header under
// no slot at all (PR #51, CodeRabbit review round 8). The import, which
// serves only members who may write, now refuses any other member before its
// body is read and reads every other import body under slots of its own.
// Native uploads have parsed under slots of their own since round 13, so the
// first subtest stalls ordinary forms to fill the form slots (PR #55 review).
func TestNativeCSVImportParsesUnderSlotsOfItsOwn(t *testing.T) {
	f := newIntegrationFixture(t)
	if state := f.app.Store.States()["shopping"]; state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "shopping", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}
	reader := readerSession(t, f, "csv-import-reader")

	t.Run("stalled forms leave the CSV preview free", func(t *testing.T) {
		release := make(chan struct{})
		var once sync.Once
		releaseStalled := func() { once.Do(func() { close(release) }) }
		var stalled sync.WaitGroup
		defer func() {
			releaseStalled()
			stalled.Wait()
		}()
		for i := 0; i < cap(formParses); i++ {
			body := &stalledBody{read: make(chan struct{}), release: release}
			request := memberForm(t, f, f.token, "/settings/modules/slot-check", false, nil, func(io.Reader) io.Reader { return body })
			stalled.Add(1)
			go func() {
				defer stalled.Done()
				f.server.Config.Handler.ServeHTTP(httptest.NewRecorder(), request)
			}()
			select {
			case <-body.read:
			case <-time.After(30 * time.Second):
				t.Fatal("a form of the member who may write was not parsed")
			}
		}
		if len(formParses) != cap(formParses) {
			t.Fatalf("the stalled forms hold %d of %d form slots", len(formParses), cap(formParses))
		}
		preview := nativeCSVPreview(t, f, f.token, []byte("name\nSeparate import slots\n"), func(body io.Reader) io.Reader { return body })
		response := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.server.Config.Handler.ServeHTTP(response, preview)
		}()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			releaseStalled()
			<-done
			t.Fatal("the CSV preview waited for the form slots of four stalled forms")
		}
		if staged := stagedListImports(t, f, "Separate import slots"); response.Code != http.StatusOK || staged != 1 {
			t.Fatal("the CSV preview beside four stalled forms did not stage its batch:", response.Code, staged)
		}
		releaseStalled()
		stalled.Wait()
		if len(formParses) != 0 || len(importParses) != 0 {
			t.Fatalf("slots stayed taken after the requests returned: %d form slots, %d import slots", len(formParses), len(importParses))
		}
	})

	t.Run("the import of a reader is refused unread", func(t *testing.T) {
		release := make(chan struct{})
		var once sync.Once
		releaseStalled := func() { once.Do(func() { close(release) }) }
		defer releaseStalled()
		body := &stalledBody{read: make(chan struct{}), release: release}
		request := nativeCSVPreview(t, f, reader, nil, func(io.Reader) io.Reader { return body })
		response := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.server.Config.Handler.ServeHTTP(response, request)
		}()
		select {
		case <-done:
		case <-body.read:
			releaseStalled()
			<-done
			t.Fatal("the body of a reader's import was read before the import was refused")
		case <-time.After(30 * time.Second):
			releaseStalled()
			<-done
			t.Fatal("the import of a reader was not answered")
		}
		if response.Code != http.StatusForbidden {
			t.Fatal("the import of a reader was not refused:", response.Code)
		}
		if len(formParses) != 0 || len(importParses) != 0 {
			t.Fatalf("the refused import kept a slot: %d form slots, %d import slots", len(formParses), len(importParses))
		}
	})
	t.Run("an import with its token in a header waits for an import slot", func(t *testing.T) {
		held := 0
		done := make(chan struct{})
		started := false
		requestCtx, cancel := context.WithCancel(t.Context())
		defer func() {
			for ; held > 0; held-- {
				<-importParses
			}
			// The hook goes only after the request stopped using it: end the
			// request and wait for it, so a request paused at the hook never
			// races with clearing it.
			cancel()
			if started {
				<-done
			}
			parseSlotHook = nil
		}()
		for ; held < cap(importParses); held++ {
			importParses <- struct{}{}
		}
		// The hook reports the request at the full import pool, so the test
		// knows it waits there rather than guessing from a timer.
		waiting := make(chan struct{}, 1)
		parseSlotHook = func(pool chan struct{}) {
			if pool == importParses {
				select {
				case waiting <- struct{}{}:
				default:
				}
			}
		}
		read := make(chan struct{})
		request := nativeCSVPreview(t, f, f.token, []byte("name\nHeader token import\n"), func(body io.Reader) io.Reader {
			return &firstRead{Reader: body, read: read}
		})
		request.Header.Set("X-CSRF-Token", f.app.Auth.CSRF(f.token, "session"))
		request = request.WithContext(requestCtx)
		response := httptest.NewRecorder()
		started = true
		go func() {
			defer close(done)
			f.server.Config.Handler.ServeHTTP(response, request)
		}()
		select {
		case <-waiting:
		case <-read:
			t.Fatal("the import read its body before an import slot was free")
		case <-done:
			t.Fatal("the import did not wait for an import slot:", response.Code)
		case <-time.After(30 * time.Second):
			t.Fatal("the import never waited for an import slot")
		}
		select {
		case <-read:
			t.Fatal("the import read its body before an import slot was free")
		default:
		}
		<-importParses
		held--
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("the import did not finish after an import slot freed")
		}
		if staged := stagedListImports(t, f, "Header token import"); response.Code != http.StatusOK || staged != 1 {
			t.Fatal("the import after an import slot freed did not stage its batch:", response.Code, staged)
		}
		if len(importParses) != held || len(formParses) != 0 {
			t.Fatalf("the import kept a slot: %d import slots taken, want %d; %d form slots taken, want 0", len(importParses), held, len(formParses))
		}
	})
}

// recipeImportPreview returns a recipe import preview request with one
// household-v1 file as the session of f. The recipe import page sends its
// CSRF token in a header; a native form sends it inside the body.
func recipeImportPreview(t *testing.T, f *integrationFixture, native bool, wrap func(io.Reader) io.Reader) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	var err error
	if native {
		err = form.WriteField("csrf", f.app.Auth.CSRF(f.token, "session"))
	}
	if err == nil {
		err = form.WriteField("profile", "household-v1")
	}
	var part io.Writer
	if err == nil {
		part, err = form.CreateFormFile("file", "recipes.json")
	}
	if err == nil {
		_, err = part.Write([]byte(`{"format":"household-recipe","version":1,"recipes":[{"title":"Slot soup","servings":"1","ingredients":[],"steps":[]}]}`))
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
	request := httptest.NewRequestWithContext(f.ctx, http.MethodPost, "/api/v1/recipe-imports/previews", wrap(&body))
	request.Host = server.Host
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", form.FormDataContentType())
	if !native {
		request.Header.Set("X-CSRF-Token", f.app.Auth.CSRF(f.token, "session"))
	}
	return request
}

// memberForm returns a multipart request to path as the session of token,
// with fields in the body. Its CSRF token comes in a header when header is
// set, and otherwise inside the body, as a native form sends it.
func memberForm(t *testing.T, f *integrationFixture, token, path string, header bool, fields [][2]string, wrap func(io.Reader) io.Reader) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if !header {
		fields = append([][2]string{{"csrf", f.app.Auth.CSRF(token, "session")}}, fields...)
	}
	for _, field := range fields {
		if err := form.WriteField(field[0], field[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	server, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(f.ctx, http.MethodPost, path, wrap(&body))
	request.Host = server.Host
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: token})
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", form.FormDataContentType())
	if header {
		request.Header.Set("X-CSRF-Token", f.app.Auth.CSRF(token, "session"))
	}
	return request
}

// require parsed the forms of all members under the same four form slots, and
// a native upload waited for one of them before its write check, so four
// stalled forms of a reader, native ones or ones whose token comes in a
// header, made the native uploads and other forms of every member who may
// write wait (PR #51, CodeRabbit review round 12, first raised on 91342d3).
// Members who cannot write now parse their forms under slots of their own,
// which still bound them: a fifth form of the reader waits before its body is
// read. Since round 13 a native upload of a member who may write parses under
// native upload slots, so a native form of such a member elsewhere checks the
// form slots of members who may write.
func TestReaderFormsDoNotHoldTheFormSlotsOfWriters(t *testing.T) {
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	reader := readerSession(t, f, "form-slot-reader")
	for _, tc := range []struct {
		name   string
		header bool
		path   string
	}{
		{"native forms", false, "/api/v1/documents/" + value.UUID() + "/original"},
		{"forms with the token in a header", true, "/settings/modules/slot-check"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Reader form slots, " + tc.name})
			release := make(chan struct{})
			var once sync.Once
			releaseStalled := func() { once.Do(func() { close(release) }) }
			// pending counts every request of the subtest still being served.
			var pending sync.WaitGroup
			defer func() {
				releaseStalled()
				pending.Wait()
			}()
			for i := 0; i < cap(formParses); i++ {
				body := &stalledBody{read: make(chan struct{}), release: release}
				request := memberForm(t, f, reader, tc.path, tc.header, nil, func(io.Reader) io.Reader { return body })
				pending.Add(1)
				go func() {
					defer pending.Done()
					f.server.Config.Handler.ServeHTTP(httptest.NewRecorder(), request)
				}()
				select {
				case <-body.read:
				case <-time.After(30 * time.Second):
					t.Fatal("a form of the reader was not parsed")
				}
			}
			// The native upload of a member who may write still finishes.
			upload := nativeUpload(t, f, generation, store.String(document["id"]), "writer.pdf", []byte("%PDF-1.4\nwriter upload\n"), func(body io.Reader) io.Reader { return body })
			response := httptest.NewRecorder()
			done := make(chan struct{})
			pending.Add(1)
			go func() {
				defer pending.Done()
				defer close(done)
				f.server.Config.Handler.ServeHTTP(response, upload)
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the native upload of a member who may write waited for the form slots of the reader's stalled forms")
			}
			if response.Code != http.StatusCreated {
				t.Fatal("native upload beside the reader's stalled forms:", response.Code, response.Body.String())
			}
			// So does a native form of a member who may write elsewhere, which
			// takes one of the form slots of such members.
			writerRead := make(chan struct{})
			writerForm := memberForm(t, f, f.token, "/settings/modules/slot-check", false, nil, func(body io.Reader) io.Reader { return &firstRead{Reader: body, read: writerRead} })
			writerDone := make(chan struct{})
			pending.Add(1)
			go func() {
				defer pending.Done()
				defer close(writerDone)
				f.server.Config.Handler.ServeHTTP(httptest.NewRecorder(), writerForm)
			}()
			select {
			case <-writerDone:
			case <-time.After(30 * time.Second):
				t.Fatal("the form of a member who may write waited for the form slots of the reader's stalled forms")
			}
			select {
			case <-writerRead:
			default:
				t.Fatal("the form of a member who may write was answered without its body being read")
			}
			// A fifth form of the reader waits for a slot before its body is
			// read.
			read := make(chan struct{})
			fifth := memberForm(t, f, reader, tc.path, tc.header, nil, func(body io.Reader) io.Reader { return &firstRead{Reader: body, read: read} })
			answered := make(chan struct{})
			pending.Add(1)
			go func() {
				defer pending.Done()
				defer close(answered)
				f.server.Config.Handler.ServeHTTP(httptest.NewRecorder(), fifth)
			}()
			select {
			case <-read:
				t.Fatal("the body of a fifth form of the reader was read while four of its forms held their slots")
			case <-answered:
				t.Fatal("the fifth form of the reader was answered while four of its forms held their slots, without waiting for a slot")
			case <-time.After(2 * time.Second):
			}
			releaseStalled()
			select {
			case <-answered:
			case <-time.After(30 * time.Second):
				t.Fatal("the fifth form of the reader was not answered after its slots were free")
			}
			select {
			case <-read:
			default:
				t.Fatal("the fifth form of the reader was answered without its body being read")
			}
			pending.Wait()
			if len(formParses) != 0 || len(readerParses) != 0 || len(nativeUploadParses) != 0 || len(uploadParses) != 0 {
				t.Fatalf("slots still taken: %d form, %d reader, %d native upload, %d upload", len(formParses), len(readerParses), len(nativeUploadParses), len(uploadParses))
			}
		})
	}
}

// A native upload of a member who may write waited for one of the form slots
// that every other form of such members takes, so four stalled forms of a
// member who may write, on any route, made native uploads wait while the
// upload slots were free (PR #51, CodeRabbit review round 13). A native
// upload of such a member now parses under slots of its own.
func TestNativeUploadsDoNotWaitForTheFormSlotsOfWriters(t *testing.T) {
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Native upload beside writer forms"})
	release := make(chan struct{})
	var once sync.Once
	releaseStalled := func() { once.Do(func() { close(release) }) }
	// pending counts every request of the test still being served.
	var pending sync.WaitGroup
	defer func() {
		releaseStalled()
		pending.Wait()
	}()
	for i := 0; i < cap(formParses); i++ {
		body := &stalledBody{read: make(chan struct{}), release: release}
		request := memberForm(t, f, f.token, "/settings/modules/slot-check", false, nil, func(io.Reader) io.Reader { return body })
		pending.Add(1)
		go func() {
			defer pending.Done()
			f.server.Config.Handler.ServeHTTP(httptest.NewRecorder(), request)
		}()
		select {
		case <-body.read:
		case <-time.After(30 * time.Second):
			t.Fatal("a native form of the member who may write was not parsed")
		}
	}
	upload := nativeUpload(t, f, generation, store.String(document["id"]), "beside-forms.pdf", []byte("%PDF-1.4\nbeside writer forms\n"), func(body io.Reader) io.Reader { return body })
	response := httptest.NewRecorder()
	done := make(chan struct{})
	pending.Add(1)
	go func() {
		defer pending.Done()
		defer close(done)
		f.server.Config.Handler.ServeHTTP(response, upload)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the native upload waited for the form slots of stalled forms of a member who may write")
	}
	if response.Code != http.StatusCreated {
		t.Fatal("native upload beside four stalled forms:", response.Code, response.Body.String())
	}
	releaseStalled()
	pending.Wait()
	if len(formParses) != 0 || len(nativeUploadParses) != 0 || len(uploadParses) != 0 {
		t.Fatalf("slots still taken: %d form, %d native upload, %d upload", len(formParses), len(nativeUploadParses), len(uploadParses))
	}
}

// The recipe import page sends its CSRF token in a header, so require left the
// body alone and the handler parsed it under no slot: concurrent imports of a
// member who may write held any number of parsed bodies at once (PR #51,
// CodeRabbit review round 9). The handler now parses such a body under one of
// four recipe import slots, taken after its write check and free again when it
// returns; a native form, which require parsed under a form slot, takes none.
func TestRecipeImportParsesUnderSlotsOfItsOwn(t *testing.T) {
	f := newIntegrationFixture(t)
	if state := f.app.Store.States()["recipes"]; state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "recipes", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}
	held := 0
	defer func() {
		for ; held > 0; held-- {
			<-recipeParses
		}
	}()
	for ; held < cap(recipeParses); held++ {
		recipeParses <- struct{}{}
	}

	t.Run("a native form parsed by require takes no recipe slot", func(t *testing.T) {
		request := recipeImportPreview(t, f, true, func(body io.Reader) io.Reader { return body })
		response := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.server.Config.Handler.ServeHTTP(response, request)
		}()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			<-recipeParses
			held--
			<-done
			t.Fatal("a native form that require parsed waited for a recipe slot")
		}
		// The recipe API takes exactly one file and one profile, so it refuses
		// the native form for its CSRF field; what counts here is that the form
		// was answered without a recipe slot.
		if response.Code != http.StatusUnprocessableEntity || len(recipeParses) != held || len(formParses) != 0 {
			t.Fatalf("native form: status %d; %d recipe slots taken, want %d; %d form slots taken, want 0", response.Code, len(recipeParses), held, len(formParses))
		}
	})

	t.Run("an import with its token in a header waits for a recipe slot", func(t *testing.T) {
		read := make(chan struct{})
		request := recipeImportPreview(t, f, false, func(body io.Reader) io.Reader {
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
			<-done
			t.Fatal("the recipe import read its body before a recipe slot was free")
		case <-done:
			t.Fatal("the recipe import did not wait for a recipe slot:", response.Code, response.Body.String())
		case <-time.After(time.Second):
		}
		<-recipeParses
		held--
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("the recipe import did not finish after a recipe slot freed")
		}
		if response.Code != http.StatusCreated {
			t.Fatal("recipe import after a recipe slot freed:", response.Code, response.Body.String())
		}
		if len(recipeParses) != held || len(formParses) != 0 {
			t.Fatalf("the recipe import kept a slot: %d recipe slots taken, want %d; %d form slots taken, want 0", len(recipeParses), held, len(formParses))
		}
	})
}

// headerTokenForm returns a multipart request to path as the session of f,
// with fields in the body and its CSRF token in a header.
func headerTokenForm(t *testing.T, f *integrationFixture, path string, fields [][2]string, wrap func(io.Reader) io.Reader) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, field := range fields {
		if err := form.WriteField(field[0], field[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	server, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(f.ctx, http.MethodPost, path, wrap(&body))
	request.Host = server.Host
	request.AddCookie(&http.Cookie{Name: f.app.cookieName(), Value: f.token})
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set("X-CSRF-Token", f.app.Auth.CSRF(f.token, "session"))
	return request
}

// A handler parses a multipart body whose token came in a header on its first
// form access, and require left such a body to it under no slot: header-token
// multipart requests to any form handler, such as the module switch, held any
// number of parsed bodies at once (PR #51, found while fixing CodeRabbit review
// round 9). require now holds a form slot for such a body until the handler
// returns, unless the handler takes a parse slot of its own after its write
// check: the uploads and the recipe import, which must not wait for form slots.
func TestHeaderTokenFormsParseUnderFormSlots(t *testing.T) {
	f := newIntegrationFixture(t)
	held := 0
	defer func() {
		for ; held > 0; held-- {
			<-formParses
		}
	}()
	for ; held < cap(formParses); held++ {
		formParses <- struct{}{}
	}

	t.Run("uploads and the recipe import take no form slot", func(t *testing.T) {
		record := value.UUID()
		for _, path := range []string{
			"/api/v1/m/shopping/lists/" + record + "/attachments",
			"/api/v1/documents/" + record + "/original",
			"/api/v1/meters/readings/" + record + "/photo",
			"/api/v1/recipe-imports/previews",
		} {
			request := headerTokenForm(t, f, path, [][2]string{{"generation", "1"}}, func(body io.Reader) io.Reader { return body })
			response := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				f.server.Config.Handler.ServeHTTP(response, request)
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				<-formParses
				held--
				<-done
				t.Fatal("the request waited for a form slot:", path)
			}
			if len(formParses) != held {
				t.Fatalf("%s: %d form slots taken, want %d", path, len(formParses), held)
			}
		}
	})

	t.Run("a header-token form elsewhere waits for a form slot", func(t *testing.T) {
		read := make(chan struct{})
		request := headerTokenForm(t, f, "/settings/modules/slot-check", [][2]string{{"version", "0"}, {"enabled", "true"}}, func(body io.Reader) io.Reader {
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
			<-done
			t.Fatal("the form read its body before a form slot was free")
		case <-done:
			t.Fatal("the form did not wait for a form slot:", response.Code, response.Body.String())
		case <-time.After(time.Second):
		}
		<-formParses
		held--
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("the form did not finish after a form slot freed")
		}
		select {
		case <-read:
		default:
			t.Fatal("the module switch answered without reading its form:", response.Code, response.Body.String())
		}
		if len(formParses) != held {
			t.Fatalf("the form kept its slot: %d form slots taken, want %d", len(formParses), held)
		}
	})
}

// The language switch also serves visitors without a session, before any CSRF
// check, and its first form access parsed a multipart body under no slot (PR
// #51, found while fixing CodeRabbit review round 9). It now parses only the
// URL-encoded form its page sends and leaves a multipart body unread.
func TestLanguageSwitchLeavesMultipartBodiesUnread(t *testing.T) {
	f := newIntegrationFixture(t)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("locale", "en"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	server, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan struct{})
	request := httptest.NewRequestWithContext(f.ctx, http.MethodPost, "/language", &firstRead{Reader: &body, read: read})
	request.Host = server.Host
	request.Header.Set("Content-Type", form.FormDataContentType())
	response := httptest.NewRecorder()
	f.server.Config.Handler.ServeHTTP(response, request)
	select {
	case <-read:
		t.Fatal("the language switch read a multipart body:", response.Code, response.Body.String())
	default:
	}
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatal("multipart language switch:", response.Code, response.Body.String())
	}
}

// An upload freed its upload slot when it returned, and require removed the
// temporary files of its body only afterwards, so the next upload could start
// its parse while the files of the previous body were still there (PR #51,
// CodeRabbit review round 10). The upload now removes them itself before it
// frees its slot. A body that require parses keeps at most 2 MiB in memory,
// so a larger native upload has temporary files. The test parses one that
// way and calls the handler without require, which would remove them only
// after the slot is free. It takes the handler's slot token itself, so that
// the handler's release waits until the test gives the token back: the files
// must be gone while the handler waits there (PR #51, CodeRabbit review round
// 11), and an upload that freed its slot first would wait with its files.
func TestUploadRemovesItsTemporaryFilesBeforeItsSlotIsFree(t *testing.T) {
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	spilled := func() int {
		t.Helper()
		entries, err := os.ReadDir(temp)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "multipart-") {
				count++
			}
		}
		return count
	}
	f := newIntegrationFixture(t)
	generation := enableDocumentsForUpload(t, f)
	document, _ := auditCreate(t, f, "documents", "documents", store.Record{"title": "Slot cleanup upload"})
	id := store.String(document["id"])
	original := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("0"), 3<<20)...)
	request := nativeUpload(t, f, generation, id, "spilled.pdf", original, func(body io.Reader) io.Reader { return body })
	if err := request.ParseMultipartForm(2 << 20); err != nil {
		t.Fatal(err)
	}
	if spilled() == 0 {
		t.Fatal("the parsed upload left no temporary file to remove")
	}
	requestID := value.UUID()
	ctx := context.WithValue(request.Context(), identityKey, f.identity)
	ctx = audit.WithActor(ctx, f.identity.UserID, f.identity.HouseholdID)
	ctx = context.WithValue(ctx, traceKey, requestID)
	ctx = audit.WithRequest(ctx, requestID)
	request = request.WithContext(ctx)
	request.SetPathValue("id", id)
	// The test holds every image slot, so the handler stops with its upload
	// slot taken. Whatever happens, the test frees what it holds, gives back
	// a token it owes and waits for the handler.
	heldImages, owed := 0, false
	returned := make(chan struct{})
	started := false
	defer func() {
		for ; heldImages > 0; heldImages-- {
			<-f.app.imageSlots
		}
		if owed {
			uploadParses <- struct{}{}
		}
		if started {
			select {
			case <-returned:
			case <-time.After(30 * time.Second):
				t.Error("the upload did not return")
			}
		}
	}()
	for ; heldImages < cap(f.app.imageSlots); heldImages++ {
		f.app.imageSlots <- struct{}{}
	}
	response := httptest.NewRecorder()
	started = true
	go func() {
		defer close(returned)
		f.app.documentUpload(response, request)
	}()
	deadline := time.Now().Add(30 * time.Second)
	for len(uploadParses) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the upload took no upload slot")
		}
		time.Sleep(time.Millisecond)
	}
	// With the handler's token taken, its release waits for the test.
	<-uploadParses
	owed = true
	for ; heldImages > 0; heldImages-- {
		<-f.app.imageSlots
	}
	deadline = time.Now().Add(30 * time.Second)
	for spilled() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the upload waited to free its slot with the temporary files of its body")
		}
		time.Sleep(10 * time.Millisecond)
	}
	uploadParses <- struct{}{}
	owed = false
	select {
	case <-returned:
	case <-time.After(30 * time.Second):
		t.Fatal("the upload did not return after its slot was free")
	}
	if response.Code != http.StatusCreated || len(uploadParses) != 0 {
		t.Fatalf("upload: status %d, %d upload slots taken: %s", response.Code, len(uploadParses), response.Body.String())
	}
}
