package state

// Store: serve holds the state in memory and all access is serialized in the process (sync.Mutex). Before each access
// the instances are checked by PID and creation time (registrations of processes that are gone are removed together
// with their locks). Only when the persistent part (persisted: cleanup settings, yielded monitors, open primary
// monitors, last Chrome version) changes is it written to disk atomically (write a temporary file, then rename).
// Registrations, locks, page activity, ports waiting to be moved, events and CDP counts live only in memory.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Store is the state held by serve.
type Store struct {
	mu    sync.Mutex
	st    *State
	path  string
	alive func(pid uint32, created int64) bool
	saved []byte // persistent part as last written (or read); not written again while unchanged
}

// persisted is the part written to disk; other fields of the state file are ignored when reading.
type persisted struct {
	Cleanup     CleanupConfig `json:"cleanup"`
	Yielded     []string      `json:"yielded,omitempty"`
	PrimaryOpen []string      `json:"primaryOpen,omitempty"`
	LastVersion string        `json:"lastVersion,omitempty"`
}

func persistOf(st *State) persisted {
	return persisted{Cleanup: st.Cleanup, Yielded: st.Yielded, PrimaryOpen: st.PrimaryOpen, LastVersion: st.LastVersion}
}

// Open reads the saved state (starting empty when the file is missing or corrupt); alive checks whether a process still exists.
func Open(path string, alive func(pid uint32, created int64) bool) (*Store, error) {
	s := &Store{st: NewState(), path: path, alive: alive}
	st, err := Load(path)
	switch {
	case err == nil:
		s.st = st
	case !errors.Is(err, os.ErrNotExist):
		return s, os.MkdirAll(filepath.Dir(path), 0o755) // corrupt: start empty, rewritten on the next change
	}
	// What was read (the defaults when there is no file) counts as saved; write only when the persistent part really changes
	s.saved, _ = json.MarshalIndent(persistOf(s.st), "", "  ")
	return s, os.MkdirAll(filepath.Dir(path), 0o755)
}

// Load reads the persistent part of the state file.
func Load(path string) (*State, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p persisted
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf(i18n.T("corrupt state file: %w", "状态文件损坏：%w"), err)
	}
	st := NewState()
	st.Cleanup = p.Cleanup.Effective() // cleanup settings are normalized only on load (the zero value means they were never written)
	st.Yielded, st.PrimaryOpen, st.LastVersion = p.Yielded, p.PrimaryOpen, p.LastVersion
	return st, nil
}

// save writes the state file atomically when the persistent part has changed (the caller holds s.mu).
func (s *Store) save() error {
	b, err := json.MarshalIndent(persistOf(s.st), "", "  ")
	if err != nil {
		return err
	}
	if bytes.Equal(b, s.saved) {
		return nil
	}
	tmp := fmt.Sprintf("%s.%d.new", s.path, os.Getpid())
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.saved = b
	return nil
}

// Update checks the instances and runs fn under the lock; it saves when fn returns true (changed) and the persistent part changed.
func (s *Store) Update(fn func(*State) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Prune(s.alive)
	if fn != nil && fn(s.st) {
		return s.save()
	}
	return nil
}

// View checks the instances and gives read-only access under the lock. fn must not change the state.
func (s *Store) View(fn func(*State)) {
	_ = s.Update(func(st *State) bool { fn(st); return false })
}

// Copy returns a deep copy of the checked state (for the UI and API output).
func (s *Store) Copy() *State {
	var out *State
	s.View(func(st *State) {
		b, _ := json.Marshal(st)
		out = NewState()
		_ = json.Unmarshal(b, out)
	})
	return out
}
