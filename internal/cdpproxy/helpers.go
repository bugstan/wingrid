package cdpproxy

// What serve does to Chrome through its own session when it starts an instance: the GPU check and the startup cleanup.

import (
	"errors"
	"regexp"
	"strings"

	"github.com/bugstan/wingrid/internal/i18n"
)

// CleanOrigins are the origins whose site storage (CleanTypes) is cleared when an instance starts, such as http://localhost:3000 (from the
// configuration; empty by default, nothing is cleared). Data of other sites, caches and Service Workers are always kept.
var CleanOrigins []string

// CleanTypes are the storage types to clear (sessionStorage goes away when its tab is closed).
const CleanTypes = "cookies,local_storage,indexeddb"

// GPUInfo is the gpu part of SystemInfo.getInfo.
type GPUInfo struct {
	FeatureStatus map[string]string `json:"featureStatus"`
	Devices       []struct {
		VendorString string `json:"vendorString"`
		DeviceString string `json:"deviceString"`
	} `json:"devices"`
}

var softwareDevice = regexp.MustCompile(`(?i)swiftshader|basic render|llvmpipe`)

// GPUVerdict decides whether the GPU is in use: WebGL, rasterization and GPU compositing must be enabled* without "software", and the main device
// must not be a software renderer such as SwiftShader. It returns whether the check passed, the name of the main device and why it failed.
func GPUVerdict(g GPUInfo) (bool, string, string) {
	var bad []string
	for _, k := range []string{"webgl", "webgl2", "rasterization", "gpu_compositing"} {
		v, ok := g.FeatureStatus[k]
		if !ok {
			continue
		}
		if !strings.HasPrefix(v, "enabled") || strings.Contains(v, "software") {
			bad = append(bad, k+": "+v)
		}
	}
	dev := ""
	if len(g.Devices) > 0 {
		dev = strings.TrimSpace(g.Devices[0].VendorString + " " + g.Devices[0].DeviceString)
		if softwareDevice.MatchString(dev) {
			bad = append(bad, "device: "+dev)
		}
	}
	return len(bad) == 0, dev, strings.Join(bad, "; ")
}

// GPUCheck checks the GPU with SystemInfo.getInfo and returns whether it passed, the name of the main device and why it failed.
func GPUCheck(s Session) (bool, string, string, error) {
	var info struct {
		GPU GPUInfo `json:"gpu"`
	}
	if err := s.Call("SystemInfo.getInfo", map[string]any{}, &info); err != nil {
		return false, "", "", err
	}
	ok, dev, detail := GPUVerdict(info.GPU)
	return ok, dev, detail, nil
}

// CleanInstance keeps a single about:blank tab and clears the storage of CleanOrigins. It returns the number of tabs closed.
// Without an about:blank page it navigates the first page (the initial page of the app window) there instead of opening a tab (a new tab in an
// app window opens a separate normal window). It fails if there is no page at all (measured: Target.getTargets already lists the initial page
// when the window appears). With clearStorage false (--keep-state) it only does that navigation: no tab is closed and no storage is cleared.
// Storage.clearDataForOrigin fails with Internal error on a browser-level session, so it runs in a session attached to the kept page
// (s must implement SessionCaller).
func CleanInstance(s Session, clearStorage bool) (int, error) {
	sc, ok := s.(SessionCaller)
	if !ok {
		return 0, errors.New(i18n.T("session does not support calls into child sessions", "会话不支持子会话调用"))
	}
	var r struct {
		TargetInfos []TargetInfo `json:"targetInfos"`
	}
	if err := s.Call("Target.getTargets", nil, &r); err != nil {
		return 0, err
	}
	keep, navigate := "", false
	for _, t := range r.TargetInfos {
		if t.Type == "page" && t.URL == "about:blank" {
			keep = t.TargetID
			break
		}
	}
	if keep == "" {
		for _, t := range r.TargetInfos {
			if t.Type == "page" {
				keep, navigate = t.TargetID, true
				break
			}
		}
	}
	if keep == "" {
		return 0, errors.New(i18n.T("instance has no page", "实例没有页面"))
	}
	var a struct {
		SessionID string `json:"sessionId"`
	}
	if err := s.Call("Target.attachToTarget", map[string]any{"targetId": keep, "flatten": true}, &a); err != nil {
		return 0, err
	}
	defer s.Call("Target.detachFromTarget", map[string]any{"sessionId": a.SessionID}, nil)
	if navigate {
		if err := sc.CallIn(a.SessionID, "Page.navigate", map[string]any{"url": "about:blank"}, nil); err != nil {
			return 0, err
		}
	}
	if !clearStorage {
		return 0, nil
	}
	closed := 0
	for _, t := range r.TargetInfos {
		if t.Type == "page" && t.TargetID != keep {
			if s.Call("Target.closeTarget", map[string]any{"targetId": t.TargetID}, nil) == nil {
				closed++
			}
		}
	}
	for _, o := range CleanOrigins {
		if err := sc.CallIn(a.SessionID, "Storage.clearDataForOrigin", map[string]any{"origin": o, "storageTypes": CleanTypes}, nil); err != nil {
			return closed, err
		}
	}
	return closed, nil
}
