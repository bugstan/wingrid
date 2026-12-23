package syswatch

import (
	"context"
	"os"
	"testing"
)

// Real session: with WINGRID_TEST_EXPECT_LOCKED=1 (or 0) the lock state after Watch starts is checked. When the session
// was locked before startup and no lock / unlock notification follows, only the initial query can tell. Skipped when
// unset (the result depends on whether this machine is locked right now).
func TestWatchInitialLockState(t *testing.T) {
	want := os.Getenv("WINGRID_TEST_EXPECT_LOCKED")
	if want == "" {
		t.Skip("WINGRID_TEST_EXPECT_LOCKED is not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evs, st, err := Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.InitErr != nil {
		t.Fatalf("initial lock query failed: %v", st.InitErr)
	}
	got := st.Get()
	t.Logf("session state: %+v", got)
	if got.Locked != (want == "1") {
		t.Fatalf("locked=%v, want %s", got.Locked, want)
	}
	cancel()
	for range evs { // wait for the message thread to finish
	}
}
