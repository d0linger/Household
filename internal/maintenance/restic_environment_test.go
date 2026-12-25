package maintenance

import (
	"runtime"
	"slices"
	"testing"

	"household/internal/config"
)

func TestResticEnvironmentPassesBothProxySpellings(t *testing.T) {
	want := map[string]string{"https_proxy": "http://lower-https.invalid:3128", "http_proxy": "http://lower-http.invalid:3128", "no_proxy": "lower.invalid"}
	// Windows treats environment names case-insensitively, so the upper-case
	// names would replace the lower-case values there.
	if runtime.GOOS != "windows" {
		want["HTTPS_PROXY"] = "http://upper-https.invalid:3128"
		want["HTTP_PROXY"] = "http://upper-http.invalid:3128"
		want["NO_PROXY"] = "upper.invalid"
	}
	for name, value := range want {
		t.Setenv(name, value)
	}
	env := resticEnvironment(config.BackupTarget{Repository: "/data/backups"}, nil)
	for name, value := range want {
		if !slices.Contains(env, name+"="+value) {
			t.Errorf("restic environment misses %s: %q", name, env)
		}
	}
}
