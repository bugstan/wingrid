package mac

import (
	"slices"
	"testing"
)

func TestParseProcArgs(t *testing.T) {
	const args = "/A/Google Chrome\x00\x00\x00\x00Google Chrome\x00--user-data-dir=/p/wingrid-chrome\x00\x00--x\x00SECRET=1\x00"
	got := ParseProcArgs([]byte("\x04\x00\x00\x00" + args))
	if want := []string{"Google Chrome", "--user-data-dir=/p/wingrid-chrome", "", "--x"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, bad := range []string{"", "\x01", "\x02\x00\x00\x00abc"} {
		if got := ParseProcArgs([]byte(bad)); got != nil {
			t.Errorf("%q: got %q", bad, got)
		}
	}
}
