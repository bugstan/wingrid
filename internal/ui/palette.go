package ui

// Popup panel colors: Win11 light / dark neutrals and the default accent color, plus the colors of slot and instance states.

import (
	"strings"

	"github.com/bugstan/wingrid/internal/i18n"
)

// RGBA is a color that is not premultiplied.
type RGBA struct{ R, G, B, A uint8 }

func rgb(r, g, b uint8) RGBA           { return RGBA{r, g, b, 255} }
func rgba(r, g, b uint8, a uint8) RGBA { return RGBA{r, g, b, a} }

// Palette is the set of colors of one theme.
type Palette struct {
	Dark     bool
	Backdrop bool // with the system backdrop material (acrylic) the background is fully transparent and DWM draws it
	Bg       RGBA // window background
	Card     RGBA // section card background
	Stroke   RGBA // card border
	Sep      RGBA // separator between rows
	Text     RGBA // primary text
	Text2    RGBA // secondary text
	Accent   RGBA

	Free, Instance, User, Hold, Bad, Yielded RGBA // slot states
	Green, Grey, Amber, Red                  RGBA // instance status dots
}

// PaletteFor returns the palette for light / dark, with or without the backdrop material.
func PaletteFor(dark, backdrop bool) Palette {
	var p Palette
	if dark {
		p = Palette{
			Bg: rgb(0x2C, 0x2C, 0x2C), Card: rgba(255, 255, 255, 13), Stroke: rgba(255, 255, 255, 18), Sep: rgba(255, 255, 255, 20),
			Text: rgb(0xFF, 0xFF, 0xFF), Text2: rgb(0xC5, 0xC5, 0xC5), Accent: rgb(0x60, 0xCD, 0xFF),
			Free: rgba(255, 255, 255, 40), Instance: rgb(0x60, 0xCD, 0xFF), User: rgb(0xFF, 0xB9, 0x00), Hold: rgb(0xB4, 0xA0, 0xFF),
			Bad: rgb(0xFF, 0x99, 0xA4), Yielded: rgba(255, 255, 255, 22),
			Green: rgb(0x6C, 0xCB, 0x5F), Grey: rgb(0x9D, 0x9D, 0x9D), Amber: rgb(0xFC, 0xE1, 0x00), Red: rgb(0xFF, 0x99, 0xA4),
		}
	} else {
		p = Palette{
			Bg: rgb(0xF9, 0xF9, 0xF9), Card: rgba(255, 255, 255, 180), Stroke: rgba(0, 0, 0, 15), Sep: rgba(0, 0, 0, 14),
			Text: rgb(0x1A, 0x1A, 0x1A), Text2: rgb(0x5D, 0x5D, 0x5D), Accent: rgb(0x00, 0x5F, 0xB8),
			Free: rgba(0, 0, 0, 30), Instance: rgb(0x00, 0x5F, 0xB8), User: rgb(0xC2, 0x7C, 0x0E), Hold: rgb(0x87, 0x64, 0xB8),
			Bad: rgb(0xC4, 0x2B, 0x1C), Yielded: rgba(0, 0, 0, 14),
			Green: rgb(0x0F, 0x7B, 0x0F), Grey: rgb(0x8A, 0x8A, 0x8A), Amber: rgb(0x9D, 0x5D, 0x00), Red: rgb(0xC4, 0x2B, 0x1C),
		}
	}
	p.Dark, p.Backdrop = dark, backdrop
	if backdrop {
		p.Bg.A = 0
	}
	return p
}

// KindColor is the fill color of a slot state.
func (p Palette) KindColor(kind string) RGBA {
	switch kind {
	case KindInstance:
		return p.Instance
	case KindUser:
		return p.User
	case KindHold:
		return p.Hold
	case KindBad:
		return p.Bad
	case KindYielded:
		return p.Yielded
	}
	return p.Free
}

// KindLabel is the legend text of a slot state.
func KindLabel(kind string) string {
	switch kind {
	case KindInstance:
		return i18n.T("Instance", "实例")
	case KindUser:
		return i18n.T("User", "用户窗口")
	case KindHold:
		return i18n.T("Held", "暂停归位")
	case KindBad:
		return i18n.T("Error", "异常")
	case KindYielded:
		return i18n.T("Yielded", "已让出")
	}
	return i18n.T("Free", "空闲")
}

// kindOrder is the legend order.
var kindOrder = []string{KindFree, KindInstance, KindUser, KindHold, KindBad, KindYielded}

// StatusColor is the color of an instance's status dot: purple while auto-restore is paused, otherwise chosen by keywords
// in Status (in either language, ignoring case), gray if none is recognized.
func (p Palette) StatusColor(s string, hold bool) RGBA {
	if hold {
		return p.Hold
	}
	s = strings.ToLower(s)
	has := func(keys ...i18n.Text) bool {
		for _, k := range keys {
			if strings.Contains(s, k.En) || strings.Contains(s, k.Zh) {
				return true
			}
		}
		return false
	}
	switch {
	case has(i18n.Text{En: "error", Zh: "异常"}, i18n.Text{En: "fail", Zh: "失败"}):
		return p.Red
	case has(i18n.Text{En: "waiting", Zh: "排队"}, i18n.Text{En: "starting", Zh: "启动"}):
		return p.Amber
	case has(i18n.Text{En: "foreground", Zh: "前台"}):
		return p.Accent
	case has(i18n.Text{En: "idle", Zh: "空闲"}):
		return p.Grey
	case s == "" || has(i18n.Text{En: "in use", Zh: "在用"}, i18n.Text{En: "running", Zh: "运行"}):
		return p.Green
	}
	return p.Grey
}

// OnColor is the text color on top of a fill color: black or white by relative luminance (translucent fills use the theme text color).
func (p Palette) OnColor(fill RGBA) RGBA {
	if fill.A < 128 {
		return p.Text
	}
	if luminance(fill) > 0.4 {
		return rgb(0, 0, 0)
	}
	return rgb(255, 255, 255)
}

// luminance is the approximate relative luminance (0 to 1, sRGB linearized with a 2.2 gamma).
func luminance(c RGBA) float64 {
	lin := func(v uint8) float64 {
		f := float64(v) / 255
		return f * f * (0.5 + 0.5*f) // approximates f^2.2; avoids precision differences of math.Pow
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}
