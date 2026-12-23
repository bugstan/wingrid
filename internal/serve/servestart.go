package serve

// Platform-independent readiness logic for launching serve: failure reasons that serve wrote to serve.log, reported by Start.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/osutil"
)

// serveStartFailMark is the marker inside a serve.log line that Run writes when serve fails to start ("<time> [PID] serve failed to start: <reason>").
const serveStartFailMark = "serve failed to start: "

// serveLogTime is the time format at the start of each serve.log line (see logLine).
const serveLogTime = "2006-01-02 15:04:05.000"

// serveStartFailure finds the reason of a failed start written to serve.log after since (the last one).
func serveStartFailure(logText string, since time.Time) (string, bool) {
	why, found := "", false
	for _, line := range strings.Split(logText, "\n") {
		if len(line) < len(serveLogTime) {
			continue
		}
		t, err := time.ParseInLocation(serveLogTime, line[:len(serveLogTime)], time.Local)
		if err != nil || t.Before(since) {
			continue
		}
		if _, rest, ok := strings.Cut(line[len(serveLogTime):], serveStartFailMark); ok {
			why, found = strings.TrimSpace(rest), true
		}
	}
	return why, found
}

// serveNotReadyError is the error when serve is not ready within 10 seconds. It includes the last line of serve.log and serve-crash.log, which often hold the reason (crash stack, failed start).
func serveNotReadyError(logPath, logText, crashText string) error {
	msg := fmt.Sprintf(i18n.T("serve was not ready within 10 seconds (see %s)", "serve 10 秒内没有就绪（看 %s）"), logPath)
	if l := lastLine(logText); l != "" {
		msg += i18n.T("; last line of serve.log: ", "；serve.log 最后一行：") + l
	}
	if l := lastLine(crashText); l != "" {
		msg += i18n.T("; last line of serve-crash.log: ", "；serve-crash.log 最后一行：") + l
	}
	return fmt.Errorf("%s", msg)
}

// lastLine returns the last non-empty line.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// logLine is one line of serve.log: "<time> [PID] <text>". The PID tells the lines apart when two serve processes are launched at the same time
// (the one that loses the race for the port also logs before it listens).
func logLine(t time.Time, pid int, msg string) string {
	return fmt.Sprintf("%s [%d] %s\n", t.Format(serveLogTime), pid, msg)
}

// Start launches serve detached from the foreground if it is not running: it starts the intermediate process serve-spawn (no console, new process
// group), which launches serve and exits at once, so the parent of serve is not in the process chain of the foreground program.
func Start() (*api.Health, bool, error) {
	c := api.Client{}
	if h, err := c.Health(); err == nil {
		return h, false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, false, err
	}
	if err := osutil.SpawnDetached(exe, []string{exe, "serve-spawn"}); err != nil {
		return nil, false, fmt.Errorf(i18n.T("failed to launch serve: %w", "拉起 serve 失败：%w"), err)
	}
	logPath, crashPath := filepath.Join(config.Dir(), "serve.log"), filepath.Join(config.Dir(), "serve-crash.log")
	since := time.Now().Add(-time.Second) // times in serve.log have only millisecond precision, leave some margin
	for range 100 {
		if h, err := c.Health(); err == nil {
			return h, true, nil
		}
		// If serve exits before it is ready, it writes the reason to serve.log (see Run), so there is no need to wait the full 10 seconds
		if why, failed := serveStartFailure(readTail(logPath), since); failed {
			return nil, true, fmt.Errorf(i18n.T("serve failed to start: %s (see %s)", "serve 启动失败：%s（详见 %s）"), why, logPath)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, true, serveNotReadyError(logPath, readTail(logPath), readTail(crashPath))
}

// readTail reads at most the last 16 KB of the file (empty if it cannot be read).
func readTail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const n = 16 << 10
	if fi, err := f.Stat(); err == nil && fi.Size() > n {
		_, _ = f.Seek(fi.Size()-n, 0)
	}
	b, _ := io.ReadAll(f)
	return string(b)
}
