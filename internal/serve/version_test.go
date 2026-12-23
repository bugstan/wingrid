package serve

import (
	"net"
	"runtime/debug"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/state"
)

func TestVersionOf(t *testing.T) {
	for in, want := range map[string]string{"v0.1.0": "v0.1.0", "v0.1.1-0.20261224000000-0123456789ab+dirty": "v0.1.1-0.20261224000000-0123456789ab+dirty", "(devel)": "devel", "": "devel"} {
		if got := versionOf(&debug.BuildInfo{Main: debug.Module{Version: in}}); got != want {
			t.Errorf("%q gives %q, want %q", in, got, want)
		}
	}
	if got := versionOf(nil); got != "devel" {
		t.Errorf("no build information gives %q", got)
	}
}

func TestVersionRoute(t *testing.T) {
	store, err := state.Open(t.TempDir()+"/state.json", func(uint32, int64) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	s := &server{api: api.NewServer(), store: store, build: "b"}
	s.routes()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	if err := s.api.Listen(addr); err != nil {
		t.Fatal(err)
	}
	defer s.api.Close()
	saved := api.Addr
	defer func() { api.Addr = saved }()
	api.Addr = addr
	var got struct{ Version, Build string }
	if err := (api.Client{}).Call("/version", nil, &got, 5*time.Second); err != nil || got.Version != Version() || got.Build != "b" {
		t.Errorf("%+v %v", got, err)
	}
}
