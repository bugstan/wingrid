package mac

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework IOKit
#include <stdlib.h>
#include "mac_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

// AppKit works only on the main thread. init runs on it, so the lock keeps func main there for RunLoop.
func init() { runtime.LockOSThread() }

// Rect is a rectangle in points, origin at the top left of the primary display.
type Rect struct{ X, Y, W, H int }

// Display is an active display. Hz is 0 if unknown.
type Display struct {
	ID, Vendor       uint32
	Bounds, Work     Rect // Work excludes the menu bar and the Dock
	WidthMM          int
	HeightMM         int
	Scale, Hz, MaxHz float64
	Builtin, Primary bool
	UUID, Name       string
}

// Window is a window on the screen. Its title is not included: reading it needs the screen recording permission.
type Window struct {
	Number uint32
	PID    uint32
	Layer  int // 0 for ordinary windows
	Bounds Rect
	Alpha  float64
	Owner  string // name of the app
}

// Proc is a process. Created is a FILETIME (100 ns since 1601) like on Windows, because /status and the state file use this unit.
type Proc struct {
	PID, Parent uint32
	Created     int64
	Comm        string // name of the executable, at most 16 bytes
}

// Input is the state of mouse and keyboard, including input over screen sharing.
type Input struct {
	DownAgoMS, UpAgoMS int64 // since the last press / release of the left mouse button
	X, Y               int
	Cmd, Tab           bool // whether these keys are down
}

var (
	activatedMu sync.Mutex
	activated   func(pid uint32)
)

// OnActivated sets the function that is called whenever an app becomes active. It runs on the main thread and must return at once;
// nil removes it. It is called only while RunLoop runs.
func OnActivated(f func(pid uint32)) {
	activatedMu.Lock()
	activated = f
	activatedMu.Unlock()
}

//export wgActivated
func wgActivated(pid C.int) {
	activatedMu.Lock()
	f := activated
	activatedMu.Unlock()
	if f != nil {
		f(uint32(pid))
	}
}

// RunLoop runs f on another goroutine and the run loop of AppKit on the calling goroutine, which must be that of func main. It returns the
// result of f. Outside a desktop session, where AppKit is not usable, it only calls f.
func RunLoop(f func() error) error {
	if _, _, err := Session(); err != nil {
		return f()
	}
	var err error
	go func() {
		<-loopStarted
		err = f()
		C.wg_stop_loop()
	}()
	C.wg_run_loop()
	return err
}

var loopStarted = make(chan struct{})

//export wgLoopStarted
func wgLoopStarted() { close(loopStarted) }

// Displays lists the active displays.
func Displays() []Display {
	var ds [32]C.wg_display
	n := int(C.wg_displays(&ds[0], C.int(len(ds))))
	out := make([]Display, n)
	for i, d := range ds[:n] {
		out[i] = Display{
			ID: uint32(d.id), Vendor: uint32(d.vendor),
			Bounds:  Rect{int(d.x), int(d.y), int(d.w), int(d.h)},
			Work:    Rect{int(d.wx), int(d.wy), int(d.ww), int(d.wh)},
			WidthMM: int(d.mmw), HeightMM: int(d.mmh),
			Scale: float64(d.scale), Hz: float64(d.hz), MaxHz: float64(d.maxHz),
			Builtin: bool(d.builtin), Primary: bool(d.primary),
			UUID: C.GoString(&d.uuid[0]), Name: C.GoString(&d.name[0]),
		}
	}
	return out
}

// Windows lists the windows on the screen from front to back.
func Windows() []Window {
	var p *C.wg_window
	n := int(C.wg_windows(&p))
	defer C.free(unsafe.Pointer(p))
	out := make([]Window, n)
	for i, w := range unsafe.Slice(p, n) {
		out[i] = Window{
			Number: uint32(w.number), PID: uint32(w.pid), Layer: int(w.layer),
			Bounds: Rect{int(w.x), int(w.y), int(w.w), int(w.h)},
			Alpha:  float64(w.alpha), Owner: C.GoString(&w.owner[0]),
		}
	}
	return out
}

func goProc(p C.wg_proc) Proc {
	return Proc{PID: uint32(p.pid), Parent: uint32(p.ppid), Created: int64(p.created)*10 + 116444736000000000, Comm: C.GoString(&p.comm[0])}
}

// Procs lists the processes.
func Procs() ([]Proc, error) {
	var p *C.wg_proc
	n := int(C.wg_procs(&p))
	if n < 0 {
		return nil, errors.New("sysctl KERN_PROC_ALL failed")
	}
	defer C.free(unsafe.Pointer(p))
	out := make([]Proc, 0, n)
	for _, x := range unsafe.Slice(p, n) {
		if !x.zombie {
			out = append(out, goProc(x))
		}
	}
	return out, nil
}

// ProcInfo returns a process; ok is false if it does not exist or has exited.
func ProcInfo(pid uint32) (p Proc, ok bool) {
	var c C.wg_proc
	if !C.wg_proc_info(C.int(pid), &c) || c.zombie || uint32(c.pid) != pid {
		return Proc{}, false
	}
	return goProc(c), true
}

// ProcArgs returns the arguments of a process of this user; nil if they cannot be read.
func ProcArgs(pid uint32) []string {
	var p *C.char
	n := C.wg_proc_args(C.int(pid), &p)
	if n == 0 {
		return nil
	}
	defer C.free(unsafe.Pointer(p))
	return ParseProcArgs(C.GoBytes(unsafe.Pointer(p), n))
}

// Front returns the PID of the active app (0 if none).
func Front() uint32 { return uint32(C.wg_front()) }

// Activate asks the system to make an app active and reports whether the request was accepted.
func Activate(pid uint32) bool { return bool(C.wg_activate(C.int(pid))) }

// ReadInput returns the current input state.
func ReadInput() Input {
	var in C.wg_input
	C.wg_read_input(&in)
	return Input{DownAgoMS: int64(in.downAgo * 1000), UpAgoMS: int64(in.upAgo * 1000), X: int(in.x), Y: int(in.y), Cmd: bool(in.cmd), Tab: bool(in.tab)}
}

// Session reports whether the session is locked and whether the primary display is asleep. It fails outside a desktop session.
func Session() (locked, screenOff bool, err error) {
	var l, s C.bool
	if C.wg_session(&l, &s) != 0 {
		return false, false, errors.New("not in a desktop session")
	}
	return bool(l), bool(s), nil
}

// KeepDisplayOn keeps the display from turning off when idle, until it is called with false or the process ends.
func KeepDisplayOn(on bool) error {
	if r := C.wg_keep_display_on(C.bool(on)); r != 0 {
		return fmt.Errorf("IOPMAssertionCreateWithName: 0x%X", uint32(r))
	}
	return nil
}

// Language returns the first preferred language of the user, such as zh-Hans-CN.
func Language() string {
	var buf [64]C.char
	if !C.wg_language(&buf[0], C.int(len(buf))) {
		return ""
	}
	return C.GoString(&buf[0])
}
