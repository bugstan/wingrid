package serve

// The routes of the control API.

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/measure"
	"github.com/bugstan/wingrid/internal/state"
)

func (s *server) routes() {
	s.api.Before = s.guardInstance
	h := s.api.Handle
	hc := s.api.HandleContext
	hc("/keep", func(ctx context.Context, b []byte) (any, error) {
		var r api.KeepReq
		if err := decodePort(b, &r); err != nil {
			return nil, err
		}
		if err := s.setKeepExpected(r.Port, r.Keep, identOf(ctx)); err != nil {
			return nil, err
		}
		return api.KeepResp{Port: r.Port, Keep: r.Keep}, nil
	})
	h("/cleanup", func(b []byte) (any, error) {
		var c state.CleanupConfig
		if err := api.Decode(b, &c); err != nil {
			return nil, err
		}
		if c.Mode != "" || c.Minutes != 0 {
			if err := s.setCleanup(c); err != nil {
				return nil, err
			}
		}
		return s.store.Copy().Cleanup, nil
	})
	h("/health", func(b []byte) (any, error) {
		return api.Health{OK: true, PID: uint32(os.Getpid()), StartedAt: s.startedAt, Build: s.build}, api.NoParams(b)
	})
	h("/now", func(b []byte) (any, error) { return strconv.FormatInt(nowMS(), 10) + "\n", api.NoParams(b) })
	// /start blocks until the instance is ready: with the request context, a caller that disconnects leaves the queue or has its started instance closed
	hc("/start", func(ctx context.Context, b []byte) (any, error) {
		var r api.StartReq
		if err := api.Decode(b, &r); err != nil {
			return nil, err
		}
		return s.startInstanceMode(ctx, r)
	})
	hc("/renew", s.renewRoute)
	hc("/stop", s.stopRoute)
	h("/place", func(b []byte) (any, error) {
		var r api.PlaceReq
		if err := api.Decode(b, &r); err != nil {
			return nil, err
		}
		if r.All {
			return s.placeAll(r.Dry)
		}
		if _, err := instance.UserDirName(r.Port); err != nil {
			return nil, api.BadRequest("%v", err)
		}
		return s.place(r.Port, r.Slot, r.Owner)
	})
	for _, route := range []string{"/hold", "/release"} {
		hold := route == "/hold"
		h(route, func(b []byte) (any, error) {
			var r api.PortReq
			if err := decodePort(b, &r); err != nil {
				return nil, err
			}
			return s.setHold(r.Port, hold)
		})
	}
	for route, hold := range map[string]bool{"/hold-all": true, "/release-all": false} {
		h(route, func(b []byte) (any, error) {
			if err := api.NoParams(b); err != nil {
				return nil, err
			}
			return s.holdAll(hold), nil
		})
	}
	hc("/lock", s.lockRoute)
	hc("/unlock", s.unlockRoute)
	h("/events", func(b []byte) (any, error) {
		var r api.EventsReq
		if err := decodePort(b, &r); err != nil {
			return nil, err
		}
		return s.events(r.Port, r.Since)
	})
	h("/status", func(b []byte) (any, error) {
		var r struct {
			Format string `json:"format"`
		}
		if err := api.Decode(b, &r); err != nil {
			return nil, err
		}
		st, err := s.status()
		if err != nil || r.Format != "text" {
			return st, err
		}
		return StatusText(*st), nil
	})
	hc("/env", func(ctx context.Context, b []byte) (any, error) {
		var r api.PortReq
		if err := decodePort(b, &r); err != nil {
			return nil, err
		}
		return LeaseEnvText(r.Port, identOf(ctx).token), nil
	})
	h("/reap", func(b []byte) (any, error) {
		var r api.ReapReq
		if err := api.Decode(b, &r); err != nil {
			return nil, err
		}
		return s.reap(r)
	})
	h("/yield", func(b []byte) (any, error) { return s.yieldRoute(b, true) })
	h("/reclaim", func(b []byte) (any, error) { return s.yieldRoute(b, false) })
	h("/gpu", func(b []byte) (any, error) {
		var r api.GPUReq
		if err := decodePort(b, &r); err != nil {
			return nil, err
		}
		pid, err := s.pidOf(r.Port)
		if err != nil {
			return nil, err
		}
		return measure.GPU(pid, max(r.Seconds, 1))
	})
	h("/audio", func(b []byte) (any, error) {
		var r api.AudioReq
		if err := decodePort(b, &r); err != nil {
			return nil, err
		}
		if r.Out == "" {
			return nil, api.BadRequest("%s", i18n.T("missing out (a Windows path)", "缺少 out（Windows 路径）"))
		}
		pid, err := s.pidOf(r.Port)
		if err != nil {
			return nil, err
		}
		stop, finish, err := s.beginAudio(r.Port)
		if err != nil {
			return nil, err
		}
		defer finish()
		return measure.RecordAudio(pid, r.Port, r.Out, r.Seconds, stop)
	})
	h("/audio-stop", func(b []byte) (any, error) {
		var r api.PortReq
		if err := decodePort(b, &r); err != nil {
			return nil, err
		}
		if err := s.stopAudio(r.Port); err != nil {
			return nil, err
		}
		return map[string]any{"port": r.Port, "stopped": true}, nil
	})
	h("/version", func(b []byte) (any, error) {
		if err := api.NoParams(b); err != nil {
			return nil, err
		}
		var last string
		s.store.View(func(st *state.State) { last = st.LastVersion })
		return map[string]any{"version": Version(), "build": s.build, "serveStartedAt": s.startedAt, "chrome": last}, nil
	})
	h("/quit", func(b []byte) (any, error) {
		var r api.QuitReq
		if err := api.Decode(b, &r); err != nil {
			return nil, err
		}
		if err := s.lifecycle.beginQuit(r.Force, func() error {
			// A failed snapshot must not pass as "no instances" (that once let serve quit and closed every agent's instances):
			// count the instances serve itself holds first, then consult the snapshot
			s.mu.Lock()
			n := len(s.live)
			s.mu.Unlock()
			snap, err := s.snapshot()
			if err != nil {
				return api.Conflict(i18n.T("cannot tell whether instances are running (%v), not quitting; add force to quit anyway", "无法确认是否有实例在运行（%v），不退出；确需退出加 force"), err)
			}
			if k := len(snap.InstancePIDs()); k > n {
				n = k
			}
			if n > 0 {
				return api.Conflict(i18n.T("%d instance(s) still running; they will close when serve quits. Add force to quit anyway", "还有 %d 个实例在运行，serve 退出时会随之关闭。确需退出加 force"), n)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.logf("quit requested (force=%v)", r.Force)
		go func() { time.Sleep(200 * time.Millisecond); s.requestQuit() }()
		return map[string]any{"quitting": true, "pid": os.Getpid()}, nil
	})
	if config.Dev.Enabled {
		s.debugRoutes()
	}
	h("/slots", func(b []byte) (any, error) {
		if err := api.NoParams(b); err != nil {
			return nil, err
		}
		snap, err := s.snapshot()
		if err != nil {
			return nil, err
		}
		return map[string]any{"slots": snap.SlotStatuses(), "monitors": s.allocMonitors(snap), "notes": snap.Notes, "occupyRatio": geom.OccupyRatio}, nil
	})
}

// decodePort decodes the request and checks the port (instance.PortMin to PortMax, 9533 to 9564 by default).
func decodePort(b []byte, v any) error {
	if err := api.Decode(b, v); err != nil {
		return err
	}
	var p struct {
		Port int `json:"port"`
	}
	_ = json.Unmarshal(b, &p)
	if _, err := instance.UserDirName(p.Port); err != nil {
		return api.BadRequest("%v", err)
	}
	return nil
}
