package cdpproxy

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Token identifies this generation of the instance; it is not exposed in the status list.
func (p *Proxy) Token() string { return p.opt.Token }

func (p *Proxy) path(path string) string { return "/" + p.opt.Token + path }

func (p *Proxy) listEntry(t TargetInfo, host, revision string) map[string]string {
	m := ListEntry(t, host, revision)
	for _, key := range []string{"webSocketDebuggerUrl", "devtoolsFrontendUrl"} {
		m[key] = strings.Replace(m[key], host+"/devtools/", host+p.path("/devtools/"), 1)
	}
	return m
}

// BeginUse records an external request and protects the operation while it runs; the internal Session does not call it.
func (p *Proxy) BeginUse() (func(), error) {
	p.mu.Lock()
	if p.retiring || p.closed || p.err != nil {
		p.mu.Unlock()
		return nil, errors.New(i18n.T("instance is no longer valid, request a new one", "实例已失效，请重新申请"))
	}
	p.lastRequest = time.Now()
	p.active++
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			p.active--
			p.lastRequest = time.Now()
			p.mu.Unlock()
		})
	}, nil
}

// RetireIfIdle decides under the same lock that registers requests; once it succeeds, new requests are refused, so none can slip in between the final check and the close.
func (p *Proxy) RetireIfIdle(before time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.retiring || p.err != nil || p.active != 0 || len(p.pending) != 0 || p.lastRequest.After(before) {
		return false
	}
	p.retiring = true
	return true
}

// CancelRetire accepts requests again when the instance could not be closed, and restarts the idle timer.
func (p *Proxy) CancelRetire() {
	p.mu.Lock()
	p.retiring = false
	p.lastRequest = time.Now()
	p.mu.Unlock()
}

// ActivityView is a snapshot of external request activity; taking it does not count as activity.
type ActivityView struct {
	LastRequestAt int64
	Busy          bool
	Retiring      bool
	Unavailable   bool
}

func (p *Proxy) Activity() ActivityView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return ActivityView{LastRequestAt: p.lastRequest.UnixMilli(), Busy: p.active != 0 || len(p.pending) != 0, Retiring: p.retiring, Unavailable: p.closed || p.err != nil}
}
