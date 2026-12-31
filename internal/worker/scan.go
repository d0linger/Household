package worker

import (
	"errors"
	"io"
	"os"
	"sync"
)

type directoryReader interface {
	ReadDir(int) ([]os.DirEntry, error)
	Close() error
}

// Keep the directory cursor between cycles instead of reopening and rereading an
// ever-growing prefix. Each cycle reads at most 200 entries, regardless of size.
type directoryScan struct {
	mu        sync.Mutex
	directory directoryReader
	// kept holds entries a cycle read but left for later; the next cycle
	// returns them before it reads on.
	kept []os.DirEntry
}

func (s *directoryScan) next(root *os.Root) ([]os.DirEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.kept) > 0 {
		entries := s.kept
		s.kept = nil
		return entries, nil
	}
	if s.directory == nil {
		directory, err := root.Open(".")
		if err != nil {
			return nil, err
		}
		s.directory = directory
	}
	entries, err := s.directory.ReadDir(200)
	if err != nil {
		closeErr := s.closeDirectory()
		if errors.Is(err, io.EOF) {
			err = closeErr
		} else {
			err = errors.Join(err, closeErr)
		}
	}
	return entries, err
}

// keep returns entries to the scan: the next cycle returns them again first.
func (s *directoryScan) keep(entries []os.DirEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kept = append(append([]os.DirEntry(nil), entries...), s.kept...)
}

func (s *directoryScan) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeDirectory()
}

func (s *directoryScan) closeDirectory() error {
	if s.directory == nil {
		return nil
	}
	directory := s.directory
	s.directory = nil
	return directory.Close()
}
