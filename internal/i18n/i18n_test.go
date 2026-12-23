package i18n

import (
	"errors"
	"testing"
)

func TestLanguage(t *testing.T) {
	t.Cleanup(func() { SetChinese(false) })
	e, x := Error("gone", "不存在"), Text{"left", "左屏"}
	if T("a", "甲") != "a" || e.Error() != "gone" || x.String() != "left" {
		t.Error("English should be the default")
	}
	SetChinese(true)
	if T("a", "甲") != "甲" || e.Error() != "不存在" || x.String() != "左屏" {
		t.Error("texts should follow the selected language")
	}
	if !errors.Is(e, e) || errors.Is(e, Error("gone", "不存在")) {
		t.Error("sentinels are compared by identity")
	}
}

func TestIsChinese(t *testing.T) {
	for tag, want := range map[string]bool{"zh": true, "zh-CN": true, "zh_TW.UTF-8": true, "ZH-hans": true, "en-US": false, "": false, "zha": false} {
		if IsChinese(tag) != want {
			t.Errorf("%q: want %v", tag, want)
		}
	}
}
