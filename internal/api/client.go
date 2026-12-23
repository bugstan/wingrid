package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// ErrNotRunning means that serve is not running (the control interface cannot be reached).
var ErrNotRunning = i18n.Error("serve is not running", "serve 没在运行")

// Client is a client of the control interface.
type Client struct {
	Token string // instance token
	Base  string // default http://<Addr>
}

func (c Client) base() string {
	if c.Base != "" {
		return c.Base
	}
	return "http://" + Addr
}

// Call sends a POST request; no time limit if timeout is 0 (/start, /lock and /audio can take long).
// resp: nil drops the result, *json.RawMessage gets it unchanged, *string gets the text.
func (c Client) Call(route string, req, resp any, timeout time.Duration) error {
	var body []byte
	if req != nil {
		var err error
		if body, err = json.Marshal(req); err != nil {
			return err
		}
	}
	hc := &http.Client{Timeout: timeout}
	reqHTTP, err := http.NewRequest(http.MethodPost, c.base()+route, bytes.NewReader(body))
	if err != nil {
		return err
	}
	reqHTTP.Header.Set("Content-Type", "application/json")
	reqHTTP.Header.Set("X-Wingrid-Token", c.Token)
	r, err := hc.Do(reqHTTP)
	if err != nil {
		return fmt.Errorf(i18n.T("%w: %v", "%w：%v"), ErrNotRunning, err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode >= 400 {
		var e Error
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf(i18n.T("%s: HTTP %d", "%s：HTTP %d"), route, r.StatusCode)
	}
	switch v := resp.(type) {
	case nil:
		return nil
	case *string:
		*v = string(b)
		return nil
	case *json.RawMessage:
		*v = append((*v)[:0], b...)
		return nil
	default:
		return json.Unmarshal(b, resp)
	}
}

// Health asks whether serve is running.
func (c Client) Health() (*Health, error) {
	var h Health
	if err := c.Call("/health", nil, &h, 2*time.Second); err != nil {
		return nil, err
	}
	return &h, nil
}

// Running reports whether serve is running.
func (c Client) Running() bool {
	h, err := c.Health()
	return err == nil && h.OK
}
