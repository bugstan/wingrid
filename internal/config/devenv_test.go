package config

import (
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/instance"
)

const testDefaultDir = `C:\Users\J\AppData\Local\wingrid`

func lookupOf(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func devVars() map[string]string {
	return map[string]string{
		envAPI: "127.0.0.1:9520", envPortMin: "9633", envPrefix: "wingrid-chrome-dev-r", envDir: `C:\Users\J\AppData\Local\wingrid-dev-r`,
	}
}

func TestLoadDevEnvDefault(t *testing.T) {
	e, err := loadDevEnv(lookupOf(nil), testDefaultDir)
	if err != nil || e.Enabled || e.API != api.DefaultAddr || e.PortMin != instance.DefaultPortMin || e.Prefix != instance.DefaultUserDirPrefix || e.Dir != "" || e.Slots != nil || e.String() != "" {
		t.Fatalf("without environment variables the default configuration should apply: %+v %v", e, err)
	}
	// Setting only the slots does not make a development instance
	e, err = loadDevEnv(lookupOf(map[string]string{envSlots: "0,0,900,1400"}), testDefaultDir)
	if err != nil || e.Enabled || len(e.Slots) != 1 || e.PortMin != instance.DefaultPortMin {
		t.Fatalf("only WINGRID_SLOTS set: %+v %v", e, err)
	}
}

func TestLoadDevEnvDev(t *testing.T) {
	e, err := loadDevEnv(lookupOf(devVars()), testDefaultDir)
	if err != nil || !e.Enabled || e.API != "127.0.0.1:9520" || e.PortMin != 9633 || e.Prefix != "wingrid-chrome-dev-r" || !strings.HasSuffix(e.Dir, "wingrid-dev-r") {
		t.Fatalf("development configuration: %+v %v", e, err)
	}
	if !strings.Contains(e.String(), "development instance") {
		t.Errorf("startup log: %s", e.String())
	}
}

func TestLoadDevEnvInvalid(t *testing.T) {
	cases := map[string]func(m map[string]string){
		"only API set":                              func(m map[string]string) { delete(m, envPortMin); delete(m, envPrefix); delete(m, envDir) },
		"prefix missing":                            func(m map[string]string) { delete(m, envPrefix) },
		"directory missing":                         func(m map[string]string) { delete(m, envDir) },
		"empty value":                               func(m map[string]string) { m[envDir] = " " },
		"API on the default port":                   func(m map[string]string) { m[envAPI] = "127.0.0.1:9530" },
		"API without port":                          func(m map[string]string) { m[envAPI] = "127.0.0.1" },
		"API inside the proxy port range":           func(m map[string]string) { m[envAPI] = "127.0.0.1:9645" },
		"API inside the default proxy port range":   func(m map[string]string) { m[envAPI] = "127.0.0.1:9535" },
		"port not an integer":                       func(m map[string]string) { m[envPortMin] = "93x" },
		"port is the default":                       func(m map[string]string) { m[envPortMin] = "9533" },
		"port ranges overlap":                       func(m map[string]string) { m[envPortMin] = "9536" },
		"prefix is the default":                     func(m map[string]string) { m[envPrefix] = "wingrid-chrome" },
		"prefix recognized by the default instance": func(m map[string]string) { m[envPrefix] = "wingrid-chrome-04" },
		"directory is the default directory":        func(m map[string]string) { m[envDir] = strings.ToUpper(testDefaultDir) + `\` },
		"directory is relative":                     func(m map[string]string) { m[envDir] = `wingrid-dev` },
		"invalid slots":                             func(m map[string]string) { m[envSlots] = "0,0,900" },
	}
	for name, mod := range cases {
		m := devVars()
		mod(m)
		if e, err := loadDevEnv(lookupOf(m), testDefaultDir); err == nil {
			t.Errorf("%s should be an error: %+v", name, e)
		}
	}
	// Setting only the prefix also requires all four
	if _, err := loadDevEnv(lookupOf(map[string]string{envPrefix: "wg-dev"}), testDefaultDir); err == nil {
		t.Error("setting only the prefix should be an error")
	}
}

func TestDevEnvApply(t *testing.T) {
	e, err := loadDevEnv(lookupOf(devVars()), testDefaultDir)
	if err != nil {
		t.Fatal(err)
	}
	saved := Dev
	t.Cleanup(saved.apply)
	e.apply()
	if api.Addr != "127.0.0.1:9520" || instance.PortMin != 9633 || instance.PortMax != 9664 || instance.UserDirPrefix != "wingrid-chrome-dev-r" {
		t.Errorf("after apply: %s %d %d %s", api.Addr, instance.PortMin, instance.PortMax, instance.UserDirPrefix)
	}
	saved.apply()
	if api.Addr != api.DefaultAddr || instance.PortMin != instance.DefaultPortMin {
		t.Errorf("back to the default configuration: %s %d", api.Addr, instance.PortMin)
	}
}
