//go:build unix

package maintenance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A database tool killed at its deadline returns soon even when a child it
// started still holds its output pipes, as restic does.
func TestDatabaseToolCannotOutliveItsDeadline(t *testing.T) {
	tools := t.TempDir()
	child := filepath.Join(tools, "child.pid")
	script := "#!/bin/sh\nsleep 45 &\necho $! > '" + child + "'\nwait\n"
	if err := os.WriteFile(filepath.Join(tools, "pg_dump"), []byte(script), 0700); err != nil { // #nosec G306 -- the test's own executable stand-in
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		raw, err := os.ReadFile(child) // #nosec G304 -- the test's own temporary file
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && convErr == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	started := time.Now()
	_, err := command(ctx, "pg_dump", []string{"--version"}, "")
	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Fatalf("pg_dump returned %s after its deadline; its child held the output open", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pg_dump past its deadline: %v, want the deadline", err)
	}
}
