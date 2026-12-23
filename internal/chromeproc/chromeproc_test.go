package chromeproc

import (
	"encoding/binary"
	"slices"
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

func TestArgs(t *testing.T) {
	a := Args(`C:\chrome.exe`, LaunchOptions{UserDataDir: `C:\T\wingrid-chrome-dev-p`, WindowName: "agentP", Bounds: geom.Rect{X: 2560, Y: 0, W: 853, H: 1400}})
	want := []string{`C:\chrome.exe`, "--remote-debugging-pipe", `--user-data-dir=C:\T\wingrid-chrome-dev-p`, "--window-name=agentP",
		"--window-position=2560,0", "--window-size=853,1400"}
	if !slices.Equal(a[:len(want)], want) || a[len(a)-1] != "--app=data:text/html," {
		t.Fatalf("arguments: %q", a)
	}
	for _, f := range []string{"--no-first-run", "--hide-crash-restore-bubble", "--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding", "--disable-background-timer-throttling", "--disable-features=CalculateNativeWinOcclusion",
		"--force-device-scale-factor=1.5", "--disable-updater-scheduler"} {
		if !slices.Contains(a, f) {
			t.Errorf("missing %s", f)
		}
	}
	a = Args("chrome.exe", LaunchOptions{UserDataDir: "D", ExtraArgs: []string{"--x"}})
	if a[1] != "--remote-debugging-pipe" || a[len(a)-2] != "--x" {
		t.Errorf("arguments: %q", a)
	}
	for _, s := range a {
		if strings.HasPrefix(s, "--window-") {
			t.Errorf("%s should not appear without a position and window name", s)
		}
	}
}

func TestEncodeCRTFDs(t *testing.T) {
	fds, fl := pipeFDs(0x1A4, 0x2B8)
	b := EncodeCRTFDs(fds, fl)
	const ptr = 8
	if len(b) != 4+5+5*ptr {
		t.Fatalf("length %d", len(b))
	}
	if binary.LittleEndian.Uint32(b) != 5 {
		t.Error("the count should be 5")
	}
	if !slices.Equal(b[4:9], []byte{0, 0, 0, 0x09, 0x09}) {
		t.Errorf("flags: % x", b[4:9])
	}
	h := func(i int) uint64 {
		return binary.LittleEndian.Uint64(b[9+i*ptr:])
	}
	inv := uint64(^uintptr(0))
	if h(0) != inv || h(1) != inv || h(2) != inv || h(3) != 0x1A4 || h(4) != 0x2B8 {
		t.Errorf("handles: %x %x %x %x %x", h(0), h(1), h(2), h(3), h(4))
	}
	// Compare byte by byte with the layout of child_stdio_buffer in libuv (64-bit)
	want := []byte{5, 0, 0, 0, 0, 0, 0, 9, 9}
	for range 3 {
		want = append(want, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff)
	}
	want = append(want, 0xA4, 0x01, 0, 0, 0, 0, 0, 0, 0xB8, 0x02, 0, 0, 0, 0, 0, 0)
	if !slices.Equal(b, want) {
		t.Errorf("byte layout:\n% x\n% x", b, want)
	}
}
