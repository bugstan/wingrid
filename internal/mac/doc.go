// Package mac wraps the macOS system calls that need cgo: displays, windows, processes, the foreground app, input state, session
// state and the run loop of the main thread. The other packages use it from their *_darwin.go files. Without cgo (cross-compiling)
// the package is empty and the stubs in *_other.go apply.
package mac
