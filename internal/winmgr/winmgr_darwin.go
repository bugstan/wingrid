//go:build cgo

package winmgr

// macOS. Coordinates are points with the origin at the top left of the primary display, for system calls and for CDP alike.
//
// Moving windows of other processes with system calls needs the accessibility permission, so the windows of the instances are listed and
// moved over their CDP session (browserwin.go, see Attach). Their handle (HWND) is PID<<32 | CDP window ID. All other windows come from the
// window server, and their handle is its window number. "Foreground" is the active app: its handle is that of its first window for an
// instance and the PID otherwise.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/mac"
)

// chromeClass is the Class of Chrome windows.
const chromeClass = "chrome"

// browser is an instance with a CDP session.
type browser struct {
	pid  uint32
	c    Caller
	mu   sync.Mutex
	wins []browserWindow // as of the last refresh (window tracking refreshes them every tick)
}

var (
	browsersMu sync.Mutex
	browsers   = map[uint32]*browser{}
)

func browserOf(pid uint32) *browser {
	browsersMu.Lock()
	defer browsersMu.Unlock()
	return browsers[pid]
}

func (b *browser) handle(id int) uintptr { return uintptr(b.pid)<<32 | uintptr(uint32(id)) }

func (b *browser) windows() []browserWindow {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.wins)
}

func (b *browser) refresh() ([]browserWindow, error) {
	ws, err := readBrowserWindows(b.c)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.wins = ws
	b.mu.Unlock()
	return slices.Clone(ws), nil
}

// move places a window and updates the cached frame.
func (b *browser) move(id int, target geom.Rect) (geom.Rect, error) {
	fr, err := moveBrowserWindow(b.c, id, target)
	if err != nil {
		return fr, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.wins {
		if b.wins[i].ID == id {
			b.wins[i].Frame, b.wins[i].State = fr, stateNormal
		}
	}
	return fr, nil
}

// window converts a browser window. "maximized" is not taken over from CDP: macOS also calls a window that fills the work area zoomed, as a
// window in the only slot of a monitor does. A window that was really maximized is recognized by its frame.
func (b *browser) window(w browserWindow) Window {
	title := "Chrome"
	if w.DevTools {
		title = devtoolsTitles[0]
	}
	return Window{
		HWND: b.handle(w.ID), PID: b.pid, Rect: w.Frame, Zoomed: w.State == stateFullscreen,
		WinInfo: WinInfo{Visible: true, Iconic: w.State == stateMinimized, Title: title, Class: chromeClass, Frame: w.Frame},
	}
}

// Attach connects the window management to the CDP session of an instance and returns the handle of its window. h, the window found before
// the session existed, is returned if the windows cannot be read; window tracking then finds the window later.
func Attach(pid uint32, h uintptr, c Caller) uintptr {
	b := &browser{pid: pid, c: c}
	browsersMu.Lock()
	browsers[pid] = b
	browsersMu.Unlock()
	if ws, err := b.refresh(); err == nil && len(ws) > 0 {
		return b.handle(ws[0].ID)
	}
	return h
}

// Detach forgets the CDP session of an instance.
func Detach(pid uint32) {
	browsersMu.Lock()
	delete(browsers, pid)
	browsersMu.Unlock()
}

// find returns the instance and the CDP window ID of a handle.
func find(h uintptr) (*browser, int) {
	b := browserOf(uint32(h >> 32))
	if b == nil {
		return nil, 0
	}
	return b, int(uint32(h))
}

// InitDPI selects the coordinates of macOS.
func InitDPI() { geom.UsePoints() }

// dockSlack is how far the edges of the work area may move without counting as a change (points).
const dockSlack = 24

// lastWork holds the bounds and the work area last used for each display.
var lastWork = struct {
	mu sync.Mutex
	m  map[string][2]geom.Rect
}{m: map[string][2]geom.Rect{}}

// steadyWork returns the work area to use for a display. Every instance adds an icon to the Dock, which then shrinks or grows by a few
// points; without this, starting an instance would lay out all slots again. Hiding, showing or moving the Dock is still a change.
func steadyWork(id string, bounds, work geom.Rect) geom.Rect {
	lastWork.mu.Lock()
	defer lastWork.mu.Unlock()
	near := func(a, b int) bool { return a-b <= dockSlack && b-a <= dockSlack }
	if l, ok := lastWork.m[id]; ok && l[0] == bounds && near(l[1].X, work.X) && near(l[1].Y, work.Y) && near(l[1].Right(), work.Right()) && near(l[1].Bottom(), work.Bottom()) {
		return l[1]
	}
	lastWork.m[id] = [2]geom.Rect{bounds, work}
	return work
}

func rectOf(r mac.Rect) geom.Rect { return geom.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H} }

// ListMonitors enumerates the displays.
func ListMonitors() ([]geom.Monitor, error) {
	ds := mac.Displays()
	if len(ds) == 0 {
		return nil, errors.New(i18n.T("no display found; wingrid must run in the desktop session of a logged-in user, not over SSH", "没有找到显示器；wingrid 须在已登录用户的桌面会话里运行，不能经 SSH 运行"))
	}
	mons := make([]geom.Monitor, len(ds))
	for i, d := range ds {
		out := ""
		if d.Builtin {
			out = "internal"
		}
		mons[i] = geom.Monitor{
			Device: fmt.Sprintf("DISPLAY%d", d.ID), Primary: d.Primary, Bounds: rectOf(d.Bounds), Work: steadyWork(d.UUID, rectOf(d.Bounds), rectOf(d.Work)),
			DPI: int(96 * d.Scale), Scale: d.Scale, RefreshHz: geom.RoundHz(d.Hz), MaxRefreshHz: geom.RoundHz(d.MaxHz),
			Output: out, Name: d.Name, Vendor: geom.VendorFromEDID(byte(d.Vendor>>8), byte(d.Vendor)),
			SizeInch: geom.DiagonalInch(d.WidthMM, d.HeightMM), Builtin: d.Builtin, ID: d.UUID, TargetRead: true,
		}
	}
	geom.Annotate(mons)
	return mons, nil
}

// MonitorBounds returns the rectangles of all displays.
func MonitorBounds() []geom.Rect {
	var out []geom.Rect
	for _, d := range mac.Displays() {
		out = append(out, rectOf(d.Bounds))
	}
	return out
}

// ListWindows lists the windows of the attached instances (all of them) and the ordinary windows of other apps that are on the screen
// (front to back).
func ListWindows() []Window {
	browsersMu.Lock()
	bs := make([]*browser, 0, len(browsers))
	attached := map[uint32]bool{}
	for pid, b := range browsers {
		bs = append(bs, b)
		attached[pid] = true
	}
	browsersMu.Unlock()
	var out []Window
	for _, b := range bs {
		for _, w := range b.windows() {
			out = append(out, b.window(w))
		}
	}
	for _, w := range mac.Windows() {
		if w.Layer != 0 || attached[w.PID] {
			continue
		}
		class := ""
		if strings.HasPrefix(w.Owner, "Google Chrome") {
			class = chromeClass
		}
		r := rectOf(w.Bounds)
		out = append(out, Window{HWND: uintptr(w.Number), PID: w.PID, Rect: r, WinInfo: WinInfo{Visible: w.Alpha > 0, Title: w.Owner, Class: class, Frame: r}})
	}
	return out
}

// IsChromeWindow reports whether it is a Chrome window.
func IsChromeWindow(w Window) bool { return w.Visible && w.Class == chromeClass }

// ListProcs enumerates processes; Chrome main processes come with their command line arguments.
func ListProcs() (map[uint32]*Proc, error) {
	ps, err := mac.Procs()
	if err != nil {
		return nil, err
	}
	out := map[uint32]*Proc{}
	for _, p := range ps {
		q := &Proc{PID: p.PID, Parent: p.Parent, Exe: p.Comm}
		// Names are cut to 16 bytes: the many "Google Chrome Helper" processes are skipped
		if strings.HasPrefix(p.Comm, "Google Chrome") && !strings.HasPrefix(p.Comm, "Google Chrome He") {
			if args := mac.ProcArgs(p.PID); args != nil {
				q.Args = instance.ParseArgs(args)
			}
		}
		out[p.PID] = q
	}
	return out, nil
}

// ProcessCreated returns the start time of the process (FILETIME, like on Windows); an error if it does not exist or has exited.
func ProcessCreated(pid uint32) (int64, error) {
	p, ok := mac.ProcInfo(pid)
	if !ok {
		return 0, errors.New(i18n.T("process has exited", "进程已退出"))
	}
	return p.Created, nil
}

// ParentPID returns the PID of the parent process.
func ParentPID(pid uint32) (uint32, error) {
	p, ok := mac.ProcInfo(pid)
	if !ok {
		return 0, errors.New(i18n.T("process has exited", "进程已退出"))
	}
	return p.Parent, nil
}

// appHandle is the foreground handle of an app: its first window for an instance, otherwise the PID.
func appHandle(pid uint32) uintptr {
	if b := browserOf(pid); b != nil {
		if ws := b.windows(); len(ws) > 0 {
			return b.handle(ws[0].ID)
		}
	}
	return uintptr(pid)
}

// Foreground returns the handle of the active app.
func Foreground() uintptr { return appHandle(mac.Front()) }

// MarkForeground notes the active app before an instance window is placed or started, for RestoreForeground.
func MarkForeground() FgMark { return FgMark{HWND: uintptr(mac.Front())} }

// RestoreForeground makes the app from mark active again if one of the instances pids is active now, and reports whether none of them is.
// Placing and starting do not activate Chrome; this covers a page that opens a window at that very moment.
func RestoreForeground(mark FgMark, pids []uint32) bool {
	cur, prev := mac.Front(), uint32(mark.HWND)
	if !slices.Contains(pids, cur) || prev == cur {
		return true
	}
	return giveBack(cur, prev)
}

// giveBack makes prev the active app instead of cur and reports whether cur is no longer active.
func giveBack(cur, prev uint32) bool {
	if prev == 0 || !mac.Activate(prev) {
		return mac.Front() != cur
	}
	for range 50 {
		if mac.Front() != cur {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// Activate makes the app of the window active.
func Activate(h uintptr) {
	if b, _ := find(h); b != nil {
		mac.Activate(b.pid)
	}
}

// RaiseNoActivate does nothing: macOS cannot raise a window of another app without activating the app.
func RaiseNoActivate(h uintptr) {}

// SetNoActivate does nothing: macOS has no such window style. Window tracking gives the foreground back instead.
func SetNoActivate(h uintptr, on bool) bool { return false }

// PostClose asks the browser of the window to exit normally.
func PostClose(h uintptr) {
	if b, _ := find(h); b != nil {
		_ = syscall.Kill(int(b.pid), syscall.SIGTERM)
		return
	}
	for _, w := range ListWindows() {
		if w.HWND == h && w.PID > 1 {
			_ = syscall.Kill(int(w.PID), syscall.SIGTERM)
			return
		}
	}
}

// PlaceWindow puts a window on the target rectangle without activating it and returns the frame read back. A window of an instance without a
// CDP session cannot be moved; its frame is returned as it is.
func PlaceWindow(h uintptr, target geom.Rect) (geom.Rect, *ButtonRefresh) {
	if b, id := find(h); b != nil {
		fr, _ := b.move(id, target)
		return fr, nil
	}
	for _, w := range ListWindows() {
		if w.HWND == h {
			return w.Frame, nil
		}
	}
	return geom.Rect{}, nil
}

// PlaceMain places the instance's main window into slot and returns the frame read back. A window that does not fit is aligned as described
// at placePopup.
func PlaceMain(h uintptr, slot geom.Rect) (geom.Rect, *ButtonRefresh) {
	cur := slot
	if b, id := find(h); b != nil {
		for _, w := range b.windows() {
			if w.ID == id {
				cur = w.Frame
			}
		}
	}
	place := func(h uintptr, r geom.Rect) geom.Rect {
		fr, _ := PlaceWindow(h, r)
		return fr
	}
	return placePopup(h, slot, cur, MonitorBounds, place, place), nil
}
