package serve

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/lease"
)

// Upper limit of the group size: validNeed checks against instance.MaxPorts, which matches maxGroupSize in the shared examples.
func TestGroupSizeLimitConsistent(t *testing.T) {
	if _, err := validNeed("g", instance.MaxPorts, 0); err != nil {
		t.Fatalf("group size %d should pass: %v", instance.MaxPorts, err)
	}
	if _, err := validNeed("g", instance.MaxPorts+1, 0); err == nil {
		t.Fatalf("group size %d should be rejected", instance.MaxPorts+1)
	}
}

// The contract constants match the constants in testdata/http-contract.json.
func TestFixtureConstants(t *testing.T) {
	b, err := os.ReadFile("../../testdata/http-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct{ Constants map[string]int64 }
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	ms := func(d time.Duration) int64 { return d.Milliseconds() }
	sec := func(d time.Duration) int64 { return int64(d / time.Second) }
	for k, got := range map[string]int64{
		"leaseTtlMs":            ms(lease.TTL),
		"startWaitDefaultSec":   sec(startWaitDefault),
		"lockWaitDefaultSec":    sec(lockWaitDefault),
		"waitMaxSec":            waitMaxSec,
		"stopTimeoutDefaultSec": sec(lease.DefaultTimeout),
		"maxGroupSize":          instance.MaxPorts,
		"groupNameMaxBytes":     groupNameMaxBytes,
		"groupTombMs":           ms(allocTombKeep),
		"receiptKeepMs":         ms(lease.ReceiptKeep),
		"closeRetryFirstMs":     ms(lease.RetryFirst),
		"closeRetryMaxMs":       ms(lease.RetryMax),
	} {
		if want, ok := fx.Constants[k]; !ok || want != got {
			t.Errorf("%s: example %d (present: %v), implementation %d", k, want, ok, got)
		}
	}
}

// Value ranges of requests: anything out of range is a 400.
func TestRequestRanges(t *testing.T) {
	bad := func(err error) bool {
		se, ok := err.(*api.StatusError)
		return ok && se.Code == 400 && se.Kind == api.CodeBadRequest
	}
	for name, r := range map[string]api.StartReq{
		"negative waitSec":             {WaitSec: -1},
		"waitSec above the limit":      {WaitSec: waitMaxSec + 1},
		"slot with group":              {Slot: 1, Group: "g", GroupSize: 1},
		"slot with lease":              {Slot: 1, Owner: "a", Lease: &api.LeaseReq{}},
		"lease without owner":          {Lease: &api.LeaseReq{IdleCleanup: true}},
		"groupSize without group":      {GroupSize: 2},
		"negative groupSize":           {GroupSize: -1},
		"groupSize above the limit":    {Group: "g", GroupSize: instance.MaxPorts + 1},
		"group without size":           {Group: "g"},
		"group too long":               {Group: string(make([]byte, groupNameMaxBytes+1)), GroupSize: 1},
		"minRefreshHz above the limit": {MinRefreshHz: 1001},
	} {
		if _, _, err := validStart(r); !bad(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if w, n, err := validStart(api.StartReq{Owner: "a", Lease: &api.LeaseReq{IdleCleanup: true}}); err != nil || w != startWaitDefault || n.N != 1 {
		t.Errorf("defaults: %v %v %v", w, n, err)
	}
	for name, r := range map[string]api.LockReq{
		"rec units above the capacity":      {Name: "rec", Units: 3},
		"exclusive lock with units above 1": {Name: "site-65", Units: 2},
		"negative units":                    {Name: "rec", Units: -1},
		"waitSec above the limit":           {Name: "rec", WaitSec: waitMaxSec + 1},
		"invalid lock name":                 {Name: "Foo bar"},
	} {
		if _, _, _, err := validLock(r, 2); !bad(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if name, c, w, err := validLock(api.LockReq{Name: "rec"}, 2); err != nil || name != "rec" || c != 2 || w != lockWaitDefault {
		t.Errorf("rec defaults: %s %d %v %v", name, c, w, err)
	}
	if _, c, _, err := validLock(api.LockReq{Name: "site-65", Units: 1}, 2); err != nil || c != 1 {
		t.Errorf("the capacity of a custom lock is 1: %d %v", c, err)
	}
	if _, err := stopTimeout(61, lease.DefaultTimeout); !bad(err) {
		t.Errorf("timeoutSec above the limit: %v", err)
	}
	if d, err := stopTimeout(0, lease.DefaultTimeout); err != nil || d != 10*time.Second {
		t.Errorf("timeoutSec should default to 10 seconds: %v %v", d, err)
	}
}

// Static check: every snapshot of serve drops invalid open records of the primary monitor (PrunePrimaryOpen) and then moves the instances off the primary monitor as yield does
// (evacuateAfterPrune); before yielding / reclaiming, setYield verifies that the monitor identity was read this time (yieldIdentityError), so that a temporary fallback key is never recorded.
func TestPrimaryOpenPruneEvacuates(t *testing.T) {
	calls := func(file, fn string) map[string]bool {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == fn && fd.Body != nil {
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					if c, ok := n.(*ast.CallExpr); ok {
						out[calleeName(c.Fun)] = true
					}
					return true
				})
			}
		}
		if len(out) == 0 {
			t.Fatalf("%s: %s not found", file, fn)
		}
		return out
	}
	if c := calls("serve.go", "snapshot"); !c["PrunePrimaryOpen"] || !c["evacuateAfterPrune"] {
		t.Error("after dropping the open record of the primary monitor, snapshot should call evacuateAfterPrune to move the instances off it")
	}
	if c := calls("relayout.go", "evacuateAfterPrune"); !c["evacuateYielded"] {
		t.Error("evacuateAfterPrune should use the same move as yield (evacuateYielded)")
	}
	if c := calls("yield.go", "setYield"); !c["yieldIdentityError"] || !c["evacuateYielded"] {
		t.Error("setYield should verify before yielding / reclaiming that the monitor identity was read (yieldIdentityError), and move with evacuateYielded")
	}
}
