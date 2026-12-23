package serve

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/lease"
)

// The guard passes the identity through the context: on success it holds the verified PID and creation time and the request body is not rewritten; 403 if the
// token does not match; 410 without a managed instance. A request without a port is not checked and does not call BeginUse; only the header token goes
// into the context (used by /renew and /stop{leaseId}).
func TestGuardPassesIdentityInContext(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	p, err := cdpproxy.Start(cdpproxy.Options{Listen: "127.0.0.1:0", Token: "owned", Up: cdpproxy.PipeUpstream(a)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	live := &liveInst{port: 9533, pid: 1, created: 2, link: &proxyLink{p: p}}
	s := &server{live: map[int]*liveInst{9533: live}}
	ctx, finish, err := s.guardInstance(context.Background(), "/stop", []byte(`{"port":9533}`), "owned")
	if err != nil {
		t.Fatal(err)
	}
	if id := identOf(ctx); id == nil || id.pid != 1 || id.created != 2 || id.token != "owned" || id.live != live {
		t.Fatalf("the context should hold the verified identity: %+v", id)
	}
	if !p.Activity().Busy {
		t.Fatal("passing the guard should count one activity (BeginUse)")
	}
	finish()
	for _, tc := range []struct {
		body, token string
		status      int
		code        string
	}{
		{`{"port":9533}`, "other", 403, api.CodeForbidden},
		{`{"port":9533}`, "", 403, api.CodeForbidden},
		{`{"port":9534}`, "owned", 410, api.CodeInstanceGone},
		{`{"port":"9533"}`, "owned", 400, api.CodeBadRequest},
		{`{"port":9534,"leaseId":"lease-x"}`, "owned", 400, api.CodeBadRequest},
	} {
		_, _, err := s.guardInstance(context.Background(), "/keep", []byte(tc.body), tc.token)
		var se *api.StatusError
		if !errors.As(err, &se) || se.Code != tc.status || se.Kind != tc.code {
			t.Errorf("%s %q: %v", tc.body, tc.token, err)
		}
	}
	ctx, finish, err = s.guardInstance(context.Background(), "/renew", []byte(`{"leaseId":"lease-x"}`), "owned")
	if err != nil || finish != nil || identOf(ctx) != nil || tokenOf(ctx) != "owned" {
		t.Fatalf("without a port: %v %v", identOf(ctx), err)
	}
	if p.Activity().Busy {
		t.Fatal("a request without a port does not call BeginUse")
	}
	// Callers cannot fill in identity fields themselves in requests by port (PortReq has no leasePID and similar fields any more)
	var r api.PortReq
	if err := api.Decode([]byte(`{"port":9533,"leasePID":1,"leaseCreated":2,"leaseToken":"x"}`), &r); err == nil {
		t.Fatal("PortReq should not accept lease* fields any more")
	}
}

// exactLive: a replaced instance, a changed token or a lease that is no longer active all return 410.
func TestExactLive(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	p, err := cdpproxy.Start(cdpproxy.Options{Listen: "127.0.0.1:0", Token: "owned", Up: cdpproxy.PipeUpstream(a)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	block := make(chan struct{})
	defer close(block)
	tb := lease.New(lease.Config{Close: func(lease.Ident, string, time.Duration) (string, error) { <-block; return "none", nil }})
	g := tb.Grant(9533, 1, 2, "owned")
	live := &liveInst{port: 9533, pid: 1, created: 2, link: &proxyLink{p: p}, leaseID: g.ID}
	s := &server{live: map[int]*liveInst{9533: live}, leases: tb}
	id := &instIdent{port: 9533, pid: 1, created: 2, token: "owned", live: live}
	if err := s.exactLive(id); err != nil {
		t.Fatal(err)
	}
	tb.Close(g.ID, "test", time.Second)
	var se *api.StatusError
	if err := s.exactLive(id); !errors.As(err, &se) || se.Code != 410 || se.Kind != api.CodeLeaseGone {
		t.Fatalf("a closing lease should return 410 lease_gone: %v", err)
	}
	s.live[9533] = &liveInst{port: 9533, pid: 1, created: 3, link: &proxyLink{p: p}}
	if err := s.exactLive(id); !errors.As(err, &se) || se.Kind != api.CodeInstanceGone {
		t.Fatalf("another instance on the port should return 410 instance_gone: %v", err)
	}
}

// funcBody returns the body of function fn in file.
func funcBody(t *testing.T, file, fn string) *ast.BlockStmt {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == fn && fd.Body != nil {
			return fd.Body
		}
	}
	t.Fatalf("%s has no function %s", file, fn)
	return nil
}

func callsIn(n ast.Node, name string) bool {
	found := false
	ast.Inspect(n, func(x ast.Node) bool {
		if c, ok := x.(*ast.CallExpr); ok && calleeName(c.Fun) == name {
			found = true
		}
		return !found
	})
	return found
}

// Static check: /start, /lock, /renew and /stop are registered with HandleContext (blocking requests are canceled when the caller disconnects; the identity comes
// through the context); lockRoute defers LeaveQueue before its wait loop (failed check, cancel, timeout, serve quitting and units mismatch all leave the queue).
func TestRoutesUseRequestContext(t *testing.T) {
	routes := map[string]bool{}
	ast.Inspect(funcBody(t, "routes.go", "routes"), func(x ast.Node) bool {
		c, ok := x.(*ast.CallExpr)
		if !ok || len(c.Args) == 0 || calleeName(c.Fun) != "hc" && calleeName(c.Fun) != "HandleContext" {
			return true
		}
		if lit, ok := c.Args[0].(*ast.BasicLit); ok {
			routes[lit.Value] = true
		}
		return true
	})
	for _, r := range []string{`"/start"`, `"/lock"`, `"/unlock"`, `"/renew"`, `"/stop"`, `"/keep"`, `"/env"`} {
		if !routes[r] {
			t.Errorf("%s should be registered with HandleContext: %v", r, routes)
		}
	}
	body := funcBody(t, "lock.go", "lockRoute")
	deferAt, loopAt := -1, -1
	for i, st := range body.List {
		switch x := st.(type) {
		case *ast.DeferStmt:
			if deferAt < 0 && callsIn(x, "LeaveQueue") {
				deferAt = i
			}
		case *ast.ForStmt:
			if loopAt < 0 {
				loopAt = i
			}
		}
	}
	if deferAt < 0 || loopAt < 0 || deferAt > loopAt {
		t.Errorf("lockRoute should defer LeaveQueue before the wait loop: defer at %d, loop at %d", deferAt, loopAt)
	}
	if !callsIn(body, "exactLive") {
		t.Error("lockRoute should check exactLive in every round")
	}
}
