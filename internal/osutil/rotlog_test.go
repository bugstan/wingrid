package osutil

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRotatingLogRotate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "serve.log")
	l, err := OpenRotating(p, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"aaaa\n", "bbbb\n", "cccc\n", "dddd\n", "eeee\n", "ffff\n", "gggg\n"} {
		if n, err := l.Write([]byte(s)); err != nil || n != len(s) {
			t.Fatalf("write %q: %d %v", s, n, err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	// At most 10 bytes per file: ab | cd | ef | g; only .1 and .2 are kept
	if got := readFile(t, p); got != "gggg\n" {
		t.Errorf("current file %q", got)
	}
	if got := readFile(t, p+".1"); got != "eeee\nffff\n" {
		t.Errorf(".1 is %q", got)
	}
	if got := readFile(t, p+".2"); got != "cccc\ndddd\n" {
		t.Errorf(".2 is %q", got)
	}
	if _, err := os.Stat(p + ".3"); !os.IsNotExist(err) {
		t.Errorf(".3 should not exist: %v", err)
	}
	if _, err := l.Write([]byte("x")); err == nil {
		t.Error("writing after close should be an error")
	}
}

func TestRotatingLogReopenAppendsAndBigWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	if err := os.WriteFile(p, []byte("12345678"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := OpenRotating(p, 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	l.Write([]byte("9\n"))                                          // exactly 10 bytes, no rotation
	l.Write([]byte("a whole entry above the limit is not split\n")) // a single entry above the limit: written as a whole after rotating
	l.Write([]byte("z\n"))                                          // the current file is above the limit: rotate again
	l.Close()
	if got := readFile(t, p); got != "z\n" {
		t.Errorf("current file %q", got)
	}
	if got := readFile(t, p+".1"); got != "a whole entry above the limit is not split\n" {
		t.Errorf(".1 is %q", got)
	}
	if _, err := os.Stat(p + ".2"); !os.IsNotExist(err) {
		t.Errorf("keep=1 should not leave a .2: %v", err)
	}
}

func TestRotatingLogBadArgs(t *testing.T) {
	if _, err := OpenRotating(filepath.Join(t.TempDir(), "missing", "a.log"), 10, 1); err == nil {
		t.Error("a missing directory should be an error")
	}
}

// Concurrent writes: every line is complete, not interleaved and not lost, and no file exceeds the limit after rotating
// (as long as no single line does).
func TestRotatingLogConcurrent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.log")
	const maxBytes, keep, workers, per = 4096, 100, 8, 500
	l, err := OpenRotating(p, maxBytes, keep)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range per {
				fmt.Fprintf(l, "w%d-%04d %s\n", w, i, strings.Repeat("x", 20))
			}
		}()
	}
	wg.Wait()
	l.Close()
	seen := map[string]bool{}
	files, _ := filepath.Glob(p + "*")
	if len(files) < 2 {
		t.Fatalf("should have rotated: %v", files)
	}
	for _, f := range files {
		b := []byte(readFile(t, f))
		if len(b) > maxBytes {
			t.Errorf("%s has %d bytes, above the limit", f, len(b))
		}
		for _, line := range bytes.Split(bytes.TrimSuffix(b, []byte("\n")), []byte("\n")) {
			var w, i int
			var tail string
			if n, err := fmt.Sscanf(string(line), "w%d-%04d %s", &w, &i, &tail); n != 3 || err != nil || tail != strings.Repeat("x", 20) {
				t.Fatalf("%s has a broken line %q", f, line)
			}
			seen[string(line)] = true
		}
	}
	if len(seen) != workers*per {
		t.Fatalf("%d lines, want %d (keep is large enough, nothing should be lost)", len(seen), workers*per)
	}
}
