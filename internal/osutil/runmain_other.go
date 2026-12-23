//go:build !(darwin && cgo)

package osutil

// RunMain runs f. Only macOS needs the main thread for something else.
func RunMain(f func() error) error { return f() }
