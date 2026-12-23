package cdpproxy

// WebSocket (RFC 6455): handshake, fragmentation, masking, ping / pong, large messages. Standard library only.

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"

	"github.com/bugstan/wingrid/internal/i18n"
)

const (
	wsGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxWSMessage = 512 << 20 // limit per message (a base64 screenshot can be tens of MB)

	opCont, opText, opBinary = 0x0, 0x1, 0x2
	opClose, opPing, opPong  = 0x8, 0x9, 0xA
)

func wsAccept(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

type wsFrame struct {
	fin     bool
	op      byte
	payload []byte
}

// readFrame reads one frame (and unmasks it if masked).
func readFrame(r *bufio.Reader, limit int) (wsFrame, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return wsFrame{}, err
	}
	f := wsFrame{fin: h[0]&0x80 != 0, op: h[0] & 0x0F}
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return f, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return f, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > uint64(limit) {
		return f, fmt.Errorf(i18n.T("WebSocket frame too large: %d", "WebSocket 帧过大：%d"), n)
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(r, key[:]); err != nil {
			return f, err
		}
	}
	f.payload = make([]byte, n)
	if _, err := io.ReadFull(r, f.payload); err != nil {
		return f, err
	}
	if masked {
		maskBytes(f.payload, key)
	}
	return f, nil
}

func maskBytes(b []byte, key [4]byte) {
	for i := range b {
		b[i] ^= key[i&3]
	}
}

// frameHeader builds a frame header (followed by the masking key if mask is set).
func frameHeader(fin bool, op byte, n int, mask bool, key [4]byte) []byte {
	h := make([]byte, 0, 14)
	b0 := op
	if fin {
		b0 |= 0x80
	}
	h = append(h, b0)
	var m byte
	if mask {
		m = 0x80
	}
	switch {
	case n < 126:
		h = append(h, m|byte(n))
	case n <= 0xFFFF:
		h = append(h, m|126, byte(n>>8), byte(n))
	default:
		h = append(h, m|127)
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}
	if mask {
		h = append(h, key[:]...)
	}
	return h
}

// writeFrame writes a single unfragmented frame; the client direction (mask) is masked as RFC 6455 requires.
func writeFrame(w io.Writer, op byte, payload []byte, mask bool) error {
	var key [4]byte
	if mask {
		rand.Read(key[:])
		p := make([]byte, len(payload))
		copy(p, payload)
		maskBytes(p, key)
		payload = p
	}
	bufs := net.Buffers{frameHeader(true, op, len(payload), mask, key), payload}
	_, err := bufs.WriteTo(w)
	return err
}

// wsConn is one end of a WebSocket connection: reads messages (joins fragments, answers pings) and writes frames one at a time.
type wsConn struct {
	c    net.Conn
	r    *bufio.Reader
	mask bool // this end is the client (frames to the server must be masked)
	mu   sync.Mutex
}

func (w *wsConn) write(op byte, p []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return writeFrame(w.c, op, p, w.mask)
}

// readMessage reads one complete message; it answers pings with pongs, ignores pongs and returns opClose for a close frame.
func (w *wsConn) readMessage() (byte, []byte, error) {
	var op byte
	var buf []byte
	for {
		f, err := readFrame(w.r, maxWSMessage)
		if err != nil {
			return 0, nil, err
		}
		switch f.op {
		case opPing:
			if err := w.write(opPong, f.payload); err != nil {
				return 0, nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			return opClose, f.payload, nil
		case opCont:
			if buf == nil && op == 0 {
				return 0, nil, errors.New(i18n.T("continuation frame without a start frame", "没有起始帧的续帧"))
			}
			if len(buf)+len(f.payload) > maxWSMessage {
				return 0, nil, errors.New(i18n.T("WebSocket message too large", "WebSocket 消息过大"))
			}
			buf = append(buf, f.payload...)
		default:
			op, buf = f.op, f.payload
		}
		if f.fin {
			return op, buf, nil
		}
	}
}

// respond writes a complete HTTP response (the connection is not kept alive).
func respond(c net.Conn, status int, ctype string, body []byte) {
	r := &http.Response{StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, ContentLength: int64(len(body)), Close: true,
		Body: io.NopCloser(bytes.NewReader(body))}
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	r.Write(c)
}
