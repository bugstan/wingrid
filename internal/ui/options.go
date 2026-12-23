package ui

// Options are the optional settings of RunWith.
type Options struct {
	Tip  string                        // accessible name of the tray icon (no system tooltip is shown)
	Logf func(format string, a ...any) // diagnostic log (tray callback events, result of adding the icon)
}
