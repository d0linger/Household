package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"household/internal/auth"
	"household/internal/config"
	"household/internal/value"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A browser error report is answered with 204 even when the report limiter
// cannot reach the database, so pages never retry; the failure itself is
// logged, because it hides a database problem.
func TestClientErrorLogsAnUnavailableLimiter(t *testing.T) {
	poolConfig, err := pgxpool.ParseConfig("postgres://household_app@db.invalid:5432/household")
	if err != nil {
		t.Fatal(err)
	}
	poolConfig.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("database unavailable")
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	service, err := auth.New(pool, config.Config{CSRFSecret: strings.Repeat("s", 32), EncryptionKey: strings.Repeat("e", 32), RateSecret: strings.Repeat("r", 32)})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s := &Server{Auth: service, Log: slog.New(slog.NewJSONHandler(&logs, nil))}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/core/client-errors", strings.NewReader(`{"name":"TypeError","source":"app.js","line":1,"column":2}`))
	request = request.WithContext(context.WithValue(request.Context(), identityKey, auth.Identity{UserID: value.UUID(), HouseholdID: value.UUID()}))
	response := httptest.NewRecorder()
	s.clientError(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("status %d, want 204", response.Code)
	}
	if !strings.Contains(logs.String(), "client error limit unavailable") || strings.Contains(logs.String(), "browser script error") {
		t.Fatalf("the limiter failure was not logged, or the unlimited report was: %s", logs.String())
	}
}
