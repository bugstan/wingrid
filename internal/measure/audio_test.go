package measure

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func TestWAVHeader(t *testing.T) {
	h := WAVHeader(48000*4, AudioRate, AudioChannels, AudioBits)
	le := binary.LittleEndian
	if len(h) != 44 || string(h[0:4]) != "RIFF" || string(h[8:16]) != "WAVEfmt " || string(h[36:40]) != "data" {
		t.Fatalf("wrong chunk ids: %q", h)
	}
	if le.Uint32(h[4:]) != 36+192000 || le.Uint16(h[20:]) != 1 || le.Uint16(h[22:]) != 2 || le.Uint32(h[24:]) != 48000 ||
		le.Uint32(h[28:]) != 192000 || le.Uint16(h[32:]) != 4 || le.Uint16(h[34:]) != 16 || le.Uint32(h[40:]) != 192000 {
		t.Errorf("wrong fields: %v", h)
	}
}

func TestPadFrames(t *testing.T) {
	start := int64(1_000_000_000)
	if n := PadFrames(0, start, start); n != 0 {
		t.Error("no padding at the start")
	}
	// A packet at second 1 with 0 frames written: pad 48000 frames
	if n := PadFrames(0, start+10_000_000, start); n != 48000 {
		t.Errorf("padded %d", n)
	}
	// Only 5 ms (240 frames) ahead: within the tolerance, no padding
	if n := PadFrames(48000, start+10_050_000, start); n != 0 {
		t.Errorf("padded %d within the tolerance", n)
	}
	if n := PadFrames(0, start-1, start); n != 0 {
		t.Error("a packet before the start should not be padded")
	}
}

func TestQPC100nsAudioPadding(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		counter, frequency, want int64
	}{
		{"before the overflow threshold", 922_337_203_685, 10_000_000, 922_337_203_685},
		{"after the overflow threshold", 922_337_203_686, 10_000_000, 922_337_203_686},
		{"running for 30 days", 25_920_000_000_000, 10_000_000, 25_920_000_000_000},
		{"frequency other than 10 MHz", 3_000_000_003, 3_000_000, 10_000_000_010},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := qpc100ns(tc.counter, tc.frequency)
			if start != tc.want {
				t.Fatalf("start time = %d, want %d", start, tc.want)
			}
			// The first packet arrives 20 ms after the start: pad only 960 frames.
			if got := PadFrames(0, tc.want+200_000, start); got != 960 {
				t.Fatalf("padded %d frames before the first packet, want 960", got)
			}
		})
	}
}

func TestAudioSidecarJSON(t *testing.T) {
	b, _ := json.Marshal(AudioSidecar{Port: 9535, Rate: 48000, StartQPC: 123, QPCFreq: 10_000_000, StartWallMS: 1790639000000, StopReason: "seconds"})
	for _, k := range []string{`"startQpc":123`, `"qpcFreq":10000000`, `"startWallMs":1790639000000`, `"stopReason":"seconds"`, `"paddedFrames":0`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("%s missing from the sidecar: %s", k, b)
		}
	}
}
