//go:build !windows

package measure

import "github.com/bugstan/wingrid/internal/i18n"

var errUnsupported = i18n.Error("measuring is not supported on this system", "测量不支持这个系统")

// GPU samples the GPU usage of pid and its descendants once a second for the given number of seconds.
func GPU(pid uint32, seconds int) (*GPUReport, error) { return nil, errUnsupported }

// RecordAudio records only the audio of the process tree of pid, to out (WAV) and a .json sidecar of the same name.
func RecordAudio(pid uint32, port int, out string, seconds int, stop <-chan struct{}) (*AudioResult, error) {
	return nil, errUnsupported
}
