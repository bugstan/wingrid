package serve

import (
	"sync"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
)

// lifecycle serializes registering starts and the quit check; once the check has passed, new starts are refused at once.
type lifecycle struct {
	mu       sync.Mutex
	starting int // number of requests queued or starting (queuing no longer holds the start lock, so there can be several)
	stopping bool
}

func (l *lifecycle) beginStart() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopping {
		return api.Fail(503, api.CodeServeQuitting, "%s", i18n.T("serve is quitting, cannot start a new instance", "serve 正在退出，不能启动新实例"))
	}
	l.starting++
	return nil
}

func (l *lifecycle) endStart() {
	l.mu.Lock()
	l.starting--
	l.mu.Unlock()
}

func (l *lifecycle) beginQuit(force bool, check func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !force {
		if l.starting > 0 {
			return api.Conflict("%s", i18n.T("instances are starting or queued, not quitting; add force to quit anyway", "有实例正在启动或排队，不退出；确需退出加 force"))
		}
		if err := check(); err != nil {
			return err
		}
	}
	l.stopping = true
	return nil
}
