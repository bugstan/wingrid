package measure

// GPU usage sampling: PDH counter \GPU Engine(*)\Utilization Percentage, sampled every second, counting only the main
// Chrome process of the port and its descendants (including the GPU process).

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/winmgr"
)

var (
	pdh                          = syscall.NewLazyDLL("pdh.dll")
	pPdhOpenQueryW               = pdh.NewProc("PdhOpenQueryW")
	pPdhAddEnglishCounterW       = pdh.NewProc("PdhAddEnglishCounterW")
	pPdhCollectQueryData         = pdh.NewProc("PdhCollectQueryData")
	pPdhGetFormattedCounterArray = pdh.NewProc("PdhGetFormattedCounterArrayW")
	pPdhCloseQuery               = pdh.NewProc("PdhCloseQuery")
)

const (
	pdhFmtDouble = 0x00000200
	pdhMoreData  = 0x800007D2
)

type pdhItem struct {
	Name   *uint16
	Status uint32
	_      uint32
	Value  float64
}

func pdhSample(counter uintptr) (GPUSample, error) {
	var size, count uint32
	r, _, _ := pPdhGetFormattedCounterArray.Call(counter, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(r) != pdhMoreData {
		if r == 0 {
			return GPUSample{}, nil
		}
		return nil, fmt.Errorf(i18n.T("PdhGetFormattedCounterArray: 0x%X", "PdhGetFormattedCounterArray：0x%X"), r)
	}
	buf := make([]byte, size)
	r, _, _ = pPdhGetFormattedCounterArray.Call(counter, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 {
		return nil, fmt.Errorf(i18n.T("PdhGetFormattedCounterArray: 0x%X", "PdhGetFormattedCounterArray：0x%X"), r)
	}
	items := unsafe.Slice((*pdhItem)(unsafe.Pointer(&buf[0])), count)
	out := GPUSample{}
	for _, it := range items {
		if it.Status == 0 { // PDH_CSTATUS_VALID_DATA
			out[utf16PtrString(it.Name)] += it.Value
		}
	}
	return out, nil
}

func utf16PtrString(p *uint16) string {
	if p == nil {
		return ""
	}
	var s []uint16
	for ptr := unsafe.Pointer(p); ; ptr = unsafe.Add(ptr, 2) {
		c := *(*uint16)(ptr)
		if c == 0 {
			break
		}
		s = append(s, c)
	}
	return syscall.UTF16ToString(s)
}

// GPU samples the GPU engine usage of pid and its descendants (including the GPU process) once a second for the given number of seconds.
func GPU(pid uint32, seconds int) (*GPUReport, error) {
	p := struct{ PID uint32 }{pid}
	var q, c uintptr
	if r, _, _ := pPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&q))); r != 0 {
		return nil, fmt.Errorf(i18n.T("PdhOpenQuery: 0x%X", "PdhOpenQuery：0x%X"), r)
	}
	defer pPdhCloseQuery.Call(q)
	path, _ := syscall.UTF16PtrFromString(`\GPU Engine(*)\Utilization Percentage`)
	if r, _, _ := pPdhAddEnglishCounterW.Call(q, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&c))); r != 0 {
		return nil, fmt.Errorf(i18n.T("PdhAddEnglishCounter: 0x%X", "PdhAddEnglishCounter：0x%X"), r)
	}
	pPdhCollectQueryData.Call(q) // a rate counter needs a baseline sample first
	var samples []GPUSample
	pids := map[uint32]bool{}
	for range seconds {
		time.Sleep(time.Second)
		if r, _, _ := pPdhCollectQueryData.Call(q); r != 0 {
			return nil, fmt.Errorf(i18n.T("PdhCollectQueryData: 0x%X", "PdhCollectQueryData：0x%X"), r)
		}
		smp, err := pdhSample(c)
		if err != nil {
			return nil, err
		}
		samples = append(samples, smp)
		// The process tree is read again every second (the GPU process may restart)
		if procs, err := winmgr.ListProcs(); err == nil {
			parent := map[uint32]uint32{}
			for pid, e := range procs {
				parent[pid] = e.Parent
			}
			for k := range ProcessTree(p.PID, parent) {
				pids[k] = true
			}
		}
	}
	if len(samples) == 0 {
		return nil, errors.New(i18n.T("no samples", "没有采样"))
	}
	list := make([]uint32, 0, len(pids))
	for k := range pids {
		list = append(list, k)
	}
	return &GPUReport{PID: p.PID, Seconds: seconds, PIDs: list, Engines: AggregateGPU(samples, pids)}, nil
}
