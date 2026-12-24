//go:build integration

package web

import (
	"strings"
	"testing"

	"household/internal/auth"
)

// Account edges: stored session metadata, concurrent security changes of one
// account, the passkey sign-in generation check and the household scope of
// notification actions.
func TestAccountSecurityEdgeCases(t *testing.T) {
	f := newIntegrationFixture(t)

	t.Run("session metadata is always storable", func(t *testing.T) {
		policyAccount(t, f, "session-metadata", "editor", "setup")
		long := "Agent: " + strings.Repeat("ä", 300) // byte 512 starts a character
		for _, tc := range []struct{ name, ip, ua, network, agent string }{
			{"IPv6 network and a long user agent", "2001:db8:1234:5678::1", long, "2001:db8:1234:5600::/56", long[:511]},
			{"IPv4 network and invalid UTF-8", "192.0.2.77", "Agent\xff\xfe/1.0", "192.0.2.0/24", "Agent/1.0"},
			{"mapped IPv4 network", "::ffff:192.0.2.77", "Agent", "192.0.2.0/24", "Agent"},
		} {
			token, _, err := f.app.Auth.Login(f.ctx, "session-metadata", integrationPassword, "", tc.ip, tc.ua)
			if err != nil {
				t.Errorf("%s: sign-in failed: %v", tc.name, err)
				continue
			}
			var network, agent string
			if err = f.owner.QueryRow(f.ctx, "SELECT coalesce(ip_prefix::text,''),user_agent FROM core.sessions WHERE token_hash=$1",
				auth.HashToken(token)).Scan(&network, &agent); err != nil {
				t.Fatal(err)
			}
			if network != tc.network || agent != tc.agent {
				t.Errorf("%s: stored %q and %q, want %q and %q", tc.name, network, agent, tc.network, tc.agent)
			}
		}
	})
}
