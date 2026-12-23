//go:build !(darwin && cgo)

package winmgr

// Attach connects the window management to the CDP session of an instance whose window is h, and returns the handle to use for the window
// from then on. Only macOS moves windows over CDP; elsewhere it does nothing.
func Attach(pid uint32, h uintptr, c Caller) uintptr { return h }

// Detach ends what Attach started.
func Detach(pid uint32) {}
