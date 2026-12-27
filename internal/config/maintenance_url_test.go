package config

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// A query parameter applied after the URL's authority and path must not move
// the live-restore maintenance connection to another role, database or server.
func TestServerMaintenanceURLIgnoresTargetOverrides(t *testing.T) {
	source := "postgres://household_owner:owner@db:5432/household?sslmode=require&user=household_owner&password=owner" +
		"&database=household&dbname=household&host=elsewhere&port=6543&Port=7654&application_name=web"
	derived, err := ServerMaintenanceURL(source, "superuser-secret")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(derived)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.User != "postgres" || cfg.Password != "superuser-secret" || cfg.Database != "postgres" || cfg.Host != "db" || cfg.Port != 5432 {
		t.Fatalf("maintenance connection = %s@%s:%d/%s", cfg.User, cfg.Host, cfg.Port, cfg.Database)
	}
	if cfg.TLSConfig == nil {
		t.Fatal("transport options such as sslmode must stay")
	}
	stage, err := WithDatabase(source, "household_restore_job_0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err = pgx.ParseConfig(stage); err != nil || cfg.Database != "household_restore_job_0123456789ab" {
		t.Fatalf("stage database = %q, %v", cfg.Database, err)
	}
}

// Restore URLs derived from the source choose their own server and
// database, so a query parameter in the source must not move them; the
// derived target keeps the source's credentials wherever they are written.
func TestRestoreURLsIgnoreTargetOverrides(t *testing.T) {
	t.Setenv(SecretsDirVariable, t.TempDir())
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_URL", "")
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_URL_FILE", "")
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_HOST", "")
	source := "postgres://household_app:app@db:5432/household?sslmode=require&database=household&dbname=household" +
		"&host=elsewhere&hostaddr=192.0.2.9&port=6543&Port=7654&application_name=web"
	parse := func(t *testing.T, raw string) *pgx.ConnConfig {
		t.Helper()
		cfg, err := pgx.ParseConfig(raw)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	target, explicit, err := RestoreTarget(source)
	if err != nil || explicit {
		t.Fatal(target, explicit, err)
	}
	if cfg := parse(t, target); cfg.User != "household_app" || cfg.Password != "app" || cfg.Host != "db" || cfg.Port != 5432 || cfg.Database != RestoreDatabase || cfg.TLSConfig == nil {
		t.Errorf("restore target = %s@%s:%d/%s", cfg.User, cfg.Host, cfg.Port, cfg.Database)
	}
	maintenance, err := RestoreMaintenanceURL(source, "superuser-secret")
	if err != nil {
		t.Fatal(err)
	}
	if cfg := parse(t, maintenance); cfg.User != "postgres" || cfg.Password != "superuser-secret" || cfg.Host != "db" || cfg.Port != 5432 || cfg.Database != "postgres" {
		t.Errorf("restore maintenance = %s@%s:%d/%s", cfg.User, cfg.Host, cfg.Port, cfg.Database)
	}
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_HOST", "restore.example:6544")
	if target, _, err = RestoreTarget(source); err != nil {
		t.Fatal(err)
	}
	if cfg := parse(t, target); cfg.Host != "restore.example" || cfg.Port != 6544 || cfg.Database != RestoreDatabase {
		t.Errorf("restore target with a host override = %s:%d/%s", cfg.Host, cfg.Port, cfg.Database)
	}
	// Credentials given in the query belong to the source and stay with the
	// derived target, which uses the same login.
	t.Setenv("HOUSEHOLD_RESTORE_DATABASE_HOST", "")
	if target, _, err = RestoreTarget("postgres://household_app@db:5432/household?password=query-secret"); err != nil {
		t.Fatal(err)
	}
	if cfg := parse(t, target); cfg.User != "household_app" || cfg.Password != "query-secret" || cfg.Database != RestoreDatabase {
		t.Errorf("restore target with query credentials = %s (password kept: %v)/%s", cfg.User, cfg.Password == "query-secret", cfg.Database)
	}
}
