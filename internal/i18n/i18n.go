// Package i18n holds the two languages of user-visible text. Both versions are written at the place of use:
//
//	fmt.Errorf(i18n.T("port %d is not listening", "端口 %d 没有监听"), port)
//
// The language is chosen once at startup. English is the default, also in tests.
package i18n

import "strings"

var chinese bool

// SetChinese selects the language. Call it before any other goroutine starts.
func SetChinese(on bool) { chinese = on }

// Chinese reports whether Chinese is selected.
func Chinese() bool { return chinese }

// IsChinese reports whether a language tag or locale name (zh-CN, zh_TW.UTF-8) is Chinese.
func IsChinese(tag string) bool {
	tag = strings.ToLower(tag)
	return tag == "zh" || strings.HasPrefix(tag, "zh-") || strings.HasPrefix(tag, "zh_")
}

// T returns the text in the selected language. Format strings must use the same verbs in both languages;
// use explicit indexes such as %[2]s when the order differs. Do not call it in package-level variables:
// they are initialized before the language is set (use Text or Error there).
func T(en, zh string) string {
	if chinese {
		return zh
	}
	return en
}

// Text is a pair resolved when it is used, for package-level tables.
type Text struct{ En, Zh string }

func (t Text) String() string { return T(t.En, t.Zh) }

type lazyError Text

func (e *lazyError) Error() string { return Text(*e).String() }

// Error returns an error whose message is resolved when it is printed, for package-level sentinels.
func Error(en, zh string) error { return &lazyError{en, zh} }
