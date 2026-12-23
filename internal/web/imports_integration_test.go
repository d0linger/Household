//go:build integration

package web

import (
	"bytes"
	"encoding/csv"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"household/internal/value"
)

// The flat CSV handlers end to end: upload creates a reviewed preview batch,
// only writers may stage or confirm it, confirmation is once-only, a batch
// with row errors cannot be confirmed, and the export neutralizes formulas
// even behind invisible leading characters.
func TestCSVImportConfirmAndExportHandlers(t *testing.T) {
	f := newIntegrationFixture(t)
	csrf := f.app.Auth.CSRF(f.token, "session")
	upload := func(content string) (*integrationResponse, []byte, error) {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("file", "stores.csv")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		return f.request(http.MethodPost, "/api/v1/m/shopping/stores/import", f.token, csrf, form.FormDataContentType(), &body, nil)
	}
	latestBatch := func() (id string, rows, valid, failures int) {
		t.Helper()
		if err := f.owner.QueryRow(f.ctx, `SELECT id,row_count,valid_count,error_count FROM core.import_batches
 WHERE module_id='shopping' AND entity='stores' ORDER BY created_at DESC,id LIMIT 1`).Scan(&id, &rows, &valid, &failures); err != nil {
			t.Fatal(err)
		}
		return id, rows, valid, failures
	}
	confirm := func(batch string) (*integrationResponse, []byte, error) {
		return f.request(http.MethodPost, "/api/v1/core/imports/shopping/stores/"+batch+"/confirm", f.token, csrf, "", nil, nil)
	}
	stores := func() int {
		t.Helper()
		var n int
		if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM shopping.stores WHERE household_id=$1", f.identity.HouseholdID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	setRole := func(role string) {
		t.Helper()
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.memberships SET role=$3 WHERE household_id=$1 AND user_id=$2", f.identity.HouseholdID, f.identity.UserID, role); err != nil {
			t.Fatal(err)
		}
	}

	formula := "\ufeff=HYPERLINK(\"https://example.invalid\")"
	note := "\u200b@SUM(1)"
	valid := "name,note\r\n\"" + strings.ReplaceAll(formula, `"`, `""`) + "\"," + note + "\r\nKiosk,Regal 3\r\n"
	response, body, err := upload(valid)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("upload: %v %s %v", response, body, err)
	}
	batch, rows, validRows, failures := latestBatch()
	if rows != 2 || validRows != 2 || failures != 0 {
		t.Fatalf("preview batch rows=%d valid=%d errors=%d", rows, validRows, failures)
	}
	if response, body, err = upload("name,owner\r\nKiosk,x\r\n"); err != nil || response.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown header accepted: %v %s %v", response, body, err)
	}

	setRole("reader")
	if response, body, err = upload(valid); err != nil || response.StatusCode != http.StatusForbidden {
		t.Fatalf("reader staged an import: %v %s %v", response, body, err)
	}
	if response, body, err = confirm(batch); err != nil || response.StatusCode != http.StatusForbidden {
		t.Fatalf("reader confirmed an import: %v %s %v", response, body, err)
	}
	setRole("admin")
	if stores() != 0 {
		t.Fatal("a refused request created records")
	}

	if response, body, err = confirm(value.UUID()); err != nil || response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown batch: %v %s %v", response, body, err)
	}
	for attempt := range 2 {
		if response, body, err = confirm(batch); err != nil || response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/m/shopping/stores" {
			t.Fatalf("confirm attempt %d: %v %s %v", attempt, response, body, err)
		}
	}
	if n := stores(); n != 2 {
		t.Fatalf("confirmation retry created %d stores, want 2", n)
	}

	// A preview with a row error stays unconfirmable.
	if response, body, err = upload("name,note\r\n,ohne Namen\r\n"); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("upload with a row error: %v %s %v", response, body, err)
	}
	invalid, _, _, failures := latestBatch()
	if failures != 1 {
		t.Fatalf("row error not counted: %d", failures)
	}
	if response, body, err = confirm(invalid); err != nil || response.StatusCode != http.StatusConflict {
		t.Fatalf("batch with errors confirmed: %v %s %v", response, body, err)
	}

	response, body, err = f.request(http.MethodGet, "/api/v1/m/shopping/stores/export.csv", f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("export: %v %v", response, err)
	}
	exported, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	cells := map[string]bool{}
	for _, row := range exported[1:] {
		for _, cell := range row {
			cells[cell] = true
		}
	}
	for _, want := range []string{"'" + formula, "'" + note, "Kiosk", "Regal 3"} {
		if !cells[want] {
			t.Fatalf("export lacks %q; cells %q", want, exported)
		}
	}
}
