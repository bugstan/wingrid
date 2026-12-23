//go:build cgo

package osutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/mac"
)

// Supported reports whether this system can run serve.
const Supported = true

// DataDir is the local data directory of the user (~/Library/Application Support).
func DataDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return os.TempDir()
	}
	return filepath.Join(home, "Library", "Application Support")
}

// ChineseUI reports whether the first preferred language of the user is Chinese.
func ChineseUI() bool { return i18n.IsChinese(mac.Language()) }

// SetStderr makes this process write its standard error (where the Go runtime writes panic stacks) to f.
func SetStderr(f *os.File) {
	_ = syscall.Dup2(int(f.Fd()), 2)
	os.Stderr = f
}

// Open opens a file or directory with its associated program.
func Open(path string) { _ = exec.Command("/usr/bin/open", path).Start() }

// SpawnDetached starts a process in a new session, without standard streams, in the temporary directory; it does not wait for it to end.
func SpawnDetached(app string, argv []string) error {
	cmd := exec.Command(app)
	cmd.Args, cmd.Dir = argv, os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// RunMain runs f, which must be called from func main. The system needs the main thread for its run loop, so f runs on another goroutine.
func RunMain(f func() error) error { return mac.RunLoop(f) }
