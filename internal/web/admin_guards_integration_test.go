//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"household/internal/value"
)

// Administrative guards: an account outside the household is not found.
func TestAdministrativeRequestGuards(t *testing.T) {
	f := newIntegrationFixture(t)
	csrf := f.app.Auth.CSRF(f.token, "session")
	post := func(path string, values url.Values) (*integrationResponse, []byte, error) {
		return f.request(http.MethodPost, path, f.token, csrf, "application/x-www-form-urlencoded", strings.NewReader(values.Encode()), nil)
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
}
