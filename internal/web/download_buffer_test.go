package web

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"testing"

	"household/internal/store"
)

func downloadHeld(b *downloadBuffer) int {
	total := 0
	for _, piece := range b.pieces {
		total += cap(piece)
	}
	return total
}

func TestDownloadBuffer(t *testing.T) {
	t.Run("returns what was written in order", func(t *testing.T) {
		b := newDownloadBuffer(8 << 20)
		var want bytes.Buffer
		for i, size := range []int{0, 1, 4095, 4097, 3 << 20, 17, 1<<20 + 3} {
			p := bytes.Repeat([]byte{byte('a' + i)}, size)
			if n, err := b.Write(p); n != size || err != nil {
				t.Fatalf("write %d bytes: %d, %v", size, n, err)
			}
			want.Write(p)
		}
		var got bytes.Buffer
		if n, err := b.WriteTo(&got); err != nil || n != int64(want.Len()) || b.Len() != want.Len() {
			t.Fatalf("WriteTo: %d, %v; Len %d, want %d", n, err, b.Len(), want.Len())
		}
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatal("the bytes came back changed or out of order")
		}
	})
	t.Run("refuses a write past its limit and keeps what it holds", func(t *testing.T) {
		b := newDownloadBuffer(10)
		if n, err := b.Write([]byte("123456")); n != 6 || err != nil {
			t.Fatalf("first write: %d, %v", n, err)
		}
		if n, err := b.Write([]byte("78901")); n != 0 || !errors.Is(err, errDownloadBudget) {
			t.Fatalf("write past the limit: %d, %v", n, err)
		}
		if n, err := b.Write([]byte("7890")); n != 4 || err != nil {
			t.Fatalf("write up to the limit: %d, %v", n, err)
		}
		var got bytes.Buffer
		if _, err := b.WriteTo(&got); err != nil || got.String() != "1234567890" {
			t.Fatalf("held %q, %v", got.String(), err)
		}
	})
	t.Run("holds at most the bytes written plus one piece", func(t *testing.T) {
		// The household export's budget, written in the 4 KiB writes of a
		// zip writer's buffer.
		const budget = 96 << 20
		b := newDownloadBuffer(budget)
		chunk := make([]byte, 4<<10)
		for b.Len()+len(chunk) <= budget {
			if _, err := b.Write(chunk); err != nil {
				t.Fatal(err)
			}
			if downloadHeld(b) > b.Len()+downloadPiece {
				t.Fatalf("holds %d bytes for %d written", downloadHeld(b), b.Len())
			}
		}
		for _, piece := range b.pieces[:len(b.pieces)-1] {
			if len(piece) != cap(piece) {
				t.Fatal("a piece before the last one has room left")
			}
		}
	})
	t.Run("surfaces the budget through a CSV writer", func(t *testing.T) {
		b := newDownloadBuffer(64 << 10)
		writer := csv.NewWriter(b)
		var err error
		for i := 0; err == nil && i < 10000; i++ {
			err = writer.Write([]string{strings.Repeat("x", 100), "y"})
		}
		if err == nil {
			writer.Flush()
			err = writer.Error()
		}
		if !errors.Is(err, errDownloadBudget) || b.Len() > 64<<10 {
			t.Fatalf("CSV past its budget: %v with %d bytes", err, b.Len())
		}
	})
	for _, method := range []uint16{zip.Store, zip.Deflate} {
		t.Run(fmt.Sprintf("surfaces the budget through a zip writer with method %d", method), func(t *testing.T) {
			// Random bytes do not compress, so every method fills the buffer.
			content := make([]byte, 48<<10)
			_, _ = rand.NewChaCha8([32]byte{}).Read(content)
			b := newDownloadBuffer(256 << 10)
			zipper := zip.NewWriter(b)
			var err error
			for i := 0; err == nil && i < 100; i++ {
				var file io.Writer
				if file, err = zipper.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("file-%d", i), Method: method}); err == nil {
					_, err = file.Write(content)
				}
			}
			if err == nil {
				err = zipper.Close()
			}
			if !errors.Is(err, errDownloadBudget) || b.Len() > 256<<10 {
				t.Fatalf("archive past its budget: %v with %d bytes", err, b.Len())
			}
		})
	}
	t.Run("names the budget in the download's own message", func(t *testing.T) {
		var invalid store.Invalid
		if err := budgetError(errDownloadBudget, "Archivgrenze erreicht"); !errors.As(err, &invalid) || invalid.Message != "Archivgrenze erreicht" {
			t.Fatalf("budget error: %v", err)
		}
		other := errors.New("disk failed")
		if err := budgetError(other, "Archivgrenze erreicht"); err != other {
			t.Fatalf("other error changed: %v", err)
		}
	})
}
