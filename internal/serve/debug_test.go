package serve

import (
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/config"
)

// The routes that simulate system events exist only in a development instance.
func TestDebugRoutesOnlyInDevelopment(t *testing.T) {
	saved := config.Dev
	t.Cleanup(func() { config.Dev = saved })
	for _, dev := range []bool{false, true} {
		config.Dev.Enabled = dev
		s := &server{api: api.NewServer()}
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
		for _, route := range []string{"/debug/sysevent", "/debug/tray"} {
			resp, err := http.Post("http://"+addr+route, "application/json", strings.NewReader(`{"unknown":1}`))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if want := map[bool]int{false: http.StatusNotFound, true: http.StatusBadRequest}[dev]; resp.StatusCode != want {
				t.Errorf("development instance %v: %s gives %d, want %d", dev, route, resp.StatusCode, want)
			}
		}
		s.api.Close()
	}
}

func TestTrayTip(t *testing.T) {
	saved := config.Dev
	t.Cleanup(func() { config.Dev = saved })
	config.Dev.Enabled = false
	if got := trayTip(); got != "wingrid" {
		t.Error(got)
	}
	config.Dev.Enabled = true
	if got := trayTip(); got != "wingrid development instance" {
		t.Error(got)
	}
}
