package instance

import (
	"reflect"
	"testing"
)

func TestUserDirName(t *testing.T) {
	want := map[int]string{9533: "wingrid-chrome", 9534: "wingrid-chrome-2", 9537: "wingrid-chrome-5", 9540: "wingrid-chrome-8", 9564: "wingrid-chrome-32"}
	for p, w := range want {
		if got, err := UserDirName(p); err != nil || got != w {
			t.Errorf("%d → %q %v, want %q", p, got, err, w)
		}
	}
	for _, p := range []int{9532, 9565, 0} {
		if _, err := UserDirName(p); err == nil {
			t.Errorf("%d should be an error", p)
		}
	}
}

func TestParseCmdline(t *testing.T) {
	cases := []struct {
		cmd  string
		want Args
	}{
		{`"C:\Program Files\Google\Chrome\Application\chrome.exe" --remote-debugging-port=9534 "--user-data-dir=C:\Users\J\AppData\Local\Temp\wingrid-chrome-2" --no-first-run about:blank`,
			Args{UserDir: `C:\Users\J\AppData\Local\Temp\wingrid-chrome-2`, Main: true}},
		{`"C:\x\chrome.exe" --type=renderer --remote-debugging-port=9534 --user-data-dir="C:\a b\c"`,
			Args{UserDir: `C:\a b\c`, Main: false}},
		{`chrome.exe --flag-switches-begin`, Args{Main: true}},
	}
	for _, c := range cases {
		if got := ParseCmdline(c.cmd); got != c.want {
			t.Errorf("%s\n→ %+v, want %+v", c.cmd, got, c.want)
		}
	}
}

func TestSplitCommandLine(t *testing.T) {
	cases := map[string][]string{
		`a b  c`:            {"a", "b", "c"},
		`"a b" c`:           {"a b", "c"},
		`a\\\"b`:            {`a\"b`},
		`"a\\" b`:           {`a\`, "b"},
		`a\b\c`:             {`a\b\c`},
		`"x""y"`:            {`x"y`},
		`--k="C:\p q\" z`:   {`--k=C:\p q" z`},
		`--k="C:\p q\\" z`:  {`--k=C:\p q\`, "z"},
		`""`:                {""},
		"\t lead  trail \t": {"lead", "trail"},
	}
	for in, want := range cases {
		if got := SplitCommandLine(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestOf(t *testing.T) {
	lad := `C:\Users\J\AppData\Local\Temp\`
	cases := []struct {
		cmd  string
		want Info
		ok   bool
	}{
		{`chrome.exe --remote-debugging-pipe "--user-data-dir=` + lad + `wingrid-chrome-3"`, Info{Port: 9535, Pipe: true}, true},
		{`chrome.exe --remote-debugging-pipe --user-data-dir=` + lad + `wingrid-chrome`, Info{Port: 9533, Pipe: true}, true},
		{`chrome.exe --remote-debugging-pipe --user-data-dir=` + lad + `other`, Info{}, false},
		{`chrome.exe --remote-debugging-port=9537 --user-data-dir=x`, Info{}, false}, // with a TCP debugging port it is not an instance
		{`chrome.exe --remote-debugging-port=29334`, Info{}, false},
		{`chrome.exe --remote-debugging-port=9535 --user-data-dir=` + lad + `wingrid-chrome-3`, Info{}, false},
		{`chrome.exe --type=renderer --remote-debugging-pipe --user-data-dir=` + lad + `wingrid-chrome-2`, Info{}, false},
		{`chrome.exe --remote-debugging-port=9222`, Info{}, false},
		{`chrome.exe --remote-debugging-port=19345 --user-data-dir=` + lad + `wingrid-chrome-dev-p`, Info{}, false},
		{`chrome.exe --remote-debugging-port=9545`, Info{}, false},
		{`chrome.exe --remote-debugging-port=9565`, Info{}, false},
	}
	for _, c := range cases {
		got, ok := Of(ParseCmdline(c.cmd))
		if got != c.want || ok != c.ok {
			t.Errorf("%s → %+v %v, want %+v %v", c.cmd, got, ok, c.want, c.ok)
		}
	}
	for dir, want := range map[string]int{"wingrid-chrome-7": 9539, `a\WINGRID-CHROME-2`: 9534, "wingrid-chrome-8": 9540, "wingrid-chrome-32": 9564, "wingrid-chrome-33": 0, "wingrid-chrome-1": 0, "wingrid-chrome-x": 0} {
		if p, _ := PortFromUserDir(dir); p != want {
			t.Errorf("%s → %d, want %d", dir, p, want)
		}
	}
}

// useInstances changes the port range and prefix during a test and restores the default configuration afterwards.
func useInstances(t *testing.T, portMin int, prefix string) {
	t.Helper()
	SetRange(portMin, prefix)
	t.Cleanup(func() { SetRange(DefaultPortMin, DefaultUserDirPrefix) })
}

func TestDevInstancesIsolated(t *testing.T) {
	lad := `C:\Users\J\AppData\Local\Temp\`
	formalDirs := []string{"wingrid-chrome", "wingrid-chrome-2", "wingrid-chrome-5", "wingrid-chrome-7", "wingrid-chrome-32"}
	devDirs := []string{"wingrid-chrome-dev-r", "wingrid-chrome-dev-r-2", "wingrid-chrome-dev-r-7", `WINGRID-CHROME-DEV-R-3`, "wingrid-chrome-dev-r-32"}

	// The default configuration does not recognize profile directories of the development instance
	for _, d := range devDirs {
		if p, ok := PortFromUserDir(lad + d); ok {
			t.Errorf("the default configuration takes development directory %s for port %d", d, p)
		}
		if info, ok := Of(ParseCmdline(`chrome.exe --remote-debugging-pipe --user-data-dir=` + lad + d)); ok {
			t.Errorf("the default configuration takes development instance %s for %+v", d, info)
		}
	}
	// The development instance does not recognize default instances, only its own
	useInstances(t, 9633, "wingrid-chrome-dev-r")
	for _, d := range formalDirs {
		if p, ok := PortFromUserDir(lad + d); ok {
			t.Errorf("the development configuration takes default directory %s for port %d", d, p)
		}
		if info, ok := Of(ParseCmdline(`chrome.exe --remote-debugging-pipe --user-data-dir=` + lad + d)); ok {
			t.Errorf("the development configuration takes default instance %s for %+v", d, info)
		}
	}
	want := map[string]int{"wingrid-chrome-dev-r": 9633, "wingrid-chrome-dev-r-2": 9634, "WINGRID-CHROME-DEV-R-7": 9639, "wingrid-chrome-dev-r-8": 9640, "wingrid-chrome-dev-r-32": 9664, "wingrid-chrome-dev-r-33": 0, "wingrid-chrome-dev-r-1": 0}
	for d, w := range want {
		if p, _ := PortFromUserDir(lad + d); p != w {
			t.Errorf("development configuration: %s → %d, want %d", d, p, w)
		}
	}
	if info, ok := Of(ParseCmdline(`chrome.exe --remote-debugging-pipe --user-data-dir=` + lad + `wingrid-chrome-dev-r-3`)); !ok || info != (Info{Port: 9635, Pipe: true}) {
		t.Errorf("the development instance should recognize its own directory: %+v %v", info, ok)
	}
	for p, w := range map[int]string{9633: "wingrid-chrome-dev-r", 9634: "wingrid-chrome-dev-r-2", 9639: "wingrid-chrome-dev-r-7", 9664: "wingrid-chrome-dev-r-32"} {
		if got, err := UserDirName(p); err != nil || got != w {
			t.Errorf("development configuration: %d → %q %v, want %q", p, got, err, w)
		}
	}
	for _, p := range []int{9533, 9632, 9665} {
		if _, err := UserDirName(p); err == nil {
			t.Errorf("development configuration: port %d should be an error", p)
		}
	}
}

func TestCheckRange(t *testing.T) {
	ok := []struct {
		min    int
		prefix string
	}{
		{DefaultPortMin, DefaultUserDirPrefix}, {9633, "wingrid-chrome-dev-r"}, {9597, "wg-dev"}, {9501, "wingrid-chrome-0"}, {20000, "a"}, {19433, "wg-dev"}, {29333, "wg-dev"}, {50000, "wg-dev"},
	}
	for _, c := range ok {
		if err := CheckRange(c.min, c.prefix); err != nil {
			t.Errorf("%d %q should be valid: %v", c.min, c.prefix, err)
		}
	}
	bad := []struct {
		min    int
		prefix string
	}{
		{9564, "wg-dev"},             // port ranges overlap (default 9533 to 9564)
		{9543, "wg-dev"},             // port ranges overlap
		{9502, "wg-dev"},             // port ranges overlap (9502 to 9533)
		{9633, ""},                   // empty prefix
		{9633, DefaultUserDirPrefix}, // same prefix as the default: each takes the other's instances for its own
		{9633, "wingrid-chrome-05"},  // the default would take wingrid-chrome-05 for 9537
		{9633, "Sg-dev"},             // upper case
		{9633, "-dev"},               // starts with a hyphen
		{9633, "a/b"},                // path separator
		{80, "wg-dev"},               // port too low
		{65530, "wg-dev"},            // port range exceeds 65535
	}
	for _, c := range bad {
		if err := CheckRange(c.min, c.prefix); err == nil {
			t.Errorf("%d %q should be an error", c.min, c.prefix)
		}
	}
	// wingrid and the default do not recognize each other's directories (wingrid-chrome is not wingrid-N), so it is valid
	if err := CheckRange(9633, "wingrid"); err != nil {
		t.Errorf("wingrid should be valid: %v", err)
	}
}

func TestFreePorts(t *testing.T) {
	none := func(int) bool { return false }
	set := func(ps ...int) func(int) bool {
		return func(p int) bool {
			for _, x := range ps {
				if x == p {
					return true
				}
			}
			return false
		}
	}
	// The pool size follows the number of slots: 8 slots → 9533 to 9540
	if got := FreePorts(8, none, none); !reflect.DeepEqual(got, []int{9533, 9534, 9535, 9536, 9537, 9538, 9539, 9540}) {
		t.Errorf("8 slots: %v", got)
	}
	// 9533 and 9535 are used by this service: they count toward the pool and are not free
	if got := FreePorts(4, set(9533, 9535), none); !reflect.DeepEqual(got, []int{9534, 9536}) {
		t.Errorf("two in use: %v", got)
	}
	// Another program uses 9534: it is skipped and the pool extends upward
	if got := FreePorts(3, none, set(9534)); !reflect.DeepEqual(got, []int{9533, 9535, 9536}) {
		t.Errorf("skipping a conflict: %v", got)
	}
	// As many instances as slots: no free port (instances at once = the smaller of slots and usable ports)
	if got := FreePorts(2, set(9533, 9540), none); len(got) != 0 {
		t.Errorf("a full pool should have no free port: %v", got)
	}
	// Nearly the whole range is taken: fewer usable ports than slots
	all := func(p int) bool { return p != 9550 }
	if got := FreePorts(12, none, all); !reflect.DeepEqual(got, []int{9550}) {
		t.Errorf("only one usable port left: %v", got)
	}
	// More slots than ports in the range: PortMax is not exceeded
	if got := FreePorts(100, none, none); len(got) != MaxPorts || got[len(got)-1] != PortMax {
		t.Errorf("limit: %d %v", len(got), got)
	}
}
