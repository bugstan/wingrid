// Package instance identifies the Chrome instances of wingrid (pure logic): the port range, the mapping between ports and profile
// directories, and recognizing an instance by the command line of its Chrome process.
package instance

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Ports and profile directories of instances. They correspond one to one; the profile directories live under profiles in the run directory and are
// reused permanently (keeping logins and caches). The port pool follows the total number of slots: consecutive ports from PortMin, skipping
// those taken by other programs, until there are as many as slots (see FreePorts), at most MaxPorts. The default configuration maps 9533 and
// up to wingrid-chrome[-N] (N from 2 to MaxPorts). For a development instance package config calls SetRange according to
// environment variables, which switches to a completely disjoint port range and prefix.
const (
	DefaultPortMin       = 9533
	DefaultUserDirPrefix = "wingrid-chrome"
	// MaxPorts is the size of the port range (PortMin to PortMin+MaxPorts-1). The port pool (number of slots plus skipped ports) never exceeds it;
	// recognizing profile directories and checking that port ranges are disjoint always use the whole range.
	MaxPorts = 32
)

// PortMin, PortMax and UserDirPrefix are the port range and profile directory prefix in effect; only SetRange changes them, at startup.
var (
	PortMin       = DefaultPortMin
	PortMax       = DefaultPortMin + MaxPorts - 1
	UserDirPrefix = DefaultUserDirPrefix
)

// FreePorts returns the ports of the pool that are currently free, in ascending order. The pool has n ports (n is the number of slots), taken
// consecutively from PortMin up to PortMax at most. ours are ports used or reserved by instances of this service (they count toward the pool
// wherever they are in the range); foreign are ports taken by other programs (skipped, which extends the pool upward).
// So the number of instances running at once never exceeds the smaller of the number of slots and the number of usable ports.
func FreePorts(n int, ours, foreign func(port int) bool) []int {
	free := n
	for p := PortMin; p <= PortMax; p++ {
		if ours(p) {
			free--
		}
	}
	var out []int
	for p := PortMin; p <= PortMax && len(out) < free; p++ {
		if !ours(p) && !foreign(p) {
			out = append(out, p)
		}
	}
	return out
}

// SetRange sets the start of the port range and the profile directory prefix (validate them with CheckRange first). Call it only at startup, before other goroutines start.
func SetRange(portMin int, prefix string) {
	PortMin, PortMax, UserDirPrefix = portMin, portMin+MaxPorts-1, prefix
}

// CheckRange validates a port range and prefix: either identical to the default configuration or completely isolated from it. Isolated means
// that the port ranges (MaxPorts public ports each) are disjoint and that neither side takes the other's profile directories for its own
// instances (at startup serve adopts or reaps every Chrome it recognizes, so a mix-up would close the other side's instances).
func CheckRange(portMin int, prefix string) error {
	if portMin < 1024 || portMin+MaxPorts-1 > 65535 {
		return fmt.Errorf(i18n.T("port range start %d is out of range (1024 to %d)", "端口段起点 %d 超出范围（1024～%d）"), portMin, 65535-MaxPorts+1)
	}
	if !validPrefix(prefix) {
		return fmt.Errorf(i18n.T("invalid profile directory prefix %q: use only lower-case letters, digits, dots, underscores and hyphens, start with a letter or digit, at most 64 characters", "用户目录名前缀 %q 不合法：只能用小写字母、数字、点、下划线、连字符，以字母或数字开头，最长 64"), prefix)
	}
	if portMin == DefaultPortMin && prefix == DefaultUserDirPrefix {
		return nil
	}
	// The ranges overlap when their starts are at most MaxPorts-1 apart.
	if d := portMin - DefaultPortMin; d > -MaxPorts && d < MaxPorts {
		return fmt.Errorf(i18n.T("port range %d to %d overlaps %d to %d of the default instance", "端口段 %d～%d 与默认实例的 %d～%d 相交"), portMin, portMin+MaxPorts-1, DefaultPortMin, DefaultPortMin+MaxPorts-1)
	}
	for i := range MaxPorts {
		mine := userDirName(prefix, portMin+i, portMin)
		if p, ok := portFromUserDir(DefaultUserDirPrefix, DefaultPortMin, mine); ok {
			return fmt.Errorf(i18n.T("the default instance would take profile directory %s for its instance on port %d", "用户目录 %s 会被默认实例认作端口 %d 的实例"), mine, p)
		}
		formal := userDirName(DefaultUserDirPrefix, DefaultPortMin+i, DefaultPortMin)
		if p, ok := portFromUserDir(prefix, portMin, formal); ok {
			return fmt.Errorf(i18n.T("profile directory %s of the default instance would be taken for the instance on port %d", "默认实例的用户目录 %s 会被认作端口 %d 的实例"), formal, p)
		}
	}
	return nil
}

func validPrefix(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i, c := range s {
		alnum := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || c != '.' && c != '_' && c != '-') {
			return false
		}
	}
	return true
}

// UserDirName returns the profile directory name of a port: PortMin ↔ <prefix>, port P ↔ <prefix>-N (N = P-PortMin+1, from 2 to MaxPorts).
// It depends only on the offset from PortMin, not on which taken ports the pool skipped. In the default configuration 9533 ↔ wingrid-chrome,
// 9535 ↔ wingrid-chrome-3 and so on.
func UserDirName(port int) (string, error) {
	if port < PortMin || port > PortMax {
		return "", fmt.Errorf(i18n.T("only instances on ports %d to %d are managed: %d", "只管理 %d～%d 的实例：%d"), PortMin, PortMax, port)
	}
	return userDirName(UserDirPrefix, port, PortMin), nil
}

func userDirName(prefix string, port, portMin int) string {
	if port == portMin {
		return prefix
	}
	return fmt.Sprintf("%s-%d", prefix, port-portMin+1)
}

// SplitCommandLine splits a command line by the rules of the Windows function CommandLineToArgvW: 2n backslashes and a quote become
// n backslashes and toggle quoting, 2n+1 become n backslashes and a literal quote; two quotes in a row inside quotes are a literal quote.
func SplitCommandLine(s string) []string {
	var args []string
	var cur strings.Builder
	inQuote, has := false, false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\':
			n := 0
			for i < len(rs) && rs[i] == '\\' {
				n++
				i++
			}
			if i < len(rs) && rs[i] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					cur.WriteRune('"')
				} else {
					inQuote = !inQuote
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i--
			}
			has = true
		case c == '"':
			if inQuote && i+1 < len(rs) && rs[i+1] == '"' {
				cur.WriteRune('"')
				i++
			} else {
				inQuote = !inQuote
			}
			has = true
		case (c == ' ' || c == '\t') && !inQuote:
			if has {
				args = append(args, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(c)
			has = true
		}
	}
	if has {
		args = append(args, cur.String())
	}
	return args
}

// Args holds the arguments of a Chrome command line that matter for instances.
type Args struct {
	Pipe    bool   // --remote-debugging-pipe (pipe mode, no TCP debugging port)
	UserDir string // --user-data-dir
	Main    bool   // the browser main process, which has no --type=
}

// ParseCmdline parses a Chrome command line of Windows.
func ParseCmdline(cmd string) Args { return ParseArgs(SplitCommandLine(cmd)) }

// ParseArgs parses the arguments of a Chrome process.
func ParseArgs(args []string) Args {
	a := Args{Main: true}
	for _, arg := range args {
		switch {
		case strings.HasPrefix(arg, "--user-data-dir="):
			a.UserDir = strings.TrimPrefix(arg, "--user-data-dir=")
		case arg == "--remote-debugging-pipe" || strings.HasPrefix(arg, "--remote-debugging-pipe="):
			a.Pipe = true
		case strings.HasPrefix(arg, "--type="):
			a.Main = false
		}
	}
	return a
}

// PortFromUserDir derives the port from a profile directory: ...\<prefix> ↔ PortMin, ...\<prefix>-N ↔ PortMin+N-1 (N from 2 to MaxPorts; case-insensitive).
func PortFromUserDir(dir string) (int, bool) { return portFromUserDir(UserDirPrefix, PortMin, dir) }

func portFromUserDir(prefix string, portMin int, dir string) (int, bool) {
	name := dir
	if i := strings.LastIndexAny(dir, `\/`); i >= 0 {
		name = dir[i+1:]
	}
	name = strings.ToLower(name)
	if name == prefix {
		return portMin, true
	}
	n, err := strconv.Atoi(strings.TrimPrefix(name, prefix+"-"))
	if err != nil || !strings.HasPrefix(name, prefix+"-") || n < 2 || n > MaxPorts {
		return 0, false
	}
	return portMin + n - 1, true
}

// Info is an instance recognized by its command line.
type Info struct {
	Port int  // public port (the CDP proxy port)
	Pipe bool // pipe mode (reachable only through the pipe held by serve)
}

// Of recognizes an instance by the command line of a Chrome main process: only pipe mode counts, and the profile directory gives the port
// (PortMin to PortMax, 9533 to 9564 by default). A Chrome with a TCP debugging port is not an instance and is not adopted.
func Of(a Args) (Info, bool) {
	if !a.Main || !a.Pipe {
		return Info{}, false
	}
	if p, ok := PortFromUserDir(a.UserDir); ok {
		return Info{Port: p, Pipe: true}, true
	}
	return Info{}, false
}
