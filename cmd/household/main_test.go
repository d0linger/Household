package main

import (
	"strings"
	"testing"
)

func TestHealthURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, listen, want string
	}{
		{"default", "", "http://127.0.0.1:8080/health/ready"},
		{"all interfaces", ":9100", "http://127.0.0.1:9100/health/ready"},
		{"unspecified IPv4", "0.0.0.0:9100", "http://127.0.0.1:9100/health/ready"},
		{"unspecified IPv6", "[::]:9100", "http://127.0.0.1:9100/health/ready"},
		{"specific IPv6", "[::1]:9100", "http://[::1]:9100/health/ready"},
		{"specific host", "localhost:9100", "http://localhost:9100/health/ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := healthURL(tc.listen)
			if err != nil || got != tc.want {
				t.Fatalf("healthURL(%q) = %q, %v; want %q", tc.listen, got, err, tc.want)
			}
		})
	}
	for _, listen := range []string{"8080", "localhost:", ":"} {
		if _, err := healthURL(listen); err == nil {
			t.Fatalf("healthURL(%q) accepted an address without a port", listen)
		}
	}
}

func TestRecoverArguments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		args     []string
		username string
		resetMFA bool
	}{
		{"password only", []string{"admin"}, "admin", false},
		{"password and second factors", []string{"admin", "--reset-mfa"}, "admin", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			username, resetMFA, err := recoverArguments(tc.args)
			if err != nil || username != tc.username || resetMFA != tc.resetMFA {
				t.Fatalf("recoverArguments(%q) = %q, %v, %v", tc.args, username, resetMFA, err)
			}
		})
	}
	for _, args := range [][]string{nil, {"admin", "--reset"}, {"admin", "--reset-mfa", "extra"}, {"admin", "bob"}} {
		_, _, err := recoverArguments(args)
		if err == nil {
			t.Fatalf("recoverArguments(%q) accepted invalid arguments", args)
		}
		// The usage names every accepted form, as docs/installation.md and docs/security.md describe it.
		for _, part := range []string{"household recover USERNAME [--reset-mfa]", "HOUSEHOLD_ADMIN_PASSWORD ", "HOUSEHOLD_ADMIN_PASSWORD_FILE"} {
			if !strings.Contains(err.Error(), part) {
				t.Fatalf("usage %q does not mention %q", err, part)
			}
		}
	}
}
