package cdpproxy

import (
	"encoding/json"
	"strings"
	"testing"
)

func gpu(js string) GPUInfo {
	var g GPUInfo
	json.Unmarshal([]byte(js), &g)
	return g
}

func TestGPUVerdict(t *testing.T) {
	ok, dev, _ := GPUVerdict(gpu(`{"featureStatus":{"webgl":"enabled","rasterization":"enabled","gpu_compositing":"enabled"},"devices":[{"vendorString":"","deviceString":"NVIDIA GeForce RTX 5070 Laptop GPU"}]}`))
	if !ok || dev != "NVIDIA GeForce RTX 5070 Laptop GPU" {
		t.Error(ok, dev)
	}
	ok, _, detail := GPUVerdict(gpu(`{"featureStatus":{"webgl":"unavailable_software","rasterization":"disabled_software","gpu_compositing":"enabled"},"devices":[{"deviceString":"NVIDIA"}]}`))
	if ok || !strings.Contains(detail, "webgl: unavailable_software") || !strings.Contains(detail, "rasterization: disabled_software") {
		t.Error(detail)
	}
	ok, _, detail = GPUVerdict(gpu(`{"featureStatus":{"webgl":"enabled"},"devices":[{"vendorString":"Google Inc.","deviceString":"ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device))"}]}`))
	if ok || !strings.Contains(detail, "SwiftShader") {
		t.Error(detail)
	}
}

func TestCleanInstanceAndVersion(t *testing.T) {
	tp := startTest(t)
	f := tp.f
	f.mu.Lock()
	f.targets = append(f.targets, TargetInfo{TargetID: "T2", Type: "page", URL: "http://localhost:3000/x/"},
		TargetInfo{TargetID: "T3", Type: "page", URL: "https://other/"})
	f.mu.Unlock()
	CleanOrigins = []string{"http://localhost:3000", "http://localhost:3001"}
	t.Cleanup(func() { CleanOrigins = nil })
	s := tp.Session()
	closed, err := CleanInstance(s, true)
	if err != nil || closed != 2 {
		t.Fatalf("CleanInstance: %d %v", closed, err)
	}
	f.mu.Lock()
	var clears, closes []fakeMsg
	attached := ""
	for _, m := range f.got {
		switch m.Method {
		case "Storage.clearDataForOrigin":
			clears = append(clears, m)
		case "Target.closeTarget":
			closes = append(closes, m)
		case "Target.attachToTarget":
			attached = string(m.Params)
		}
	}
	f.mu.Unlock()
	if len(closes) != 2 || strings.Contains(closes[0].raw, `"T1"`) || !strings.Contains(attached, `"T1"`) {
		t.Errorf("should keep about:blank (T1) and close the other pages: %v %s", closes, attached)
	}
	if len(clears) != 2 || clears[0].SessionID == "" || !strings.Contains(string(clears[0].Params), `"storageTypes":"cookies,local_storage,indexeddb"`) {
		t.Errorf("should clear the 2 configured sites in the page session: %d %v", len(clears), clears)
	}
	if !strings.Contains(strings.Join(f.methods(), ","), "Target.detachFromTarget") {
		t.Error("should detach the page session after the cleanup")
	}

	// Without about:blank: navigate the first page (the initial page of the app window) to about:blank instead of opening a tab
	f.mu.Lock()
	f.targets = []TargetInfo{{TargetID: "A", Type: "page", URL: "data:text/html,"}, {TargetID: "P", Type: "page", URL: "https://x/"}}
	f.got = nil
	f.mu.Unlock()
	if closed, err := CleanInstance(s, true); err != nil || closed != 1 {
		t.Errorf("without a blank page: %d %v", closed, err)
	}
	if m := f.last("Page.navigate"); m.SessionID == "" || !strings.Contains(string(m.Params), `"url":"about:blank"`) {
		t.Errorf("should navigate to about:blank in the session of the initial page: %s", m.raw)
	}
	if m := f.last("Target.attachToTarget"); !strings.Contains(string(m.Params), `"A"`) {
		t.Errorf("should keep the first page A: %s", m.raw)
	}
	if strings.Contains(strings.Join(f.methods(), ","), "Target.createTarget") {
		t.Error("must not open a tab when there is a page")
	}

	// --keep-state: only navigate, close no tab and clear no storage
	f.mu.Lock()
	f.got = nil
	f.mu.Unlock()
	if closed, err := CleanInstance(s, false); err != nil || closed != 0 {
		t.Errorf("keep-state: %d %v", closed, err)
	}
	if ms := strings.Join(f.methods(), ","); !strings.Contains(ms, "Page.navigate") || strings.Contains(ms, "Target.closeTarget") || strings.Contains(ms, "Storage.clearDataForOrigin") {
		t.Errorf("keep-state should only navigate: %s", ms)
	}

	// Navigation fails: return the error, close no tab and clear no storage
	f.mu.Lock()
	f.navErr, f.got = true, nil
	f.mu.Unlock()
	for _, clear := range []bool{true, false} {
		if _, err := CleanInstance(s, clear); err == nil || !strings.Contains(err.Error(), "Cannot navigate") {
			t.Errorf("a failed navigation should return an error (clearStorage=%v): %v", clear, err)
		}
	}
	if ms := strings.Join(f.methods(), ","); strings.Contains(ms, "Target.closeTarget") || strings.Contains(ms, "Storage.clearDataForOrigin") {
		t.Errorf("must not continue the cleanup after a failed navigation: %s", ms)
	}
	f.mu.Lock()
	f.navErr = false
	f.mu.Unlock()

	// No page at all: fail without opening a tab
	f.mu.Lock()
	f.targets = []TargetInfo{{TargetID: "S", Type: "service_worker", URL: "https://x/sw.js"}}
	f.got = nil
	f.mu.Unlock()
	if _, err := CleanInstance(s, true); err == nil || !strings.Contains(err.Error(), "instance has no page") {
		t.Errorf("should fail without a page: %v", err)
	}
	if ms := strings.Join(f.methods(), ","); strings.Contains(ms, "Target.createTarget") || strings.Contains(ms, "Target.attachToTarget") {
		t.Errorf("must not open or attach anything without a page: %s", ms)
	}

	type plain struct{ Session }
	if _, err := CleanInstance(plain{s}, true); err == nil {
		t.Error("a Session without calls into child sessions should fail")
	}
}
