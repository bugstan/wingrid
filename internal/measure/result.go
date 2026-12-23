// Package measure measures single instances: GPU usage (PDH counters summed over the process tree) and audio recording (WASAPI
// process loopback).
package measure

// GPUReport is the result of sampling the GPU usage.
type GPUReport struct {
	PID     uint32              `json:"pid"`
	Seconds int                 `json:"seconds"`
	PIDs    []uint32            `json:"pids"`    // process tree that was counted
	Engines map[string]GPUStats `json:"engines"` // engine type → average / peak / per second; all is the largest of all types
}

// AudioResult is the result of an audio recording.
type AudioResult struct {
	WAV          string  `json:"wav"`
	Sidecar      string  `json:"sidecar"`
	Seconds      float64 `json:"seconds"`
	Frames       int64   `json:"frames"`
	PaddedFrames int64   `json:"paddedFrames"`
	StopReason   string  `json:"stopReason"`
}
