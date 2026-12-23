package config

import (
	"encoding/json"
	"runtime"
	"testing"

	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/geom"
)

func TestParseConfig(t *testing.T) {
	c, err := parseConfig([]byte("\xef\xbb\xbf{}"))
	if err != nil || c.Scale != 1.5 || c.Viewport != defaults().Viewport || c.RecordCapacity != 2 || c.CleanOrigins != nil || c.ChromePath != "" {
		t.Fatalf("an empty configuration should give the defaults: %+v %v", c, err)
	}
	chrome := `D:\chrome.exe`
	if runtime.GOOS == "darwin" {
		chrome = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	}
	quoted, _ := json.Marshal(chrome)
	c, err = parseConfig([]byte(`{"chromePath":` + string(quoted) + `,"scale":1,"viewport":{"width":1280,"height":720},"cleanOrigins":["http://localhost:3000"],"recordCapacity":3}`))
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
	if chromeproc.ChromePath != chrome || geom.DeviceScale != 1 || geom.ViewportW != 1280 || geom.ViewportH != 720 || len(cdpproxy.CleanOrigins) != 1 || Current.RecordCapacity != 3 {
		t.Errorf("not applied: %+v", Current)
	}
}

func TestCheckChromePath(t *testing.T) {
	for _, c := range []struct {
		goos, path string
		ok         bool
	}{
		{"windows", "", true},
		{"windows", `C:\Chrome\chrome.exe`, true},
		{"windows", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", false},
		{"darwin", "", true},
		{"darwin", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", true},
		{"darwin", "/Applications/Google Chrome.app", false},
		{"darwin", "Google Chrome", false},
		{"darwin", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge", false},
	} {
		if err := checkChromePath(c.path, c.goos); (err == nil) != c.ok {
			t.Errorf("%s %q: %v", c.goos, c.path, err)
		}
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
