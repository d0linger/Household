//go:build integration

package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"household/internal/store"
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
