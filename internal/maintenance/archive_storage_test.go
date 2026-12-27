package maintenance

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRemoveStalePartials(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name string
		// files maps a file name to its age; nil leaves the directory absent.
		files map[string]time.Duration
		want  []string
	}{
		{
			// A first offsite copy creates the archive directory, so before it
			// there is nothing to clean and nothing to report.
			name: "missing directory",
		},
		{
			name:  "old partial removed, fresh partial and archives kept",
			files: map[string]time.Duration{".partial-old": 2 * archiveReclaimGrace, ".partial-fresh": time.Minute, "kept.tar.age": 2 * archiveReclaimGrace},
			want:  []string{".partial-fresh", "kept.tar.age"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "portable")
			if tt.files != nil {
				if err := os.Mkdir(directory, 0o700); err != nil {
					t.Fatal(err)
				}
				for name, age := range tt.files {
					path := filepath.Join(directory, name)
					if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := removeStalePartials(directory, now); err != nil {
				t.Fatalf("removeStalePartials() = %v, want nil", err)
			}
			if tt.files == nil {
				if _, err := os.Stat(directory); !os.IsNotExist(err) {
					t.Fatalf("the missing directory was created: %v", err)
				}
				return
			}
			entries, err := os.ReadDir(directory)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, entry := range entries {
				got = append(got, entry.Name())
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("files left = %v, want %v", got, tt.want)
			}
		})
	}
}
