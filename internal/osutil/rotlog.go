package osutil

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

// RotatingLog is a log file rotated by size (an io.Writer, safe for concurrent use). Before a write, when the current
// file has content and would exceed maxBytes with it, path → path.1 → … → path.keep are shifted (the oldest, path.keep,
// is deleted) and path is created anew. One Write is never split over two files; a single write larger than maxBytes
// still goes to the new file as a whole. The caller adds the timestamp of each line.
type RotatingLog struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	keep     int
	f        *os.File
	size     int64
}

// OpenRotating opens the log file for appending (creating it when missing).
func OpenRotating(path string, maxBytes int64, keep int) (*RotatingLog, error) {
	l := &RotatingLog{path: path, maxBytes: maxBytes, keep: keep}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *RotatingLog) open() error {
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

// Write implements io.Writer.
func (l *RotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return 0, os.ErrClosed
	}
	if l.size > 0 && l.size+int64(len(p)) > l.maxBytes {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// rotate closes the current file, shifts the old ones and opens a new one. When renaming fails (for example because
// another program opened the file without delete sharing) no log is lost: writing continues in the same file and the
// next write tries again.
func (l *RotatingLog) rotate() error {
	if err := l.f.Close(); err != nil {
		return err
	}
	l.f = nil
	var renameErr error
	for i := l.keep; i >= 1; i-- {
		src := l.path
		if i > 1 {
			src = fmt.Sprintf("%s.%d", l.path, i-1)
		}
		dst := fmt.Sprintf("%s.%d", l.path, i)
		if i == l.keep {
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				renameErr = err
				break
			}
		}
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			renameErr = err
			break
		}
	}
	if err := l.open(); err != nil {
		return errors.Join(renameErr, err)
	}
	return nil
}

// Close closes the file; later writes return os.ErrClosed.
func (l *RotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
