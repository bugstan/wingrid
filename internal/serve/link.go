package serve

// proxyLink: the CDP connection from serve to one Chrome instance, together with the public CDP proxy of that instance. Chrome runs with
// --remote-debugging-pipe and has no TCP debugging port; internal/cdpproxy uses the pipe as its upstream and serves the proxy on the public port.

import (
	"crypto/rand"
	"fmt"

	"github.com/bugstan/wingrid/internal/state"

	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// proxyLink is a connection through internal/cdpproxy with the CDP pipe of Chrome as its upstream. serve uses the proxy's own session
// (not rewritten, not counted as a client) for cleanup, the GPU check and reading the version.
type proxyLink struct {
	p   *cdpproxy.Proxy
	pid uint32
}

func (l *proxyLink) Version() (string, error) {
	var v struct {
		Product string `json:"product"`
	}
	err := l.p.Session().Call("Browser.getVersion", map[string]any{}, &v)
	return v.Product, err
}

func (l *proxyLink) GPUCheck() (bool, string, string, error) { return cdpproxy.GPUCheck(l.p.Session()) }

// Clean, see cdpproxy.CleanInstance: keep one about:blank page (the initial page of the app window navigates there); with clearStorage also close the other tabs and clear the storage of cleanOrigins.
func (l *proxyLink) Clean(clearStorage bool) (int, error) {
	return cdpproxy.CleanInstance(l.p.Session(), clearStorage)
}

// RequestClose only asks the browser to exit normally; the proxy and its clients stay until the upstream disconnects.
func (l *proxyLink) RequestClose() error { return l.p.RequestBrowserClose() }

func (l *proxyLink) Close() {
	winmgr.Detach(l.pid)
	l.p.Close()
}

// Done is closed when the upstream disconnects (Chrome closed the pipe or exited) or the proxy is closed.
func (l *proxyLink) Done() <-chan struct{} { return l.p.Done() }

// openPipeLink opens the proxy on the public port with the CDP pipe of Chrome as its upstream.
func openPipeLink(port int, proc *chromeproc.Process, logf func(string, ...any), note func(kind, action string)) (*proxyLink, error) {
	p, err := cdpproxy.Start(cdpproxy.Options{
		Token:  rand.Text(),
		Listen: fmt.Sprintf("127.0.0.1:%d", port),
		Up:     cdpproxy.PipeUpstream(proc.Pipe),
		OnNote: func(n cdpproxy.Note) { note(n.Kind(), n.Action) },
		Logf:   logf,
	})
	if err != nil {
		return nil, fmt.Errorf(i18n.T("CDP proxy on port %d failed to start: %w", "端口 %d 的 CDP 代理启动失败：%w"), port, err)
	}
	return &proxyLink{p: p, pid: proc.PID}, nil
}

// Pages samples through the internal session, so the periodic check of serve does not count as an external request.
func (l *proxyLink) Pages() ([]state.Page, error) {
	var r struct {
		TargetInfos []cdpproxy.TargetInfo `json:"targetInfos"`
	}
	if err := l.p.Session().Call("Target.getTargets", nil, &r); err != nil {
		return nil, err
	}
	pages := []state.Page{}
	for _, t := range r.TargetInfos {
		pages = append(pages, state.Page{Type: t.Type, URL: t.URL, Title: t.Title})
	}
	return pages, nil
}
