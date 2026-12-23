// Package osutil has the system functions used by the command line and serve: data directory, starting a detached
// process, redirecting standard error, opening a file, a rotating log file.
package osutil

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Supported reports whether this system can run serve.
const Supported = true

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	shell32        = syscall.NewLazyDLL("shell32.dll")
	pSetStdHandle  = kernel32.NewProc("SetStdHandle")
	pShellExecuteW = shell32.NewProc("ShellExecuteW")
	pUILanguage    = kernel32.NewProc("GetUserDefaultUILanguage")
)

// DataDir is the local data directory of the user (%LOCALAPPDATA%).
func DataDir() string {
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		return v
	}
	return filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
}

// ChineseUI reports whether the display language of Windows is Chinese.
func ChineseUI() bool {
	const langChinese = 0x04 // primary language of the LANGID
	id, _, _ := pUILanguage.Call()
	return id&0x3FF == langChinese
}

// SetStderr makes this process write its standard error (where the Go runtime writes panic stacks) to f.
func SetStderr(f *os.File) {
	const stdErrorHandle = ^uintptr(11) // STD_ERROR_HANDLE = -12
	pSetStdHandle.Call(stdErrorHandle, f.Fd())
	os.Stderr = f
}

// Open opens a file or directory with Explorer or its associated program.
func Open(path string) {
	verb, _ := syscall.UTF16PtrFromString("open")
	p, _ := syscall.UTF16PtrFromString(path)
	pShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(p)), 0, 0, 1)
}

// SpawnDetached starts a process without a console, in a new process group and without inherited handles, in the
// temporary directory; it does not wait for it to end.
func SpawnDetached(app string, argv []string) error {
	cmdline := ""
	for i, a := range argv {
		if i > 0 {
			cmdline += " "
		}
		cmdline += syscall.EscapeArg(a)
	}
	cl, err := syscall.UTF16PtrFromString(cmdline)
	if err != nil {
		return err
	}
	ap, err := syscall.UTF16PtrFromString(app)
	if err != nil {
		return err
	}
	cwd, err := syscall.UTF16PtrFromString(os.TempDir())
	if err != nil {
		return err
	}
	si := &syscall.StartupInfo{}
	si.Cb = uint32(unsafe.Sizeof(*si))
	var pi syscall.ProcessInformation
	const createNewProcessGroup, detachedProcess = 0x00000200, 0x00000008
	if err := syscall.CreateProcess(ap, cl, nil, nil, false, createNewProcessGroup|detachedProcess, nil, cwd, si, &pi); err != nil {
		return err
	}
	syscall.CloseHandle(pi.Thread)
	syscall.CloseHandle(pi.Process)
	return nil
}
