package measure

// Recording the audio of a process with Windows process loopback capture (ActivateAudioInterfaceAsync +
// AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS, INCLUDE_TARGET_PROCESS_TREE). The target is the main Chrome process of the port,
// so only this instance (including its renderer and audio subprocesses) is recorded. COM is called with syscall only:
// the vtable of IActivateAudioInterfaceCompletionHandler is built here, all others are called by vtable index.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/i18n"
)

type guid struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

var (
	iidIUnknown            = guid{0x00000000, 0x0000, 0x0000, [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIAgileObject        = guid{0x94ea2b94, 0xe9cc, 0x49e0, [8]byte{0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90}}
	iidCompletionHandler   = guid{0x41D949AB, 0x9862, 0x444A, [8]byte{0x80, 0xF6, 0xC2, 0x61, 0x33, 0x4D, 0xA5, 0xEB}}
	iidIAudioClient        = guid{0x1CB9AD4C, 0xDBFA, 0x4c32, [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient = guid{0xC8ADBD64, 0xE71E, 0x48a0, [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}

	ole32                        = syscall.NewLazyDLL("ole32.dll")
	pCoInitializeEx              = ole32.NewProc("CoInitializeEx")
	pCoUninitialize              = ole32.NewProc("CoUninitialize")
	mmdevapi                     = syscall.NewLazyDLL("mmdevapi.dll")
	pActivateAudioInterfaceAsync = mmdevapi.NewProc("ActivateAudioInterfaceAsync")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	pCreateEventW                = kernel32.NewProc("CreateEventW")
	pSetEvent                    = kernel32.NewProc("SetEvent")
	pGetProcessHeap              = kernel32.NewProc("GetProcessHeap")
	pHeapAlloc                   = kernel32.NewProc("HeapAlloc")
	pHeapFree                    = kernel32.NewProc("HeapFree")
	pQueryPerformanceCounter     = kernel32.NewProc("QueryPerformanceCounter")
	pQueryPerformanceFrequency   = kernel32.NewProc("QueryPerformanceFrequency")
)

const (
	audclntStreamflagsLoopback      = 0x00020000
	audclntStreamflagsEventCallback = 0x00040000
	audclntStreamflagsAutoConvert   = 0x80000000
	audclntStreamflagsSrcDefault    = 0x08000000
	audclntBufferflagsSilent        = 0x2
	vtBlob                          = 65
	audioMaxDuration                = time.Hour // limit when no number of seconds is given and no stop signal arrives
)

// comCall calls a COM method by its vtable index. Callers write uintptr(unsafe.Pointer(&x)) in the arguments to pass
// the address of an out parameter; //go:uintptrescapes makes these x escape to the heap and keeps them alive until the
// return (as for LazyProc.Call). Without it x stays on the goroutine stack; if the stack grows or is shrunk by the GC
// after the conversion and before the system call it moves, and COM writes the result to the old address, corrupting a
// stack that was freed (and may already be in use by another goroutine).
//
//go:uintptrescapes
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	// obj points to a COM object whose first field is the vtable pointer; read it by a pointer to pointer conversion of the variable's address
	o := *(**[1]uintptr)(unsafe.Pointer(&obj))
	vt := o[0]
	fn := (*(**[64]uintptr)(unsafe.Pointer(&vt)))[idx]
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

func hrErr(what string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf(i18n.T("%s failed: HRESULT 0x%08X", "%s 失败：HRESULT 0x%08X"), what, uint32(hr))
	}
	return nil
}

// Completion callback object IActivateAudioInterfaceCompletionHandler: allocated separately on the process heap for
// each activation (C memory, not moved or collected by the GC), with a reference count and its own event handle.
// ActivateAudioInterfaceAsync calls AddRef and calls back asynchronously on another thread, possibly calling
// ActivateCompleted / Release only after the caller is done (for example after a timeout). The event is closed and the
// memory freed only when the reference count reaches zero, so a late callback neither calls SetEvent on a closed handle
// (whose value may have been reused) nor reads freed memory. A single global object with a global event handle would
// not do: concurrent recordings would overwrite each other, and a late callback would call SetEvent on a handle closed
// after a timeout.
type completionHandler struct {
	vtbl  uintptr // points to handlerVtbl (a package variable, which does not move)
	ref   int32
	_     int32
	event uintptr
}

var handlerVtbl [4]uintptr

func handlerAt(this uintptr) *completionHandler { return *(**completionHandler)(unsafe.Pointer(&this)) }

func init() {
	handlerVtbl = [4]uintptr{
		syscall.NewCallback(func(this uintptr, riid *guid, ppv *uintptr) uintptr {
			if *riid == iidIUnknown || *riid == iidCompletionHandler || *riid == iidIAgileObject {
				atomic.AddInt32(&handlerAt(this).ref, 1)
				*ppv = this
				return 0
			}
			*ppv = 0
			return 0x80004002 // E_NOINTERFACE
		}),
		syscall.NewCallback(func(this uintptr) uintptr { return uintptr(atomic.AddInt32(&handlerAt(this).ref, 1)) }),
		syscall.NewCallback(func(this uintptr) uintptr { return handlerRelease(this) }),
		syscall.NewCallback(func(this, op uintptr) uintptr {
			pSetEvent.Call(handlerAt(this).event)
			return 0
		}),
	}
}

func handlerRelease(this uintptr) uintptr {
	h := handlerAt(this)
	n := atomic.AddInt32(&h.ref, -1)
	if n == 0 {
		syscall.CloseHandle(syscall.Handle(h.event))
		heap, _, _ := pGetProcessHeap.Call()
		pHeapFree.Call(heap, 0, this)
	}
	return uintptr(n)
}

// newHandler allocates a completion callback object (reference count 1, owned by the caller); it returns 0 on failure.
func newHandler() uintptr {
	heap, _, _ := pGetProcessHeap.Call()
	p, _, _ := pHeapAlloc.Call(heap, 0x8, unsafe.Sizeof(completionHandler{})) // HEAP_ZERO_MEMORY
	if p == 0 {
		return 0
	}
	ev, _, _ := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		pHeapFree.Call(heap, 0, p)
		return 0
	}
	h := handlerAt(p)
	h.vtbl = uintptr(unsafe.Pointer(&handlerVtbl))
	h.ref = 1
	h.event = ev
	return p
}

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	Size           uint16
}

type loopbackParams struct {
	ActivationType uint32 // AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK = 1
	TargetPID      uint32
	Mode           uint32 // PROCESS_LOOPBACK_MODE_INCLUDE_TARGET_PROCESS_TREE = 0
}

type propVariantBlob struct {
	VT       uint16
	_        [3]uint16
	Size     uint32
	_        uint32
	BlobData uintptr
}

func qpcNow() int64 {
	var c int64
	pQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&c)))
	return c
}

// activateLoopback activates the loopback IAudioClient of the target process tree.
func activateLoopback(pid uint32) (uintptr, error) {
	h := newHandler()
	if h == 0 {
		return 0, errors.New(i18n.T("cannot allocate the callback object for audio activation", "分配音频激活回调对象失败"))
	}
	defer handlerRelease(h) // drops only our own reference; the system releases the one it holds
	params := &loopbackParams{ActivationType: 1, TargetPID: pid, Mode: 0}
	pv := &propVariantBlob{VT: vtBlob, Size: uint32(unsafe.Sizeof(*params)), BlobData: uintptr(unsafe.Pointer(params))}
	path, _ := syscall.UTF16PtrFromString(`VAD\Process_Loopback`)
	var op uintptr
	hr, _, _ := pActivateAudioInterfaceAsync.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&iidIAudioClient)),
		uintptr(unsafe.Pointer(pv)), h, uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(params)
	if err := hrErr("ActivateAudioInterfaceAsync", hr); err != nil {
		return 0, err
	}
	defer comRelease(op)
	if ev, _ := syscall.WaitForSingleObject(syscall.Handle(handlerAt(h).event), 10000); ev != syscall.WAIT_OBJECT_0 {
		return 0, errors.New(i18n.T("timed out waiting for the audio interface to be activated", "等待音频接口激活超时"))
	}
	var hrAct, unk uintptr
	if err := hrErr("GetActivateResult", comCall(op, 3, uintptr(unsafe.Pointer(&hrAct)), uintptr(unsafe.Pointer(&unk)))); err != nil {
		return 0, err
	}
	if err := hrErr(i18n.T("activating process loopback", "激活进程回环"), hrAct); err != nil {
		return 0, err
	}
	return unk, nil // IAudioClient is what was requested
}

// RecordAudio records only the audio of the process tree of pid with process loopback, to out (WAV) and a .json sidecar
// of the same name. It stops after the given number of seconds (0 for at most 1 hour), when stop is closed or when the
// target process exits.
func RecordAudio(pid uint32, port int, out string, seconds int, stop <-chan struct{}) (*AudioResult, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := struct{ PID uint32 }{pid}
	if hr, _, _ := pCoInitializeEx.Call(0, 0); hr == 0 || hr == 1 { // COINIT_MULTITHREADED; both S_OK and S_FALSE must be balanced
		defer pCoUninitialize.Call()
	}
	// Create the event handle first and close it last: the audio engine may still call SetEvent on it until IAudioClient is released
	ev, _, _ := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return nil, errors.New(i18n.T("CreateEvent failed", "CreateEvent 失败"))
	}
	defer syscall.CloseHandle(syscall.Handle(ev))
	client, err := activateLoopback(p.PID)
	if err != nil {
		return nil, err
	}
	defer comRelease(client)
	wf := waveFormatEx{FormatTag: 1, Channels: AudioChannels, SamplesPerSec: AudioRate, AvgBytesPerSec: AudioRate * AudioBlock, BlockAlign: AudioBlock, BitsPerSample: AudioBits}
	flags := uintptr(audclntStreamflagsLoopback | audclntStreamflagsEventCallback | audclntStreamflagsAutoConvert | audclntStreamflagsSrcDefault)
	if err := hrErr("IAudioClient.Initialize", comCall(client, 3, 0, flags, 2_000_000, 0, uintptr(unsafe.Pointer(&wf)), 0)); err != nil {
		return nil, err
	}
	if err := hrErr("SetEventHandle", comCall(client, 13, ev)); err != nil {
		return nil, err
	}
	var capture uintptr
	if err := hrErr("GetService", comCall(client, 14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture)))); err != nil {
		return nil, err
	}
	defer comRelease(capture)

	f, err := os.Create(out)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Write(WAVHeader(0, AudioRate, AudioChannels, AudioBits)); err != nil {
		return nil, err
	}
	proc, _ := syscall.OpenProcess(0x00100000, false, p.PID) // SYNCHRONIZE
	defer syscall.CloseHandle(proc)

	var freq int64
	pQueryPerformanceFrequency.Call(uintptr(unsafe.Pointer(&freq)))
	if err := hrErr("IAudioClient.Start", comCall(client, 10)); err != nil {
		return nil, err
	}
	defer comCall(client, 11) // Stop (also when returning an error, so that nothing is sent to the event and buffer before Release)
	startQPC, startWall := qpcNow(), time.Now()
	start100 := qpc100ns(startQPC, freq)
	sc := AudioSidecar{Port: port, PID: p.PID, WAV: out, Rate: AudioRate, Channels: AudioChannels, Bits: AudioBits,
		StartQPC: startQPC, QPCFreq: freq, StartWallMS: startWall.UnixMilli(), StartWallNS: startWall.UnixNano()}
	fmt.Fprintf(os.Stderr, "recording the audio of port %d (PID %d) → %s\n", port, p.PID, out)
	limit := audioMaxDuration
	if seconds > 0 {
		limit = time.Duration(seconds) * time.Second
	}
	var written int64
	zero := make([]byte, AudioRate*AudioBlock/10)
	writeZeros := func(n int64) {
		for n > 0 {
			k := min(n, int64(len(zero)/AudioBlock))
			f.Write(zero[:k*AudioBlock])
			n -= k
			written += k
			sc.PaddedFr += k
		}
	}
	for {
		elapsed := time.Since(startWall)
		switch {
		case elapsed >= limit:
			sc.StopReason = map[bool]string{true: "seconds", false: "max"}[seconds > 0]
		case stopped(stop):
			sc.StopReason = "stop"
		default:
			if w, _ := syscall.WaitForSingleObject(proc, 0); w == syscall.WAIT_OBJECT_0 {
				sc.StopReason = "target-exited"
			}
		}
		if sc.StopReason != "" {
			break
		}
		syscall.WaitForSingleObject(syscall.Handle(ev), 100)
		for {
			var n uint32
			if hr := comCall(capture, 5, uintptr(unsafe.Pointer(&n))); int32(hr) < 0 || n == 0 {
				break
			}
			var data uintptr
			var frames, bflags uint32
			var devPos, qpc uint64
			if err := hrErr("GetBuffer", comCall(capture, 3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)),
				uintptr(unsafe.Pointer(&bflags)), uintptr(unsafe.Pointer(&devPos)), uintptr(unsafe.Pointer(&qpc)))); err != nil {
				return nil, err
			}
			// The system sends no packets while the target process is silent: pad with silence by the QPC position of
			// the packet, so that frame n is the moment n/rate seconds after the start
			writeZeros(PadFrames(written, int64(qpc), start100))
			if bflags&audclntBufferflagsSilent != 0 || data == 0 {
				writeZeros(int64(frames))
			} else {
				f.Write(unsafe.Slice(*(**byte)(unsafe.Pointer(&data)), int(frames)*AudioBlock))
				written += int64(frames)
			}
			comCall(capture, 4, uintptr(frames))
		}
	}
	// Pad the end to the actual duration
	writeZeros(max(0, int64(time.Since(startWall).Seconds()*AudioRate)-written-GapToleranceF))
	if _, err := f.WriteAt(WAVHeader(uint32(written*AudioBlock), AudioRate, AudioChannels, AudioBits), 0); err != nil {
		return nil, err
	}
	sc.Frames = written
	sc.Seconds = float64(written) / AudioRate
	side := strings.TrimSuffix(out, filepath.Ext(out)) + ".json"
	b, _ := json.MarshalIndent(sc, "", "  ")
	if err := os.WriteFile(side, append(b, '\n'), 0o644); err != nil {
		return nil, err
	}
	return &AudioResult{WAV: out, Sidecar: side, Seconds: sc.Seconds, Frames: sc.Frames, PaddedFrames: sc.PaddedFr, StopReason: sc.StopReason}, nil
}

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}
