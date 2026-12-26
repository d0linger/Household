package worker

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"testing"
)

// Thumbnails and receipt OCR read a stored source without checking what it
// was, so a directory or an oversized file reached the decoder or tesseract
// (G069). Only regular files of 1 byte to 10 MiB are opened.
func TestOpenSourceFileRefusesAnythingButABoundedRegularFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sized := func(name string, size int64) {
		t.Helper()
		file, err := os.Create(filepath.Join(dir, name))
		if err == nil {
			err = file.Truncate(size)
		}
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	sized("small", 64)
	sized("largest", sourceFileLimit)
	sized("empty", 0)
	sized("oversized", sourceFileLimit+1)
	if err := os.Mkdir(filepath.Join(dir, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, tc := range []struct {
		name string
		want error
	}{
		{name: "small"},
		{name: "largest"},
		{name: "empty", want: errInvalidSourceFile},
		{name: "oversized", want: errInvalidSourceFile},
		{name: "directory", want: errInvalidSourceFile},
		{name: "missing", want: os.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := openSourceFile(root, tc.name)
			if file != nil {
				_ = file.Close()
			}
			if tc.want == nil && (err != nil || file == nil) || tc.want != nil && (!errors.Is(err, tc.want) || file != nil) {
				t.Fatalf("file=%v err=%v, want %v", file != nil, err, tc.want)
			}
		})
	}
}

// An image without width or height passed the pixel limit check (G069).
func TestSourceImageFitsNeedsBothDimensionsWithinTheLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		width, height int
		want          bool
	}{
		{"one pixel", 1, 1, true},
		{"at the limit", 5000, 4000, true},
		{"over the limit", 5000, 4001, false},
		{"no width", 0, 10, false},
		{"no height", 10, 0, false},
		{"negative", -1, 10, false},
	} {
		if got := sourceImageFits(image.Config{Width: tc.width, Height: tc.height}); got != tc.want {
			t.Errorf("%s: %dx%d fits=%v, want %v", tc.name, tc.width, tc.height, got, tc.want)
		}
	}
}
