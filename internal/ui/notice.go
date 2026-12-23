package ui

import (
	"math"
	"strings"
	"unicode"
)

// Layout of a notice (pure logic), for systems where the program cannot use the notifications of the system.

const (
	noticeW     = 340
	noticePad   = 14
	noticeIcon  = 32
	noticeLineH = 17
	noticeLines = 6 // longer texts are cut
)

// BuildNotice lays out a notice: the icon at the left, the title and the wrapped text next to it.
func BuildNotice(title, text string, p Palette, scale float64, m Measurer) Layout {
	b := &builder{s: scale, m: m, p: p}
	w, pad, icon, line := b.px(noticeW), b.px(noticePad), b.px(noticeIcon), b.px(noticeLineH)
	x := pad + icon + b.px(12)
	tw := w - x - pad
	lines := wrapSentence(m, FontSmall, text, int(tw))
	if len(lines) > noticeLines {
		lines = lines[:noticeLines]
		lines[noticeLines-1] = FitText(m, FontSmall, lines[noticeLines-1]+"…", int(tw))
	}
	titleH := b.px(20)
	h := math.Max(icon, titleH+float64(len(lines))*line) + 2*pad
	b.ops = append(b.ops, Op{Kind: OpIcon, R: FRect{pad, math.Round((h - icon) / 2), icon, icon}})
	y := math.Round((h - titleH - float64(len(lines))*line) / 2)
	b.text(FRect{x, y, tw, titleH}, title, FontTitle, p.Text, AlignLeft)
	for i, l := range lines {
		b.text(FRect{x, y + titleH + float64(i)*line, tw, line}, l, FontSmall, p.Text2, AlignLeft)
	}
	return Layout{W: int(w), H: int(h), Ops: b.ops}
}

// wrapSentence fills each line as far as it goes, breaking at spaces and next to Chinese characters, but not before punctuation. (WrapText is
// for captions, which it splits at their separators.)
func wrapSentence(m Measurer, f FontKind, s string, w int) []string {
	var out []string
	rs := []rune(strings.Join(strings.Fields(s), " "))
	for len(rs) > 0 {
		n, brk := 0, 0
		for n < len(rs) && (n == 0 || m.TextWidth(f, string(rs[:n+1])) <= w) {
			n++
			if n == len(rs) || rs[n] == ' ' || (IsCJK(rs[n-1]) || IsCJK(rs[n])) && !unicode.In(rs[n], unicode.Po, unicode.Pe, unicode.Pf) {
				brk = n
			}
		}
		if brk == 0 {
			brk = n // a word longer than the line
		}
		out = append(out, strings.TrimRight(string(rs[:brk]), " "))
		rs = []rune(strings.TrimLeft(string(rs[brk:]), " "))
	}
	return out
}
