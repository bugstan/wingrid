package config

import (
	"testing"

	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/geom"
)

func TestParseConfig(t *testing.T) {
	c, err := parseConfig([]byte("\xef\xbb\xbf{}"))
	if err != nil || c.Scale != 1.5 || c.Viewport != (Viewport{400, 800}) || c.RecordCapacity != 2 || c.CleanOrigins != nil || c.ChromePath != "" {
		t.Fatalf("an empty configuration should give the defaults: %+v %v", c, err)
	}
	c, err = parseConfig([]byte(`{"chromePath":"D:\\chrome.exe","scale":1,"viewport":{"width":1280,"height":720},"cleanOrigins":["http://localhost:3000"],"recordCapacity":3}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := defaults().apply(); err != nil {
			t.Error(err)
		}
	})
	if err := c.apply(); err != nil {
		t.Fatal(err)
	}
	if chromeproc.ChromePath != `D:\chrome.exe` || geom.DeviceScale != 1 || geom.ViewportW != 1280 || geom.ViewportH != 720 || len(cdpproxy.CleanOrigins) != 1 || Current.RecordCapacity != 3 {
		t.Errorf("not applied: %+v", Current)
	}
}

func TestParseConfigInvalid(t *testing.T) {
	for name, in := range map[string]string{
		"unknown field": `{"port":1}`, "extra content": `{} {}`, "capacity zero": `{"recordCapacity":0}`, "capacity too large": `{"recordCapacity":7}`,
		"origin with path": `{"cleanOrigins":["http://localhost:3000/"]}`, "origin without scheme": `{"cleanOrigins":["localhost:3000"]}`,
		"origin with wrong scheme": `{"cleanOrigins":["file:///C:/a"]}`,
		"not chrome.exe":           `{"chromePath":"C:\\msedge.exe"}`, "relative path": `{"chromePath":"chrome.exe"}`,
	} {
		if c, err := parseConfig([]byte(in)); err == nil {
			t.Errorf("%s should be an error: %+v", name, c)
		}
	}
	for name, in := range map[string]string{"scale zero": `{"scale":0}`, "scale below 1": `{"scale":0.75}`, "scale too large": `{"scale":5}`, "viewport too narrow": `{"viewport":{"width":150}}`, "viewport too short": `{"viewport":{"height":50}}`} {
		c, err := parseConfig([]byte(in))
		if err == nil {
			err = c.apply()
		}
		if err == nil {
			t.Errorf("%s should be an error", name)
		}
	}
}
