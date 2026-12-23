package ui

// Win32 procedures and structs used by package ui (declared only here, not in shared files).

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	shcore   = syscall.NewLazyDLL("shcore.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	pRegisterClassExW         = user32.NewProc("RegisterClassExW")
	pCreateWindowExW          = user32.NewProc("CreateWindowExW")
	pDefWindowProcW           = user32.NewProc("DefWindowProcW")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pGetMessageW              = user32.NewProc("GetMessageW")
	pTranslateMessage         = user32.NewProc("TranslateMessage")
	pDispatchMessageW         = user32.NewProc("DispatchMessageW")
	pPostMessageW             = user32.NewProc("PostMessageW")
	pSendMessageW             = user32.NewProc("SendMessageW")
	pPostQuitMessage          = user32.NewProc("PostQuitMessage")
	pRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	pSetTimer                 = user32.NewProc("SetTimer")
	pKillTimer                = user32.NewProc("KillTimer")
	pShowWindow               = user32.NewProc("ShowWindow")
	pSetWindowPos             = user32.NewProc("SetWindowPos")
	pGetCursorPos             = user32.NewProc("GetCursorPos")
	pCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	pAppendMenuW              = user32.NewProc("AppendMenuW")
	pTrackPopupMenuEx         = user32.NewProc("TrackPopupMenuEx")
	pDestroyMenu              = user32.NewProc("DestroyMenu")
	pEndMenu                  = user32.NewProc("EndMenu")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	pMonitorFromRect          = user32.NewProc("MonitorFromRect")
	pGetMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	pGetSystemMetricsForDpi   = user32.NewProc("GetSystemMetricsForDpi")
	pGetDpiForSystem          = user32.NewProc("GetDpiForSystem")
	pBeginPaint               = user32.NewProc("BeginPaint")
	pEndPaint                 = user32.NewProc("EndPaint")
	pInvalidateRect           = user32.NewProc("InvalidateRect")
	pCreateIconFromResEx      = user32.NewProc("CreateIconFromResourceEx")
	pDestroyIcon              = user32.NewProc("DestroyIcon")
	pLoadCursorW              = user32.NewProc("LoadCursorW")
	pUpdateWindow             = user32.NewProc("UpdateWindow")
	pShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
	pShellNotifyIconGetRect   = shell32.NewProc("Shell_NotifyIconGetRect")
	pGetCurrentThreadId       = kernel32.NewProc("GetCurrentThreadId")
	pGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	pGetProcAddress           = kernel32.NewProc("GetProcAddress")
	pLoadLibraryW             = kernel32.NewProc("LoadLibraryW")
	pCreateCompatibleDC       = gdi32.NewProc("CreateCompatibleDC")
	pCreateDIBSection         = gdi32.NewProc("CreateDIBSection")
	pSelectObject             = gdi32.NewProc("SelectObject")
	pDeleteObject             = gdi32.NewProc("DeleteObject")
	pDeleteDC                 = gdi32.NewProc("DeleteDC")
	pCreateFontIndirectW      = gdi32.NewProc("CreateFontIndirectW")
	pSetTextColor             = gdi32.NewProc("SetTextColor")
	pSetBkMode                = gdi32.NewProc("SetBkMode")
	pSetTextAlign             = gdi32.NewProc("SetTextAlign")
	pTextOutW                 = gdi32.NewProc("TextOutW")
	pGetTextExtentPoint32W    = gdi32.NewProc("GetTextExtentPoint32W")
	pGetTextMetricsW          = gdi32.NewProc("GetTextMetricsW")
	pBitBlt                   = gdi32.NewProc("BitBlt")
	pGdiFlush                 = gdi32.NewProc("GdiFlush")
	pDwmSetWindowAttribute    = dwmapi.NewProc("DwmSetWindowAttribute")
	pDwmExtendFrameIntoClient = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
	pGetDpiForMonitor         = shcore.NewProc("GetDpiForMonitor")
	pRegGetValueW             = advapi32.NewProc("RegGetValueW")
)

const (
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmSettingChange  = 0x001A
	wmMouseActivate  = 0x0021
	wmNCActivate     = 0x0086
	wmTimer          = 0x0113
	wmMouseMove      = 0x0200
	wmContextMenu    = 0x007B
	wmDpiChanged     = 0x02E0
	wmUser           = 0x0400
	wmApp            = 0x8000
	wmTrayCB         = wmApp + 1 // tray icon callback
	wmCall           = wmApp + 2 // run queued functions on the UI thread
	ninSelect        = wmUser + 0
	ninKeySelect     = wmUser + 1
	ninPopupOpen     = wmUser + 6
	ninPopupClose    = wmUser + 7
	maNoActivate     = 3
	wsPopup          = 0x80000000
	wsExTopmost      = 0x00000008
	wsExToolWindow   = 0x00000080
	wsExNoActivate   = 0x08000000
	csDropShadow     = 0x00020000
	swHide           = 0
	swShowNoActivate = 4
	swpNoActivate    = 0x0010
	hwndTopmost      = ^uintptr(0) // (HWND)-1

	nimAdd, nimModify, nimDelete, nimSetVersion = 0, 1, 2, 4
	nifMessage, nifIcon, nifTip, nifInfo        = 0x1, 0x2, 0x4, 0x10
	niifUser, niifLargeIcon                     = 0x4, 0x20
	notifyIconVersion4                          = 4

	mfString, mfGrayed, mfChecked, mfPopup, mfSeparator = 0x0, 0x1, 0x8, 0x10, 0x800
	tpmRightButton, tpmReturnCmd                        = 0x2, 0x100

	smCxIcon, smCxSmIcon  = 11, 49
	monitorDefaultNearest = 2
	mdtEffectiveDpi       = 0

	dwmwaUseImmersiveDarkMode = 20
	dwmwaWindowCornerPref     = 33
	dwmwaSystemBackdropType   = 38
	dwmwcpRound               = 2
	dwmsbtTransientWindow     = 3 // acrylic (for transient surfaces)

	antialiasedQuality = 4
	taBaseline         = 24
	bkTransparent      = 1
	srcCopy            = 0x00CC0020
)

type point struct{ X, Y int32 }

type rect struct{ Left, Top, Right, Bottom int32 }

type msgT struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type notifyIconData struct {
	Size        uint32
	HWnd        uintptr
	ID          uint32
	Flags       uint32
	CallbackMsg uint32
	Icon        uintptr
	Tip         [128]uint16
	State       uint32
	StateMask   uint32
	Info        [256]uint16
	Version     uint32 // shared with uTimeout
	InfoTitle   [64]uint16
	InfoFlags   uint32
	GUID        [16]byte
	BalloonIcon uintptr
}

type notifyIconIdentifier struct {
	Size uint32
	HWnd uintptr
	ID   uint32
	GUID [16]byte
}

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

type paintStruct struct {
	HDC       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type logFont struct {
	Height         int32
	Width          int32
	Escapement     int32
	Orientation    int32
	Weight         int32
	Italic         byte
	Underline      byte
	StrikeOut      byte
	CharSet        byte
	OutPrecision   byte
	ClipPrecision  byte
	Quality        byte
	PitchAndFamily byte
	FaceName       [32]uint16
}

type textMetric struct {
	Height, Ascent, Descent, InternalLeading, ExternalLeading int32
	AveCharWidth, MaxCharWidth, Weight, Overhang              int32
	DigitizedAspectX, DigitizedAspectY                        int32
	FirstChar, LastChar, DefaultChar, BreakChar               uint16
	Italic, Underlined, StruckOut, PitchAndFamily, CharSet    byte
}

type margins struct{ Left, Right, Top, Bottom int32 }

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func utf16Copy(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}

// How to pass pointers (important): a pointer handed to Win32 is always written as uintptr(unsafe.Pointer(&x)) directly in the
// arguments of LazyProc.Call. Only in this form does the compiler, following //go:uintptrescapes, move x to the heap and keep it
// alive until the call returns. When converted through a helper (the former ptr(&x)), x stays on the goroutine stack, while
// GetMessage, TaskDialogIndirect and other calls on the UI thread call back into Go (wndProc). During the callback the stack may
// grow, or be shrunk by the GC, and move as a whole, which invalidates the address Windows holds: GetMessage then writes the
// message into the freed old stack (the message is lost, such as the WM_CLOSE used to quit; if another goroutine has reused that
// stack its frames are corrupted, ending in a 0xc0000005 crash).

// addrOf is only for storing addresses in structs handed to Win32 (such as the string pointers in TASKDIALOGCONFIG).
// The caller must make sure the target is on the heap and stays alive until Win32 is done with it (runtime.KeepAlive).
// Do not use it for arguments of Call.
func addrOf[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

// appsUseLightTheme reads AppsUseLightTheme under HKCU\...\Themes\Personalize.
func appsUseLightTheme() (uint32, bool) {
	var v, n uint32 = 0, 4
	const hkcu, rrfDword = 0x80000001, 0x10
	r, _, _ := pRegGetValueW.Call(hkcu, uintptr(unsafe.Pointer(u16(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`))),
		uintptr(unsafe.Pointer(u16("AppsUseLightTheme"))), rrfDword, 0, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&n)))
	return v, r == 0
}

func loWord(v uintptr) uint32 { return uint32(v & 0xFFFF) }

func getXY(v uintptr) (int32, int32) {
	return int32(int16(v & 0xFFFF)), int32(int16((v >> 16) & 0xFFFF))
}
