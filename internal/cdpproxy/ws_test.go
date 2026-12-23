package cdpproxy

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	for _, n := range []int{0, 5, 125, 126, 65535, 65536, 3 << 20} {
		p := bytes.Repeat([]byte{'x'}, n)
		for _, mask := range []bool{false, true} {
			var buf bytes.Buffer
			if err := writeFrame(&buf, opText, p, mask); err != nil {
				t.Fatal(err)
			}
			raw := buf.Bytes()
			if mask && raw[1]&0x80 == 0 || !mask && raw[1]&0x80 != 0 {
				t.Fatalf("wrong mask bit, n=%d", n)
			}
			f, err := readFrame(bufio.NewReader(&buf), maxWSMessage)
			if err != nil || !f.fin || f.op != opText || !bytes.Equal(f.payload, p) {
				t.Fatalf("n=%d mask=%v round trip differs: %v", n, mask, err)
			}
		}
	}
	if h := frameHeader(true, opText, 126, false, [4]byte{}); h[1] != 126 || len(h) != 4 {
		t.Errorf("16-bit length: %v", h)
	}
	if h := frameHeader(true, opBinary, 70000, true, [4]byte{1, 2, 3, 4}); h[1] != 0x80|127 || len(h) != 14 {
		t.Errorf("64-bit length + mask: %v", h)
	}
	if _, err := readFrame(bufio.NewReader(bytes.NewReader(frameHeader(true, opText, 100, false, [4]byte{}))), 10); err == nil {
		t.Error("a frame over the limit should fail")
	}
	if wsAccept("dGhlIHNhbXBsZSBub25jZQ==") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Error("wrong accept value for the RFC 6455 example")
	}
}

func TestReadMessageFragmentsAndPing(t *testing.T) {
	var in bytes.Buffer
	in.Write(append(frameHeader(false, opText, 3, false, [4]byte{}), "abc"...))
	in.Write(append(frameHeader(true, opPing, 2, false, [4]byte{}), "hi"...)) // ping between fragments
	in.Write(append(frameHeader(true, opCont, 3, false, [4]byte{}), "def"...))
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() { io.Copy(a, &in) }()
	got := make(chan wsFrame, 1)
	go func() { f, _ := readFrame(bufio.NewReader(a), 100); got <- f }()
	w := &wsConn{c: b, r: bufio.NewReader(b)}
	op, msg, err := w.readMessage()
	if err != nil || op != opText || string(msg) != "abcdef" {
		t.Fatalf("joining fragments: %v %q %v", op, msg, err)
	}
	if f := <-got; f.op != opPong || string(f.payload) != "hi" {
		t.Errorf("should answer with a pong: %+v", f)
	}
}
