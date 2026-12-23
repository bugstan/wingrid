package cdpproxy

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// rwPipe combines two io.Pipe ends into one ReadWriteCloser.
type rwPipe struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p rwPipe) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p rwPipe) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p rwPipe) Close() error {
	p.w.Close()
	return p.r.Close()
}

// pipePair returns the proxy end and the "Chrome" end.
func pipePair() (rwPipe, rwPipe) {
	ar, bw := io.Pipe()
	br, aw := io.Pipe()
	return rwPipe{ar, aw}, rwPipe{br, bw}
}

func TestPipeUpstreamFraming(t *testing.T) {
	proxySide, chrome := pipePair()
	up := PipeUpstream(proxySide)
	// Send: every message is followed by \x00
	go func() {
		up.Send([]byte(`{"id":1}`))
		up.Send([]byte(`{"id":2}`))
	}()
	buf := make([]byte, 18)
	if _, err := io.ReadFull(chrome, buf); err != nil || string(buf) != "{\"id\":1}\x00{\"id\":2}\x00" {
		t.Fatalf("send framing: %q %v", buf, err)
	}
	// Recv: several messages in one write, one message split over several writes, a large message
	big := `{"data":"` + strings.Repeat("B", 5<<20) + `"}`
	go func() {
		chrome.Write([]byte("{\"a\":1}\x00{\"b\":2}\x00{\"c\""))
		chrome.Write([]byte(":3}\x00"))
		chrome.Write([]byte(big + "\x00"))
		chrome.Write([]byte(`{"partial"`))
		chrome.Close()
	}()
	for _, want := range []string{`{"a":1}`, `{"b":2}`, `{"c":3}`, big} {
		got, err := up.Recv()
		if err != nil || !bytes.Equal(got, []byte(want)) {
			t.Fatalf("receive framing: %.40q %v, want %.40q", got, err, want)
		}
	}
	if _, err := up.Recv(); err != io.ErrUnexpectedEOF {
		t.Errorf("disconnecting without a final \\x00 should give ErrUnexpectedEOF: %v", err)
	}
	if _, err := up.Recv(); err != io.EOF {
		t.Errorf("should then give EOF: %v", err)
	}
}
