package winmgr

// Refresh rate, adapter and output type of the monitors: QueryDisplayConfig (the refresh rate is a rational number
// such as 59.94 / 120; the output type tells built-in / HDMI / DP / indirect displays apart) is matched by GDI device
// name (DISPLAY1) to the results of EnumDisplayMonitors; the adapter name is DeviceString of EnumDisplayDevices. The
// model is FriendlyName of the DisplayConfigGetDeviceInfo target name (the monitor name in the EDID); vendor code and
// physical size come from the monitor's EDID in the registry (HKLM\SYSTEM\CurrentControlSet\Enum\DISPLAY\<model
// code>\<instance>\Device Parameters\EDID, located by the target's device path), and the vendor code falls back to
// the EDID manufacturer ID in the target name if that cannot be read. Unavailable fields stay empty; the refresh rate
// falls back to the integer Hz of EnumDisplaySettings.

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
)

var (
	pGetDisplayConfigBufferSizes = user32.NewProc("GetDisplayConfigBufferSizes")
	pQueryDisplayConfig          = user32.NewProc("QueryDisplayConfig")
	pDisplayConfigGetDeviceInfo  = user32.NewProc("DisplayConfigGetDeviceInfo")
	pEnumDisplayDevicesW         = user32.NewProc("EnumDisplayDevicesW")
	pEnumDisplaySettingsW        = user32.NewProc("EnumDisplaySettingsW")
	advapi32                     = syscall.NewLazyDLL("advapi32.dll")
	pRegGetValueW                = advapi32.NewProc("RegGetValueW")
)

const (
	qdcOnlyActivePaths     = 0x2
	errInsufficientBuffer  = 122
	dcGetSourceName        = 1
	dcGetTargetName        = 2
	enumCurrentSettings    = ^uint32(0) // ENUM_CURRENT_SETTINGS = (DWORD)-1
	displayDeviceAttached  = 0x1
	devmodeDisplayFreqOffs = 184 // offset of DEVMODEW.dmDisplayFrequency
	devmodePelsWidthOffs   = 172 // DEVMODEW.dmPelsWidth (dmPelsHeight is the next 4 bytes)
	devmodeSize            = 220
	dcTargetEdidIDsValid   = 0x4        // DISPLAYCONFIG_TARGET_DEVICE_NAME_FLAGS.edidIdsValid
	hkeyLocalMachine       = 0x80000002 // HKEY_LOCAL_MACHINE
	rrfRtRegBinary         = 0x8        // RRF_RT_REG_BINARY
)

type luid struct {
	Low  uint32
	High int32
}

type dcRational struct{ Num, Den uint32 }

// DISPLAYCONFIG_PATH_INFO (72 bytes)
type dcPathInfo struct {
	SrcAdapter   luid
	SrcID        uint32
	SrcModeIdx   uint32
	SrcStatus    uint32
	TgtAdapter   luid
	TgtID        uint32
	TgtModeIdx   uint32
	TgtOutput    uint32
	TgtRotation  uint32
	TgtScaling   uint32
	TgtRefresh   dcRational
	TgtScanLine  uint32
	TgtAvailable int32
	TgtStatus    uint32
	Flags        uint32
}

// DISPLAYCONFIG_MODE_INFO (64 bytes, contains UINT64, aligned to 8)
type dcModeInfo struct{ _ [8]uint64 }

type dcHeader struct {
	Type      uint32
	Size      uint32
	AdapterID luid
	ID        uint32
}

type dcSourceName struct {
	H       dcHeader
	GDIName [32]uint16
}

type dcTargetName struct {
	H            dcHeader
	Flags        uint32
	Output       uint32
	EdidMfr      uint16
	EdidProduct  uint16
	Connector    uint32
	FriendlyName [64]uint16
	DevicePath   [128]uint16
}

type displayDevice struct {
	Cb           uint32
	DeviceName   [32]uint16
	DeviceString [128]uint16
	StateFlags   uint32
	DeviceID     [128]uint16
	DeviceKey    [128]uint16
}

// queryDisplayConfig returns the information of the active paths by GDI device name (without the \\.\ prefix); nil on
// failure.
func queryDisplayConfig() map[string]displayInfo {
	var nPaths, nModes uint32
	for range 3 {
		if r, _, _ := pGetDisplayConfigBufferSizes.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&nPaths)), uintptr(unsafe.Pointer(&nModes))); r != 0 || nPaths == 0 {
			return nil
		}
		paths := make([]dcPathInfo, nPaths)
		modes := make([]dcModeInfo, max(nModes, 1))
		r, _, _ := pQueryDisplayConfig.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&nPaths)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(unsafe.Pointer(&nModes)), uintptr(unsafe.Pointer(&modes[0])), 0)
		if r == errInsufficientBuffer {
			continue
		}
		if r != 0 {
			return nil
		}
		out := map[string]displayInfo{}
		for _, p := range paths[:nPaths] {
			src := dcSourceName{H: dcHeader{Type: dcGetSourceName, Size: uint32(unsafe.Sizeof(dcSourceName{})), AdapterID: p.SrcAdapter, ID: p.SrcID}}
			if r, _, _ := pDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&src))); r != 0 {
				continue
			}
			dev := strings.TrimPrefix(syscall.UTF16ToString(src.GDIName[:]), `\\.\`)
			info := displayInfo{output: p.TgtOutput}
			if p.TgtRefresh.Den != 0 {
				info.refresh = float64(p.TgtRefresh.Num) / float64(p.TgtRefresh.Den)
			}
			tgt := dcTargetName{H: dcHeader{Type: dcGetTargetName, Size: uint32(unsafe.Sizeof(dcTargetName{})), AdapterID: p.TgtAdapter, ID: p.TgtID}}
			if r, _, _ := pDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&tgt))); r == 0 {
				info.tgtRead = true
				info.name = syscall.UTF16ToString(tgt.FriendlyName[:])
				if tgt.Output != 0 {
					info.output = tgt.Output
				}
				path := syscall.UTF16ToString(tgt.DevicePath[:])
				info.id = geom.MonitorInstanceID(path)
				if v, w, h, ok := geom.ParseEDID(readEDID(path)); ok {
					info.vendor, info.wmm, info.hmm = v, w, h
				}
				if info.vendor == "" && tgt.Flags&dcTargetEdidIDsValid != 0 {
					// The manufacturer ID in the target name is bytes 8 and 9 of the EDID read as little-endian
					info.vendor = geom.VendorFromEDID(byte(tgt.EdidMfr), byte(tgt.EdidMfr>>8))
				}
			}
			// In clone mode (several targets for one source) only the first is kept
			if _, seen := out[dev]; !seen {
				out[dev] = info
			}
		}
		return out
	}
	return nil
}

// readEDID reads the EDID (starting with the 128-byte base block) from the registry by target device path; nil if
// unreadable.
func readEDID(devicePath string) []byte {
	key := geom.EDIDRegKey(devicePath)
	if key == "" {
		return nil
	}
	k, err := syscall.UTF16PtrFromString(key)
	if err != nil {
		return nil
	}
	v, _ := syscall.UTF16PtrFromString("EDID")
	buf := make([]byte, 1024)
	n := uint32(len(buf))
	if r, _, _ := pRegGetValueW.Call(hkeyLocalMachine, uintptr(unsafe.Pointer(k)), uintptr(unsafe.Pointer(v)), rrfRtRegBinary, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r != 0 {
		return nil
	}
	return buf[:n]
}

// adapterNames returns the adapter name (DeviceString of EnumDisplayDevices) for each GDI device name (DISPLAY1).
func adapterNames() map[string]string {
	out := map[string]string{}
	for i := uint32(0); i < 64; i++ {
		dd := displayDevice{Cb: uint32(unsafe.Sizeof(displayDevice{}))}
		if r, _, _ := pEnumDisplayDevicesW.Call(0, uintptr(i), uintptr(unsafe.Pointer(&dd)), 0); r == 0 {
			break
		}
		if dd.StateFlags&displayDeviceAttached == 0 {
			continue
		}
		dev := strings.TrimPrefix(syscall.UTF16ToString(dd.DeviceName[:]), `\\.\`)
		out[dev] = strings.TrimSpace(syscall.UTF16ToString(dd.DeviceString[:]))
	}
	return out
}

// settingsRefresh gets the integer refresh rate from EnumDisplaySettings (fallback when QueryDisplayConfig fails).
func settingsRefresh(device string) float64 {
	name, err := syscall.UTF16PtrFromString(`\\.\` + device)
	if err != nil {
		return 0
	}
	var dm [devmodeSize + 64]byte
	*(*uint16)(unsafe.Pointer(&dm[68])) = devmodeSize // dmSize (after dmDeviceName[32]: dmSpecVersion and dmDriverVersion, 2 bytes each)
	if r, _, _ := pEnumDisplaySettingsW.Call(uintptr(unsafe.Pointer(name)), uintptr(enumCurrentSettings), uintptr(unsafe.Pointer(&dm[0]))); r == 0 {
		return 0
	}
	hz := *(*uint32)(unsafe.Pointer(&dm[devmodeDisplayFreqOffs]))
	if hz <= 1 { // 0 / 1 mean the hardware default
		return 0
	}
	return float64(hz)
}

// maxRefreshCache caches the highest refresh rate each monitor supports at its current resolution (enumerating all
// modes is slow; keyed by maxRefreshKey).
var (
	maxRefreshMu    sync.Mutex
	maxRefreshCache = map[string]float64{}
)

// maxRefresh enumerates all display modes of the monitor and returns the highest refresh rate among those with the
// current resolution (integer Hz; 0 if unavailable; cache key: maxRefreshKey).
func maxRefresh(m geom.Monitor) float64 {
	device, w, h := m.Device, m.Bounds.W, m.Bounds.H
	key := maxRefreshKey(m)
	maxRefreshMu.Lock()
	defer maxRefreshMu.Unlock()
	if v, ok := maxRefreshCache[key]; ok {
		return v
	}
	name, err := syscall.UTF16PtrFromString(`\\.\` + device)
	if err != nil {
		return 0
	}
	best := 0.0
	for i := uint32(0); i < 4096; i++ {
		var dm [devmodeSize + 64]byte
		*(*uint16)(unsafe.Pointer(&dm[68])) = devmodeSize
		if r, _, _ := pEnumDisplaySettingsW.Call(uintptr(unsafe.Pointer(name)), uintptr(i), uintptr(unsafe.Pointer(&dm[0]))); r == 0 {
			break
		}
		pw := *(*uint32)(unsafe.Pointer(&dm[devmodePelsWidthOffs]))
		ph := *(*uint32)(unsafe.Pointer(&dm[devmodePelsWidthOffs+4]))
		hz := *(*uint32)(unsafe.Pointer(&dm[devmodeDisplayFreqOffs]))
		if int(pw) == w && int(ph) == h && float64(hz) > best {
			best = float64(hz)
		}
	}
	maxRefreshCache[key] = best
	return best
}

// fillDisplayInfo fills in refresh rate, adapter, output type and name of the monitors (merge rules:
// applyDisplayInfo).
func fillDisplayInfo(mons []geom.Monitor) {
	applyDisplayInfo(mons, queryDisplayConfig(), adapterNames(), settingsRefresh, maxRefresh)
}
