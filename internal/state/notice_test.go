package state

import (
	"strings"
	"testing"
)

func TestNotices(t *testing.T) {
	if n := NoticeGPU(9534, "webgl: unavailable_software"); !strings.Contains(n.Text, "9534") || !strings.Contains(n.Text, "software") {
		t.Error(n.Text)
	}
	if n := NoticeCrashed(&Inst{Port: 9534, Slot: 2, Owner: "a"}); !strings.Contains(n.Text, "Slot 2 a 9534") {
		t.Error(n.Text)
	}
}

func TestVersionChange(t *testing.T) {
	if c, _ := VersionChange("", "Chrome/153.0.1"); c {
		t.Error("the first record is not a change")
	}
	if c, _ := VersionChange("Chrome/153.0.1", "Chrome/153.0.1"); c {
		t.Error("the same version is not a change")
	}
	c, msg := VersionChange("Chrome/152.0.9", "Chrome/153.0.1")
	if !c || msg != "Chrome was upgraded from 152.0.9 to 153.0.1; reference screenshots and measured timings may need to be checked again" {
		t.Errorf("%v %s", c, msg)
	}
}
