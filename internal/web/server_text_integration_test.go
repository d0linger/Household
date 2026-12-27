//go:build integration

package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"household/internal/store"
	"household/internal/value"

	"github.com/jackc/pgx/v5/pgconn"
)

// Text PostgreSQL cannot store (NUL, invalid UTF-8, \u0000 in jsonb) is a
// correctable request: validators refuse it early, and anything that still
// reaches the database is answered with 422 instead of a logged 500.
func TestInvalidTextIsACorrectableRequest(t *testing.T) {
	f := newIntegrationFixture(t)
	for _, probe := range []struct {
		name, sql, value, code string
	}{
		{"NUL in text", "SELECT $1::text", "a\x00b", "22021"},
		{"invalid UTF-8 in text", "SELECT $1::text", "a\xffb", "22021"},
		{"escaped NUL in jsonb", "SELECT $1::jsonb", `{"a":"\u0000"}`, "22P05"},
	} {
		var pgerr *pgconn.PgError
		if _, err := f.pool.Exec(f.ctx, probe.sql, probe.value); !errors.As(err, &pgerr) || pgerr.Code != probe.code {
			t.Fatalf("%s: PostgreSQL returned %v, want SQLSTATE %s", probe.name, err, probe.code)
		}
	}
	state := f.app.Store.States()["documents"]
	if state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "documents", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}
	csrf := f.app.Auth.CSRF(f.token, "session")
	expectInvalidText := func(name string, response *integrationResponse, body []byte, err error) {
		t.Helper()
		if err != nil || response.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %v body %s err %v, want 422", name, response, body, err)
		}
		var payload map[string]string
		if json.Unmarshal(body, &payload) != nil || payload["error"] == "" {
			t.Fatalf("%s: no actionable error in %s", name, body)
		}
	}
	for _, search := range []string{"%00", "%FF", "Rech%00nung"} {
		response, body, err := f.request(http.MethodGet, "/api/v1/documents/library?search="+search, f.token, "", "", nil, nil)
		expectInvalidText("library search "+search, response, body, err)
	}
	command := func(action, data string) (*integrationResponse, []byte, error) {
		raw, _ := json.Marshal(store.DocumentCommand{Generation: 1, Action: action, Data: json.RawMessage(data)})
		return f.request(http.MethodPost, "/api/v1/documents/commands", f.token, csrf, "application/json", bytes.NewReader(raw), map[string]string{"Idempotency-Key": value.UUID()})
	}
	response, body, err := command("save", `{"title":"Rech\u0000nung","category":"","issuer":"","notes":"","document_type":"other","fields":{},"reviewed":false}`)
	expectInvalidText("document title", response, body, err)
	// The view name has no NUL check of its own: the central mapping answers it.
	response, body, err = command("view", `{"name":"Ansicht\u0000","filters":{}}`)
	expectInvalidText("saved view name", response, body, err)
	if !strings.Contains(string(body), "ungültige Zeichen") {
		t.Fatalf("saved view name: unexpected message %s", body)
	}
	var documents int
	if err = f.owner.QueryRow(f.ctx, "SELECT count(*) FROM documents.documents").Scan(&documents); err != nil || documents != 0 {
		t.Fatalf("invalid text stored %d documents: %v", documents, err)
	}
}
