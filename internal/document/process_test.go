package document

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// writeTool writes an executable shell script into dir. Shell scripts do not
// run as programs on Windows.
func writeTool(t *testing.T, dir, name, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are not executable programs on Windows")
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A program named like a document tool earlier on PATH ran instead of the
// installed tool (A-N06). The allowed tools resolve to fixed paths.
func TestLocalToolDoesNotSearchPath(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	writeTool(t, dir, "pdfinfo", "touch '"+marker+"'\necho 'Pages: 1'\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, _ = localTool(t.Context(), "pdfinfo", filepath.Join(dir, "missing.pdf"))
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("localTool ran the pdfinfo found on PATH")
	}
	for name, path := range documentTools {
		if !filepath.IsAbs(path) || filepath.Base(path) != name {
			t.Errorf("tool %s resolves to %q", name, path)
		}
	}
}

// A tool that left a child process holding its output open kept the job
// waiting until that child ended (G068). The wait is bounded.
func TestRunToolBoundsTheWaitForLeftoverOutput(t *testing.T) {
	dir := t.TempDir()
	tool := writeTool(t, dir, "tool", "sleep 20 &\necho done\n")
	start := time.Now()
	_, _ = runTool(t.Context(), tool)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("runTool waited %v for the output of a leftover child", elapsed)
	}
}
