package cdpproxy

// Upstream transport: one browser-level CDP connection to Chrome, the CDP pipe (--remote-debugging-pipe, messages separated by \x00).

import (
	"bufio"
	"io"
	"sync"
)

// Upstream is one browser-level CDP connection to Chrome. Send may be called concurrently; Recv is only called by the single read goroutine of the proxy.
type Upstream interface {
	Send(msg []byte) error
	Recv() ([]byte, error)
	Close() error
}

type pipeUp struct {
	rw  io.ReadWriteCloser
	r   *bufio.Reader
	wmu sync.Mutex
}

// PipeUpstream wraps Chrome's CDP pipe (chromeproc.Process.Pipe), messages separated by \x00. Close closes the pipe (Chrome then shuts the browser down normally).
func PipeUpstream(rw io.ReadWriteCloser) Upstream {
	return &pipeUp{rw: rw, r: bufio.NewReaderSize(rw, 1<<20)}
}

func (u *pipeUp) Send(msg []byte) error {
	u.wmu.Lock()
	defer u.wmu.Unlock()
	if _, err := u.rw.Write(msg); err != nil {
		return err
	}
	_, err := u.rw.Write([]byte{0})
	return err
}

func (u *pipeUp) Recv() ([]byte, error) {
	b, err := u.r.ReadBytes(0)
	if err != nil {
		if err == io.EOF && len(b) > 0 {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return b[:len(b)-1], nil
}

func (u *pipeUp) Close() error { return u.rw.Close() }
