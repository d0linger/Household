//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"household/internal/value"
)

// Administrative guards: an account outside the household is not found,
// and a module purge request needs an admin, a fresh sign-in (rechecked
// under the session lock), a paused module and a backup reference that can
// name a verified backup.
func TestAdministrativeRequestGuards(t *testing.T) {
	f := newIntegrationFixture(t)
	csrf := f.app.Auth.CSRF(f.token, "session")
	post := func(path string, values url.Values) (*integrationResponse, []byte, error) {
		return f.request(http.MethodPost, path, f.token, csrf, "application/x-www-form-urlencoded", strings.NewReader(values.Encode()), nil)
	}
	code := func(body []byte) string {
		var answer struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(body, &answer)
		return answer.Code
	}
	setFreshness := func(age string) {
		t.Helper()
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.sessions SET reauthenticated_at=now()-$2::interval WHERE id=$1", f.identity.SessionID, age); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("user update for an account outside the household", func(t *testing.T) {
		outsider := value.UUID()
		if _, err := f.owner.Exec(f.ctx, "INSERT INTO core.users(id,username,display_name,password_hash) VALUES($1,'guard-outsider','Outsider','not-a-login-hash')", outsider); err != nil {
			t.Fatal(err)
		}
		for name, target := range map[string]string{"unknown id": value.UUID(), "account without membership": outsider} {
			response, body, err := post("/settings/users/"+target, url.Values{"role": {"editor"}})
			if err != nil || response.StatusCode != http.StatusNotFound {
				t.Fatalf("%s: %v %s %v", name, response, body, err)
			}
		}
		var disabled bool
		if err := f.owner.QueryRow(f.ctx, "SELECT disabled_at IS NOT NULL FROM core.users WHERE id=$1", outsider).Scan(&disabled); err != nil || disabled {
			t.Fatalf("outsider changed: disabled=%v %v", disabled, err)
		}
	})

	t.Run("module purge request", func(t *testing.T) {
		const mid = "documents"
		backup := value.UUID()
		purge := func(module, confirm, reference string) (*integrationResponse, []byte, error) {
			return post("/settings/modules/"+module+"/purge", url.Values{"confirm": {confirm}, "backup_reference": {reference}})
		}
		requests := func() int {
			t.Helper()
			var n int
			if err := f.owner.QueryRow(f.ctx, "SELECT count(*) FROM core.module_purge_requests WHERE household_id=$1", f.identity.HouseholdID).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}

		state := f.app.Store.States()[mid]
		if err := f.app.Store.SetModule(f.ctx, f.identity, mid, true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
		// Guard refusals use Errorf so one run reports every guard.
		if response, body, err := purge(mid, mid, backup); err != nil || response.StatusCode != http.StatusConflict {
			t.Errorf("active module: %v %s %v", response, body, err)
		}
		state = f.app.Store.States()[mid]
		if err := f.app.Store.SetModule(f.ctx, f.identity, mid, false, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
		if response, body, err := purge("no-such-module", "no-such-module", backup); err != nil || response.StatusCode != http.StatusNotFound {
			t.Errorf("unknown module: %v %s %v", response, body, err)
		}
		for _, tc := range []struct{ name, confirm, reference string }{
			{"wrong confirmation", "shopping", backup},
			{"missing reference", mid, ""},
			{"free text reference", mid, "letzte Sicherung"},
			{"oversized reference", mid, strings.Repeat("a", 4096)},
			{"short snapshot id", mid, "0123abcd"},
		} {
			if response, _, err := purge(mid, tc.confirm, tc.reference); err != nil || response.StatusCode != http.StatusUnprocessableEntity {
				t.Errorf("%s: %v %v", tc.name, response, err)
			}
		}

		// A stale sign-in leads into the confirmation flow, not to a dead end.
		setFreshness("1 hour")
		response, body, err := purge(mid, mid, backup)
		if err != nil || response.StatusCode != http.StatusUnprocessableEntity || code(body) != "reauth_required" {
			t.Errorf("stale sign-in: status %v body %s %v", response.StatusCode, body, err)
		}

		// The identity was loaded while fresh; the session row went stale
		// before the transaction. The lock must notice.
		fresh := f.identity
		fresh.AuthenticatedAt = time.Now()
		direct := httptest.NewRequest(http.MethodPost, "/settings/modules/"+mid+"/purge", strings.NewReader(url.Values{"confirm": {mid}, "backup_reference": {backup}}.Encode()))
		direct.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		direct.Header.Set("Accept", "application/json")
		direct.SetPathValue("module", mid)
		direct = direct.WithContext(context.WithValue(f.ctx, identityKey, fresh))
		recorder := httptest.NewRecorder()
		f.app.requestPurge(recorder, direct)
		if recorder.Code != http.StatusUnprocessableEntity || code(recorder.Body.Bytes()) != "reauth_required" {
			t.Errorf("stale session row under the lock: status %d", recorder.Code)
		}
		if n := requests(); n != 0 {
			t.Fatalf("refused requests stored %d purge requests", n)
		}

		setFreshness("0 seconds")
		if response, body, err = purge(mid, mid, " "+strings.ToUpper(backup)+"\t"); err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("run reference: %v %s %v", response, body, err)
		}
		snapshot := strings.Repeat("0a", 32)
		if response, body, err = purge(mid, mid, snapshot); err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("snapshot reference: %v %s %v", response, body, err)
		}
		rows, err := f.owner.Query(f.ctx, "SELECT backup_reference FROM core.module_purge_requests WHERE household_id=$1 AND module_id=$2 AND requested_by=$3", f.identity.HouseholdID, mid, f.identity.UserID)
		if err != nil {
			t.Fatal(err)
		}
		var stored []string
		for rows.Next() {
			var reference string
			if err = rows.Scan(&reference); err != nil {
				t.Fatal(err)
			}
			stored = append(stored, reference)
		}
		rows.Close()
		want := []string{backup, snapshot}
		slices.Sort(stored)
		slices.Sort(want)
		if err = rows.Err(); err != nil || !slices.Equal(stored, want) {
			t.Fatalf("stored references %q, want %q: %v", stored, want, err)
		}

		if _, err = f.owner.Exec(f.ctx, "UPDATE core.memberships SET role='reader' WHERE household_id=$1 AND user_id=$2", f.identity.HouseholdID, f.identity.UserID); err != nil {
			t.Fatal(err)
		}
		if response, body, err = purge(mid, mid, backup); err != nil || response.StatusCode != http.StatusForbidden {
			t.Fatalf("reader: %v %s %v", response, body, err)
		}
		if n := requests(); n != 2 {
			t.Fatalf("purge requests = %d, want 2", n)
		}
	})
}
