package state

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStorePersistAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wingrid", "state.json")
	alive := map[uint32]bool{1: true, 2: true}
	isAlive := func(pid uint32, _ int64) bool { return alive[pid] }
	s, err := Open(path, isAlive)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(st *State) bool {
		st.Put(&Inst{Port: 9534, PID: 1, Owner: "a"})
		st.Put(&Inst{Port: 9535, PID: 2, Owner: "b"})
		st.AcquireUnits("rec", Holder{Port: 9535, PID: 2}, 0, 1)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	// Registrations and locks live only in memory: the persistent part is unchanged, so no file is written
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("changing only registrations and locks should not write the file: %v", err)
	}
	// Process 2 exits: its registration and lock are removed
	delete(alive, 2)
	if c := s.Copy(); c.Get(9535) != nil || c.Locks["rec"] != nil || c.Get(9534) == nil {
		t.Fatalf("wrong state after the check: %+v", c)
	}
	// Copy is a deep copy
	c := s.Copy()
	c.Get(9534).Owner = "changed"
	if s.Copy().Get(9534).Owner != "a" {
		t.Error("Copy should not share memory")
	}
	// A change in the persistent part is saved; reopening reads back only the persistent part
	if err := s.Update(func(st *State) bool {
		st.Yielded, st.PrimaryOpen, st.LastVersion = []string{"DISPLAY9@x"}, []string{"DISPLAY5@y"}, "Chrome/1"
		st.Cleanup = CleanupConfig{Mode: "idle", Minutes: 60}
		st.Activity = map[string]*Activity{"9534": {PID: 1}}
		st.Evacuating = []int{9534}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	s2, _ := Open(path, isAlive)
	c2 := s2.Copy()
	if c2.Get(9534) != nil || len(c2.Locks) != 0 || len(c2.Activity) != 0 || len(c2.Evacuating) != 0 {
		t.Fatalf("the in-memory part should not be saved: %+v", c2)
	}
	if fmt.Sprintf("%v %v %v %v", c2.Yielded, c2.PrimaryOpen, c2.LastVersion, c2.Cleanup) != "[DISPLAY9@x] [DISPLAY5@y] Chrome/1 {idle 60}" {
		t.Fatalf("wrong persistent part after reading back: %+v", c2)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "instances") || strings.Contains(string(b), "activity") || strings.Contains(string(b), "evacuating") {
		t.Fatalf("the state file should hold only the persistent part: %s", b)
	}
	// Not rewritten while the persistent part is unchanged
	fi, _ := os.Stat(path)
	if err := os.Chtimes(path, fi.ModTime().Add(-time.Hour), fi.ModTime().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	_ = s2.Update(func(st *State) bool { st.Put(&Inst{Port: 9536, PID: 1}); st.LastVersion = "Chrome/1"; return true })
	if fi2, _ := os.Stat(path); !fi2.ModTime().Equal(fi.ModTime().Add(-time.Hour)) {
		t.Error("the state file should not be rewritten while the persistent part is unchanged")
	}
}

// Only the persistent part is taken from an old state file (with registrations, locks, expected exits and so on); other fields are ignored.
func TestLoadIgnoresRuntimeFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := writeFile(path, `{"cleanup":{"mode":"idle","minutes":60},"instances":{"9534":{"port":9534,"pid":7,"deviceId":"shot-9534"}},`+
		`"locks":{"rec":{"holders":[{"port":9534}]}},"expected":[{"port":9534,"pid":7,"at":1}],"yielded":["DISPLAY9@x"],"evacuating":[9534]}`); err != nil {
		t.Fatal(err)
	}
	st, err := Load(path)
	if err != nil || len(st.Instances) != 0 || len(st.Locks) != 0 || len(st.Evacuating) != 0 ||
		fmt.Sprint(st.Yielded, st.Cleanup) != "[DISPLAY9@x] {idle 60}" {
		t.Fatalf("loaded: %+v %v", st, err)
	}
}

func TestStoreCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := writeFile(path, "{broken"); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, func(uint32, int64) bool { return true })
	if err != nil || s.Copy().Instances == nil {
		t.Fatal("a corrupt state file should start from an empty state", err)
	}
}

// Cleanup settings are normalized only on load: zero values in an old state file and a missing file both give the defaults.
func TestLoadCleanupDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := writeFile(path, `{"cleanup":{"mode":"","minutes":0}}`); err != nil {
		t.Fatal(err)
	}
	st, err := Load(path)
	if err != nil || st.Cleanup != (CleanupConfig{Mode: "blank", Minutes: 30}) {
		t.Fatalf("old state file: %+v %v", st, err)
	}
	if c := NewState().Cleanup; c != (CleanupConfig{Mode: "blank", Minutes: 30}) {
		t.Fatalf("empty state: %+v", c)
	}
}

func writeFile(p, s string) error { return os.WriteFile(p, []byte(s), 0o644) }
