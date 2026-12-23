package config

// Development instance: environment variables let a serve run next to the default serve in full isolation (separate control API, proxy port range,
// profile directories and run directory). Without these variables everything uses the default configuration. An invalid value is an error with
// no fallback to the default configuration, because the fallback would collide with the default instance.

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/osutil"
	"github.com/bugstan/wingrid/internal/winmgr"
)

const (
	envAPI     = "WINGRID_API"
	envPortMin = "WINGRID_PORT_MIN"
	envPrefix  = "WINGRID_USERDIR_PREFIX"
	envDir     = "WINGRID_DIR"
	envSlots   = "WINGRID_SLOTS"
)

// DevEnv is the configuration derived from the environment variables.
type DevEnv struct {
	Enabled  bool // one of WINGRID_API / WINGRID_PORT_MIN / WINGRID_DIR is set (then all four variables needed for isolation must be set)
	API      string
	PortMin  int
	Prefix   string
	Dir      string // empty: the default directory
	Slots    []winmgr.SlotSpec
	SlotsRaw string
}

// Dev is the configuration in effect (set by main at startup).
var Dev = DevEnv{API: api.DefaultAddr, PortMin: instance.DefaultPortMin, Prefix: instance.DefaultUserDirPrefix}

// loadDevEnv reads and validates the environment variables; defaultDir is the default run directory.
// The four variables needed for isolation (WINGRID_API, WINGRID_PORT_MIN, WINGRID_USERDIR_PREFIX, WINGRID_DIR) must either all be unset, or all
// be set and differ from the default configuration: with only some of them set, the rest would use the default configuration (such as the same
// state.json or the same port range) and conflict with the default instance.
func loadDevEnv(lookup func(string) (string, bool), defaultDir string) (DevEnv, error) {
	e := DevEnv{API: api.DefaultAddr, PortMin: instance.DefaultPortMin, Prefix: instance.DefaultUserDirPrefix}
	get := func(k string) (string, bool, error) {
		v, ok := lookup(k)
		if ok && strings.TrimSpace(v) == "" {
			return "", false, fmt.Errorf(i18n.T("environment variable %s is set to an empty value (leave it unset if it is not used)", "环境变量 %s 设成了空值（不用就不要设置）"), k)
		}
		return strings.TrimSpace(v), ok, nil
	}
	apiV, apiSet, err := get(envAPI)
	if err != nil {
		return e, err
	}
	portV, portSet, err := get(envPortMin)
	if err != nil {
		return e, err
	}
	prefixV, prefixSet, err := get(envPrefix)
	if err != nil {
		return e, err
	}
	dirV, dirSet, err := get(envDir)
	if err != nil {
		return e, err
	}
	slotsV, slotsSet, err := get(envSlots)
	if err != nil {
		return e, err
	}
	if slotsSet {
		if e.Slots, err = winmgr.ParseSlotRects(slotsV); err != nil {
			return e, fmt.Errorf(i18n.T("%s: %w", "%s：%w"), envSlots, err)
		}
		e.SlotsRaw = slotsV
	}
	e.Enabled = apiSet || portSet || dirSet
	if !e.Enabled && !prefixSet {
		return e, nil
	}
	if !(apiSet && portSet && prefixSet && dirSet) {
		return e, fmt.Errorf(i18n.T("a development instance needs %s, %s, %s and %s all set (with only some of them it would share the rest of the configuration with the default instance)", "开发实例须同时设置 %s、%s、%s、%s（只设一部分会与默认实例共用其余配置）"), envAPI, envPortMin, envPrefix, envDir)
	}
	e.Enabled = true
	if e.PortMin, err = strconv.Atoi(portV); err != nil {
		return e, fmt.Errorf(i18n.T("%s=%q is not an integer", "%s=%q 不是整数"), envPortMin, portV)
	}
	e.Prefix = prefixV
	if e.PortMin == instance.DefaultPortMin || e.Prefix == instance.DefaultUserDirPrefix {
		return e, fmt.Errorf(i18n.T("a development instance cannot use the default values for %s and %s (%d and %s)", "开发实例的 %s、%s 不能用默认值（%d、%s）"), envPortMin, envPrefix, instance.DefaultPortMin, instance.DefaultUserDirPrefix)
	}
	if err := instance.CheckRange(e.PortMin, e.Prefix); err != nil {
		return e, fmt.Errorf(i18n.T("%s / %s: %w", "%s / %s：%w"), envPortMin, envPrefix, err)
	}
	if err := checkAPIAddr(apiV, e.PortMin); err != nil {
		return e, fmt.Errorf(i18n.T("%s=%q: %w", "%s=%q：%w"), envAPI, apiV, err)
	}
	e.API = apiV
	if !winAbs(dirV) && !filepath.IsAbs(dirV) {
		return e, fmt.Errorf(i18n.T("%s=%q must be an absolute path (such as C:\\...)", "%s=%q 须为绝对路径（如 C:\\...）"), envDir, dirV)
	}
	if sameDir(dirV, defaultDir) {
		return e, fmt.Errorf(i18n.T("%s cannot be the default run directory %s", "%s 不能是默认运行目录 %s"), envDir, defaultDir)
	}
	e.Dir = dirV
	return e, nil
}

// checkAPIAddr validates the control API address of a development instance: IP + port, where the port is neither that of the default control API nor in the proxy port range of the default instance or of this one.
func checkAPIAddr(addr string, portMin int) error {
	_, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf(i18n.T("must be 127.0.0.1:port: %v", "应为 127.0.0.1:端口：%v"), err)
	}
	p, err := strconv.Atoi(ps)
	if err != nil || p < 1 || p > 65535 {
		return errors.New(i18n.T("invalid port", "端口不合法"))
	}
	if _, dp, _ := net.SplitHostPort(api.DefaultAddr); ps == dp {
		return fmt.Errorf(i18n.T("the port cannot be that of the default control API (%s)", "端口不能与默认控制接口（%s）相同"), api.DefaultAddr)
	}
	for _, base := range []int{instance.DefaultPortMin, portMin} {
		if p >= base && p < base+instance.MaxPorts {
			return fmt.Errorf(i18n.T("port %d is inside the proxy port range %d to %d", "端口 %d 落在代理端口段 %d～%d 内"), p, base, base+instance.MaxPorts-1)
		}
	}
	return nil
}

// winAbs reports whether p is an absolute Windows path (drive letter + separator, or UNC starting with \\).
func winAbs(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
		(p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z')
}

// sameDir compares directories by Windows rules (case-insensitive, / equals \, trailing separators ignored).
func sameDir(a, b string) bool {
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "/", `\`), `\`) }
	return strings.EqualFold(norm(a), norm(b))
}

// apply sets the configuration in the packages (called before run, before any goroutine starts; loadDevEnv has validated it).
func (e DevEnv) apply() {
	instance.SetRange(e.PortMin, e.Prefix)
	api.Addr = e.API
	winmgr.SlotRects = e.Slots
	Dev = e
}

// String is the line for the startup log (English only).
func (e DevEnv) String() string {
	s := ""
	if e.Enabled {
		s = fmt.Sprintf("development instance: control API %s, proxy ports %d to %d, profile directories %s[-N], run directory %s", e.API, e.PortMin, e.PortMin+instance.MaxPorts-1, e.Prefix, e.Dir)
	}
	if e.SlotsRaw != "" {
		if s != "" {
			s += ", "
		}
		s += "fixed slots " + e.SlotsRaw
	}
	return s
}

// Setup reads and applies the environment variables and the configuration file in the run directory; on an invalid value it returns an error (the caller reports it and exits).
func Setup() error {
	e, err := loadDevEnv(os.LookupEnv, defaultDir())
	if err != nil {
		return err
	}
	e.apply()
	return setupConfig()
}

// defaultDir is the default run directory: %LOCALAPPDATA%\wingrid, on macOS ~/Library/Application Support/wingrid (see Dir).
func defaultDir() string { return filepath.Join(osutil.DataDir(), "wingrid") }

// Dir is the run directory (configuration, state, logs, profiles): %LOCALAPPDATA%\wingrid by default, WINGRID_DIR for a development instance.
func Dir() string {
	if Dev.Dir != "" {
		return Dev.Dir
	}
	return defaultDir()
}
