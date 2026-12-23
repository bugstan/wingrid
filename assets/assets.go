// Package assets embeds the tray icon.
package assets

import _ "embed"

//go:embed tray.ico
var TrayICO []byte
