// Package winmgr manages the instance windows on the Windows side: enumeration of monitors / windows / processes
// (per-monitor DPI awareness V2, physical pixels throughout), window placement, WS_EX_NOACTIVATE, WinEvent hooks,
// auto-restore and foreground monitoring. Pure logic (restore decisions) is in restore.go, the rest in *_windows.go.
package winmgr
