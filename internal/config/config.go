// Package config has the settings of a wingrid process: config.json (this file) and the development instance selected by environment
// variables (devenv.go). Setup applies them to the packages that use them.
package config

// Configuration file: config.json in the run directory (default: %LOCALAPPDATA%\wingrid\config.json, on macOS ~/Library/Application Support/wingrid/config.json). It may be missing; missing fields get defaults.
// It is read on every wingrid run; serve only picks up changes after a restart. Invalid content is an error, with no fallback to defaults.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

const maxRecordCapacity = 6

// Config is the content of config.json.
type Config struct {
	// ChromePath is the full path of chrome.exe (on macOS of the executable inside the app); empty means it is searched for.
	ChromePath string `json:"chromePath"`
	// Scale is the device scale forced on instances.
	Scale float64 `json:"scale"`
	// Viewport is the page viewport (CSS pixels) every slot must be able to hold; it determines how many slots each monitor gets.
	Viewport Viewport `json:"viewport"`
	// CleanOrigins lists the origins (such as http://localhost:3000) whose site storage (cookies, localStorage, IndexedDB) is cleared when an instance starts.
	CleanOrigins []string `json:"cleanOrigins"`
	// RecordCapacity is the number of simultaneous recordings the rec lock allows.
	RecordCapacity int `json:"recordCapacity"`
}

// Viewport is a page size in CSS pixels.
type Viewport struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

func defaults() Config {
	c := Config{Scale: geom.DefaultDeviceScale, Viewport: Viewport{geom.DefaultViewportW, geom.DefaultViewportH}, RecordCapacity: 2}
	if runtime.GOOS == "darwin" {
		c.Viewport.Height = geom.MacViewportH
	}
	return c
}

// Current is the configuration in effect (set by main at startup).
var Current = defaults()

// parseConfig parses and validates the configuration; unknown fields, extra content and out-of-range values are errors.
func parseConfig(b []byte) (Config, error) {
	c := defaults()
	d := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))) // Notepad and others may write a BOM
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	if _, err := d.Token(); err != io.EOF {
		return c, errors.New(i18n.T("unexpected content after the JSON value", "JSON 之后还有内容"))
	}
	if err := checkChromePath(c.ChromePath, runtime.GOOS); err != nil {
		return c, err
	}
	if c.RecordCapacity < 1 || c.RecordCapacity > maxRecordCapacity {
		return c, fmt.Errorf(i18n.T("recordCapacity must be 1 to %d", "recordCapacity 须为 1～%d"), maxRecordCapacity)
	}
	for _, o := range c.CleanOrigins {
		u, err := url.Parse(o)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || o != u.Scheme+"://"+u.Host {
			return c, fmt.Errorf(i18n.T("%q in cleanOrigins must be http(s)://host[:port] without a path", "cleanOrigins 里的 %q 须为 http(s)://主机[:端口]，不带路径"), o)
		}
	}
	return c, nil
}

// checkChromePath validates chromePath. serve recognizes instances by the process name (chrome.exe, "Google Chrome..." on macOS); one started
// from another file name would not be recognized.
func checkChromePath(path, goos string) error {
	if path == "" {
		return nil
	}
	if goos == "darwin" {
		if !strings.HasPrefix(path, "/") || !strings.HasPrefix(path[strings.LastIndex(path, "/")+1:], "Google Chrome") || strings.HasSuffix(path, ".app") {
			return fmt.Errorf(i18n.T("chromePath %q must be the full path of the executable, such as /Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "chromePath %q 须为可执行文件的完整路径，如 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome"), path)
		}
		return nil
	}
	p := strings.ReplaceAll(path, "/", "\\")
	if !winAbs(p) || !strings.EqualFold(p[strings.LastIndex(p, "\\")+1:], "chrome.exe") {
		return fmt.Errorf(i18n.T("chromePath %q must be the full path of chrome.exe", "chromePath %q 须为 chrome.exe 的完整路径"), path)
	}
	return nil
}

// apply sets the configuration in the packages (called before run, before any goroutine starts).
func (c Config) apply() error {
	if err := geom.SetView(c.Scale, c.Viewport.Width, c.Viewport.Height); err != nil {
		return err
	}
	chromeproc.ChromePath = c.ChromePath
	cdpproxy.CleanOrigins = c.CleanOrigins
	Current = c
	return nil
}

// setupConfig reads config.json in the run directory and applies it, or the defaults if the file does not exist.
func setupConfig() error {
	path := filepath.Join(Dir(), "config.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return defaults().apply()
	}
	if err != nil {
		return err
	}
	c, err := parseConfig(b)
	if err == nil {
		err = c.apply()
	}
	if err != nil {
		return fmt.Errorf(i18n.T("config file %s: %w", "配置文件 %s：%w"), path, err)
	}
	return nil
}
