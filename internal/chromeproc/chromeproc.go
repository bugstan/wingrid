// Package chromeproc starts Chrome instance processes: it builds the arguments, passes the CDP pipe handles for --remote-debugging-pipe,
// holds the process handle and waits for the exit.
//
// In pipe mode the descriptors are passed by the convention of the C runtime (UCRT): STARTUPINFO.cbReserved2 / lpReserved2 point to
// "an int count + one flag byte per descriptor + one HANDLE per descriptor" (packed, unaligned), from which the C runtime of the child sets up
// descriptors 0 to count-1 at startup. Chrome reads from _get_osfhandle(3) and writes to _get_osfhandle(4); messages are JSON separated by \x00.
// This is the same as uv_spawn in Node / libuv (Playwright starts Chrome with stdio: [..., 'pipe', 'pipe']).
//
// This file is platform-independent (arguments, encoding) and can be tested on Linux; the Win32 calls are in chromeproc_windows.go. On macOS
// (chromeproc_darwin.go) the descriptors are simply inherited, and the window is created over the pipe, see there.
package chromeproc

import (
	"encoding/binary"
	"fmt"
	"strconv"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

// ChromePath is the path of the Chrome executable (from the configuration); if empty, the standard install locations are searched (FindChrome).
var ChromePath string

// BaseFlags returns the fixed arguments (profile directory, window name, debugging mode and initial position are added separately). They skip the
// first run, hide the crash restore bubble, keep rendering and timers running while the window is covered or in the background (three
// flags), turn off native occlusion on Windows (so a page is not treated as hidden when other windows cover it), and force the
// device scale to geom.DeviceScale (equal to the scale of the emulated required viewport, so screenshots are not temporarily re-rendered at
// the ratio of the two and look the same on every monitor).
// They also turn off the periodic updater check inside the browser: about 19 seconds after startup it contacts the system updater service over
// COM and occasionally hangs for about 120 seconds, during which closing the browser waits for it. Measured on 2026-10-02, this was why
// instances had not exited 10 seconds after stop and were terminated. The scheduled tasks of the system updater service still update Chrome.
func BaseFlags() []string {
	return []string{
		"--no-first-run", "--hide-crash-restore-bubble",
		"--disable-backgrounding-occluded-windows", "--disable-renderer-backgrounding", "--disable-background-timer-throttling",
		"--disable-features=CalculateNativeWinOcclusion",
		"--force-device-scale-factor=" + strconv.FormatFloat(geom.DeviceScale, 'f', -1, 64),
		"--disable-updater-scheduler",
	}
}

// ErrGone is returned by Open when the process no longer exists.
var ErrGone = i18n.Error("process not found", "进程不存在")

// AppURL is the initial page of the app window (--app). An app window has no tab strip and no address bar, so even at the forced scale of 1.5
// a 400×800 viewport fits a slot of 720×1256 physical pixels (the UI of a normal window is about 90 logical pixels high and its minimum width
// about 516, which does not fit). Chrome does not accept about:blank as an app URL (it opens a normal window), so this is an empty data
// page, which serve navigates to about:blank after startup.
const AppURL = "data:text/html,"

// LaunchOptions holds the launch parameters.
type LaunchOptions struct {
	UserDataDir string    // Windows path
	WindowName  string    // --window-name, such as "agentA"
	Bounds      geom.Rect // initial position (physical pixels; winmgr places the window exactly afterwards); zero value: not specified
	ExtraArgs   []string
}

// Args returns the complete arguments (argv[0] is exe, the last one opens AppURL as an app window).
// opt.Bounds is written to --window-position / --window-size as is, and Chrome takes them as screen DIPs (the whole window including the
// invisible frame); Launch first converts physical pixels with ToDIP (screen.go) for the current monitors.
func Args(exe string, opt LaunchOptions) []string {
	argv := []string{exe, "--remote-debugging-pipe", "--user-data-dir=" + opt.UserDataDir}
	if opt.WindowName != "" {
		argv = append(argv, "--window-name="+opt.WindowName)
	}
	if b := opt.Bounds; b.W > 0 && b.H > 0 {
		argv = append(argv, fmt.Sprintf("--window-position=%d,%d", b.X, b.Y), fmt.Sprintf("--window-size=%d,%d", b.W, b.H))
	}
	argv = append(argv, BaseFlags()...)
	argv = append(argv, opt.ExtraArgs...)
	return append(argv, "--app="+AppURL)
}

// Descriptor flags of the C runtime (FOPEN / FPIPE in ucrt); libuv uses FOPEN|FPIPE for pipe descriptors.
const (
	crtFOpen = 0x01
	crtFPipe = 0x08
	// PipeFDFlags are the flags of a pipe descriptor.
	PipeFDFlags = crtFOpen | crtFPipe
	// ReadFD / WriteFD are the descriptors from which Chrome reads and to which it writes the CDP pipe.
	ReadFD, WriteFD = 3, 4
)

// invalidHandle is INVALID_HANDLE_VALUE.
const invalidHandle = ^uintptr(0)

// EncodeCRTFDs encodes lpReserved2 by the convention of the C runtime: an int32 count (little-endian), that many flag bytes, that many HANDLEs
// (8 bytes each on 64-bit, little-endian, following directly without alignment). A descriptor whose handles[i] is 0 is written with flags 0
// and INVALID_HANDLE_VALUE (the child does not open it).
func EncodeCRTFDs(handles []uintptr, flags []byte) []byte {
	n := len(handles)
	const ptr = 8
	b := make([]byte, 4+n+n*ptr)
	binary.LittleEndian.PutUint32(b, uint32(n))
	for i, h := range handles {
		f := byte(0)
		if h == 0 {
			h = invalidHandle
		} else if i < len(flags) {
			f = flags[i]
		}
		b[4+i] = f
		off := 4 + n + i*ptr
		binary.LittleEndian.PutUint64(b[off:], uint64(h))
	}
	return b
}

// pipeFDs returns the handle table of descriptors 0 to 4 in pipe mode: 0 to 2 are not passed (the child has no console), 3 is the end Chrome reads, 4 the end Chrome writes.
func pipeFDs(childRead, childWrite uintptr) ([]uintptr, []byte) {
	return []uintptr{0, 0, 0, childRead, childWrite}, []byte{0, 0, 0, PipeFDFlags, PipeFDFlags}
}
