package web

import (
	"errors"
	"io"

	"household/internal/store"
)

// downloadPiece is the largest piece a downloadBuffer allocates at once.
const downloadPiece = 1 << 20

// errDownloadBudget reports a prepared download that would outgrow its budget.
var errDownloadBudget = errors.New("prepared download exceeds its budget")

// downloadBuffer holds a prepared download in pieces of at most downloadPiece
// bytes and refuses writes beyond its limit. bytes.Buffer grows by copying
// into a slice up to twice as large, so near its budget it can hold about
// twice the budget; a downloadBuffer never copies what it holds and never
// holds more than the bytes written plus one piece.
type downloadBuffer struct {
	limit  int
	size   int
	pieces [][]byte
}

func newDownloadBuffer(limit int) *downloadBuffer { return &downloadBuffer{limit: limit} }

// Write appends p, or nothing when p would take the buffer past its limit.
func (b *downloadBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.size {
		return 0, errDownloadBudget
	}
	written := len(p)
	for len(p) > 0 {
		last := len(b.pieces) - 1
		if last < 0 || len(b.pieces[last]) == cap(b.pieces[last]) {
			// Small downloads start with small pieces; larger ones settle on
			// whole pieces. Only the last piece is ever partly empty.
			held := b.size + written - len(p)
			b.pieces = append(b.pieces, make([]byte, 0, min(downloadPiece, max(4<<10, held))))
			last++
		}
		n := min(len(p), cap(b.pieces[last])-len(b.pieces[last]))
		b.pieces[last] = append(b.pieces[last], p[:n]...)
		p = p[n:]
	}
	b.size += written
	return written, nil
}

// Len reports the bytes written.
func (b *downloadBuffer) Len() int { return b.size }

// WriteTo writes the held bytes to w in order.
func (b *downloadBuffer) WriteTo(w io.Writer) (int64, error) {
	var total int64
	for _, piece := range b.pieces {
		n, err := w.Write(piece)
		total += int64(n)
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// budgetError turns a write that outgrew its download's budget into the
// validation message the download answers with.
func budgetError(err error, message string) error {
	if errors.Is(err, errDownloadBudget) {
		return store.Invalid{Message: message}
	}
	return err
}
