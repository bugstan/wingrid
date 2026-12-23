package measure

// Pure logic for recording the audio of a process: WAV header, sidecar file (the start time used to align with a frame
// recording) and padding with silence by QPC position.

import (
	"encoding/binary"
	"math/bits"
)

// Recording format: 48 kHz, 16-bit PCM, stereo (process loopback converts to it automatically).
const (
	AudioRate     = 48000
	AudioChannels = 2
	AudioBits     = 16
	AudioBlock    = AudioChannels * AudioBits / 8
	GapToleranceF = AudioRate / 100 // pad with silence only when a packet is more than 10 ms ahead of the frames written
)

// qpc100ns converts a QPC count to 100 ns units; the product uses 128 bits so that it does not overflow after a long uptime.
func qpc100ns(counter, frequency int64) int64 {
	hi, lo := bits.Mul64(uint64(counter), 10_000_000)
	value, _ := bits.Div64(hi, lo, uint64(frequency))
	return int64(value)
}

// WAVHeader returns the 44-byte PCM WAV header; dataBytes is the size of the data chunk.
func WAVHeader(dataBytes uint32, rate, channels, bits int) []byte {
	h := make([]byte, 44)
	le := binary.LittleEndian
	block := channels * bits / 8
	copy(h[0:], "RIFF")
	le.PutUint32(h[4:], 36+dataBytes)
	copy(h[8:], "WAVE")
	copy(h[12:], "fmt ")
	le.PutUint32(h[16:], 16)
	le.PutUint16(h[20:], 1) // PCM
	le.PutUint16(h[22:], uint16(channels))
	le.PutUint32(h[24:], uint32(rate))
	le.PutUint32(h[28:], uint32(rate*block))
	le.PutUint16(h[32:], uint16(block))
	le.PutUint16(h[34:], uint16(bits))
	copy(h[36:], "data")
	le.PutUint32(h[40:], dataBytes)
	return h
}

// AudioSidecar is the .json file next to the WAV with the same name: it records the start time, to align with a CDP
// frame recording (timestamps of the Windows wall clock).
type AudioSidecar struct {
	Port        int     `json:"port"`
	PID         uint32  `json:"pid"`  // main Chrome process recorded (with its process tree)
	WAV         string  `json:"wav"`  // WAV path (Windows)
	Rate        int     `json:"rate"` // sample rate
	Channels    int     `json:"channels"`
	Bits        int     `json:"bits"`
	StartQPC    int64   `json:"startQpc"`     // QueryPerformanceCounter at the start (the moment of frame 0)
	QPCFreq     int64   `json:"qpcFreq"`      // QPC frequency (counts per second)
	StartWallMS int64   `json:"startWallMs"`  // Windows wall clock at the start (Unix milliseconds)
	StartWallNS int64   `json:"startWallNs"`  // the same in nanoseconds
	Frames      int64   `json:"frames"`       // total frames written (including padded silence)
	PaddedFr    int64   `json:"paddedFrames"` // frames of padded silence among them (the system sends no packets while the process is silent)
	Seconds     float64 `json:"seconds"`
	StopReason  string  `json:"stopReason"` // seconds / stop / target-exited / max
}

// PadFrames returns how many frames of silence to write before a packet: the QPC position of the packet (100 ns) is
// converted to a frame position since the start and padded when more than GapToleranceF ahead of the frames written, so
// that WAV frame n is the moment n/rate seconds after the start.
func PadFrames(written, packetQPC100ns, startQPC100ns int64) int64 {
	if packetQPC100ns <= startQPC100ns {
		return 0
	}
	at := (packetQPC100ns - startQPC100ns) * AudioRate / 10_000_000
	if gap := at - written; gap > GapToleranceF {
		return gap
	}
	return 0
}
