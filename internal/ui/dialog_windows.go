package ui

// Task dialog (TaskDialogIndirect, comctl32 v6): main instruction, text, expandable details, wingrid icon, localized buttons.
// Needs Common Controls v6, declared in the process manifest (winres/wingrid.manifest, embedded by go-winres at build time).

import (
	"encoding/binary"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/bugstan/wingrid/internal/i18n"
)

var (
	tdOnce sync.Once
	tdProc uintptr // TaskDialogIndirect; 0 if unavailable
)

// taskDialogProc returns TaskDialogIndirect of comctl32 v6 (present only because the process manifest winres/wingrid.manifest
// declares Common Controls v6).
func taskDialogProc() uintptr {
	tdOnce.Do(func() {
		cname := []byte("TaskDialogIndirect\x00") // GetProcAddress takes an ANSI name
		if h, _, _ := pLoadLibraryW.Call(uintptr(unsafe.Pointer(u16("comctl32.dll")))); h != 0 {
			tdProc, _, _ = pGetProcAddress.Call(h, uintptr(unsafe.Pointer(&cname[0])))
		}
	})
	return tdProc
}

// Confirm shows a task dialog and returns true if the user clicks the okText button, false on Cancel, Esc or closing it.
// details go into the expandable section (such as the list of instances to close). The dialog runs modally on the UI thread;
// Confirm may be called from any goroutine and blocks until the dialog is closed.
func (t *Tray) Confirm(title, text string, details []string, okText string) bool {
	ok := false
	t.call(func() { ok = t.taskDialog(title, text, details, okText) })
	return ok
}

// TASKDIALOGCONFIG is packed to 1 byte (pshpack1 in commctrl.h), 160 bytes on x64; it is filled in here by offset.
const (
	tdcSize         = 160
	tdfUseHIconMain = 0x0002
	tdfAllowCancel  = 0x0008
	idOK, idCancel  = 1, 2
)

func (t *Tray) taskDialog(title, text string, details []string, okText string) bool {
	proc := taskDialogProc()
	if proc == 0 {
		t.logf("task dialog: TaskDialogIndirect of comctl32 v6 not found (the exe has no embedded manifest declaring Common Controls v6)")
		return false
	}
	if okText == "" {
		okText = i18n.T("OK", "确定")
	}
	strs := []*uint16{u16("wingrid"), u16(title), u16(text), u16(strings.Join(details, "\n")),
		u16(i18n.T("Hide details", "隐藏详细信息")), u16(i18n.T("Show details", "显示详细信息")), u16(okText), u16(i18n.T("Cancel", "取消"))}
	// The config and the button table share one buffer: 160 bytes of TASKDIALOGCONFIG followed by 24 bytes for two
	// TASKDIALOG_BUTTON (packed to 1 byte: int nButtonID + PCWSTR, 12 bytes each). The whole buffer escapes to the heap through
	// the callEsc argument, so the addresses held by comctl32 stay valid when the modal loop calls back into Go and the stack moves.
	c := make([]byte, tdcSize+24)
	u32 := func(off int, v uint32) { binary.LittleEndian.PutUint32(c[off:], v) }
	u64 := func(off int, v uintptr) { binary.LittleEndian.PutUint64(c[off:], uint64(v)) }
	u32(tdcSize, idOK)
	u64(tdcSize+4, addrOf(strs[6]))
	u32(tdcSize+12, idCancel)
	u64(tdcSize+16, addrOf(strs[7]))
	flags := uint32(tdfAllowCancel)
	if t.hBig != 0 {
		flags |= tdfUseHIconMain
	}
	u32(0, tdcSize)
	u64(4, t.hwnd)               // hwndParent
	u32(20, flags)               // dwFlags
	u64(28, addrOf(strs[0]))     // pszWindowTitle
	u64(36, t.hBig)              // hMainIcon
	u64(44, addrOf(strs[1]))     // pszMainInstruction
	u64(52, addrOf(strs[2]))     // pszContent
	u32(60, 2)                   // cButtons
	u64(64, addrOf(&c[tdcSize])) // pButtons
	u32(72, idCancel)            // nDefaultButton: Cancel, so that an accidental Enter does nothing
	if len(details) > 0 {
		u64(100, addrOf(strs[3])) // pszExpandedInformation
		u64(108, addrOf(strs[4])) // pszExpandedControlText
		u64(116, addrOf(strs[5])) // pszCollapsedControlText
	}

	var button int32
	t.pop.hide()
	prev, _, _ := pGetForegroundWindow.Call()
	r := callEsc(proc, uintptr(unsafe.Pointer(&c[0])), uintptr(unsafe.Pointer(&button)), 0, 0)
	runtime.KeepAlive(strs)
	runtime.KeepAlive(c)
	// When the dialog closes, the system makes this thread's hidden window the foreground window; hand the foreground back to
	// the window that had it before (allowed because we are the foreground at this moment).
	if fg, _, _ := pGetForegroundWindow.Call(); fg == t.hwnd && prev != 0 && prev != t.hwnd {
		pSetForegroundWindow.Call(prev)
	}
	if r != 0 {
		t.logf("task dialog failed: HRESULT 0x%X", uint32(r))
	}
	return r == 0 && button == idOK
}

// callEsc calls Win32 by function address (for procedures from GetProcAddress). syscall.SyscallN only keeps the objects its
// arguments point to alive and does not move them to the heap, while TaskDialogIndirect runs a modal loop that calls back into Go,
// during which the stack may move. //go:uintptrescapes makes x in an argument uintptr(unsafe.Pointer(&x)) escape to the heap
// (the same guarantee as LazyProc.Call).
//
//go:uintptrescapes
func callEsc(fn uintptr, a ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(fn, a...)
	return r
}
