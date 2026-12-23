//go:build !windows && !(darwin && cgo)

// Package osutil has the system functions used by the command line and serve: data directory, starting a detached
// process, redirecting standard error, opening a file, a rotating log file.
package osutil

import (
	"errors"
	"os"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Supported reports whether this system can run serve.
const Supported = false

// DataDir is the local data directory of the user.
func DataDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return os.TempDir()
	}
	return d
}

// ChineseUI reports whether the user's locale is Chinese.
func ChineseUI() bool {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return i18n.IsChinese(v)
		}
	}
	return false
}

// SetStderr makes this process write its standard error to f.
func SetStderr(f *os.File) { os.Stderr = f }

// Open opens a file or directory with its associated program.
func Open(path string) {}

// SpawnDetached starts a process detached from this one without waiting for it to end.
func SpawnDetached(app string, argv []string) error {
	return errors.New(i18n.T("not supported on this system", "不支持这个系统"))
}
