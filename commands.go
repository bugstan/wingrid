package main

// The subcommands: managing serve, clients of the control API and read-only local queries.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/osutil"
	"github.com/bugstan/wingrid/internal/serve"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

var client = api.Client{Token: os.Getenv("WINGRID_TOKEN")}

// call calls the control API; when serve is not running the error says how to start it.
func call(route string, req any, timeout time.Duration) (any, error) {
	var raw json.RawMessage
	if err := client.Call(route, req, &raw, timeout); err != nil {
		if errors.Is(err, api.ErrNotRunning) {
			return nil, errors.New(i18n.T("serve is not running (start it with wingrid serve-start or start)", "serve 没在运行（用 wingrid serve-start 或 start 拉起）"))
		}
		return nil, err
	}
	return raw, nil
}

func run(cmd string, args []string) (any, error) {
	if !osutil.Supported {
		return nil, fmt.Errorf(i18n.T("this build does not run on %s: wingrid supports Windows and macOS (built on a Mac with cgo)", "这个程序不能在 %s 上运行：wingrid 支持 Windows 和 macOS（在 Mac 上启用 cgo 编译）"), runtime.GOOS)
	}
	winmgr.InitDPI()
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	port := func() *int {
		return fs.Int("port", 0, fmt.Sprintf(i18n.T("port (%d to %d)", "端口（%d～%d）"), instance.PortMin, instance.PortMax))
	}
	parse := func() error { return fs.Parse(args) }
	switch cmd {
	case "serve":
		return nil, osutil.RunMain(serve.Run)
	case "serve-spawn":
		// Intermediate process: starts serve detached from the console and exits at once, so serve's parent is not in the process chain of the foreground program
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return nil, osutil.SpawnDetached(exe, []string{exe, "serve"})
	case "serve-start":
		h, started, err := serve.Start()
		if err != nil {
			return nil, err
		}
		return map[string]any{"pid": h.PID, "started": started, "build": h.Build, "startedAt": h.StartedAt}, nil
	case "serve-stop":
		force := fs.Bool("force", false, i18n.T("exit even if instances are running", "有实例在运行也退出"))
		if err := parse(); err != nil {
			return nil, err
		}
		if !client.Running() {
			return map[string]any{"stopped": false}, nil
		}
		h, _ := client.Health()
		if _, err := call("/quit", api.QuitReq{Force: *force}, 5*time.Second); err != nil {
			return nil, err
		}
		for range 100 {
			if !client.Running() {
				return map[string]any{"stopped": true, "pid": h.PID}, nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return nil, fmt.Errorf(i18n.T("serve (PID %d) did not exit within 10 seconds", "serve（PID %d）10 秒内没有退出"), h.PID)
	case "start":
		var r api.StartReq
		var wait time.Duration
		fs.StringVar(&r.Owner, "owner", "", i18n.T("owner name (also used as the window name)", "使用者标识（同时用作窗口名）"))
		fs.StringVar(&r.Caller, "caller", "", i18n.T("description of the caller", "调用方说明"))
		fs.DurationVar(&wait, "wait", 0, i18n.T("how long to wait in the queue when everything is in use (0 for serve's default)", "资源全满时排队等待的时长（0 使用 serve 默认值）"))
		fs.BoolVar(&r.KeepState, "keep-state", false, i18n.T("skip the cleanup at startup", "跳过启动时清理"))
		fs.IntVar(&r.Slot, "slot", 0, i18n.T("use this slot", "指定格子"))
		fs.StringVar(&r.Group, "group", "", i18n.T("group name: once all -group-size requests of a group have arrived, they get slots on the same monitor", "组名：同组 -group-size 个申请聚齐后分到同一块显示器"))
		fs.IntVar(&r.GroupSize, "group-size", 0, i18n.T("number of instances in the group", "组内实例数"))
		fs.Float64Var(&r.MinRefreshHz, "min-refresh-hz", 0, i18n.T("minimum refresh rate of the monitor (0 for any)", "所在显示器的最低刷新率（0 不要求）"))
		if err := parse(); err != nil {
			return nil, err
		}
		r.WaitSec = int(wait / time.Second)
		if _, _, err := serve.Start(); err != nil {
			return nil, err
		}
		var resp api.StartResp
		if err := client.Call("/start", r, &resp, 0); err != nil {
			return nil, err
		}
		for _, m := range resp.Messages {
			fmt.Fprintln(os.Stderr, m)
		}
		return resp, nil
	case "stop":
		p := port()
		timeout := fs.Duration("timeout", 0, i18n.T("how long to wait for a normal exit (0 for serve's default)", "等待正常退出的时间（0 使用 serve 默认值）"))
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/stop", api.StopReq{Port: *p, TimeoutSec: int(*timeout / time.Second)}, 0)
	case "place":
		var r api.PlaceReq
		fs.IntVar(&r.Port, "port", 0, i18n.T("port", "端口"))
		fs.IntVar(&r.Slot, "slot", 0, i18n.T("slot", "格子"))
		fs.BoolVar(&r.All, "all", false, i18n.T("put all instances back into slots", "把所有实例重新排进格子"))
		fs.BoolVar(&r.Dry, "dry", false, i18n.T("with -all: only print the plan", "配合 -all：只输出计划"))
		fs.StringVar(&r.Owner, "owner", "", i18n.T("owner to record when adopting", "收编时记录的使用者"))
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/place", r, time.Minute)
	case "hold", "release":
		p := port()
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/"+cmd, api.PortReq{Port: *p}, 10*time.Second)
	case "hold-all", "release-all":
		return call("/"+cmd, nil, 10*time.Second)
	case "lock":
		var r api.LockReq
		var wait time.Duration
		fs.StringVar(&r.Name, "name", "", i18n.T("lock name: rec or a custom name", "锁名：rec / 自定义名"))
		fs.IntVar(&r.Port, "port", 0, i18n.T("port of the holder", "持有者端口"))
		fs.DurationVar(&wait, "wait", 0, i18n.T("maximum time to wait in the queue (0 for serve's default)", "排队等待的最长时间（0 使用 serve 默认值）"))
		fs.StringVar(&r.Owner, "owner", "", i18n.T("name of the holder", "持有者标识"))
		if err := parse(); err != nil {
			return nil, err
		}
		r.WaitSec = int(wait / time.Second)
		return call("/lock", r, 0)
	case "unlock":
		var r api.UnlockReq
		fs.StringVar(&r.Name, "name", "", i18n.T("lock name: rec or a custom name", "锁名：rec / 自定义名"))
		fs.IntVar(&r.Port, "port", 0, i18n.T("port of the holder", "持有者端口"))
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/unlock", r, 0)
	case "events":
		var r api.EventsReq
		fs.IntVar(&r.Port, "port", 0, i18n.T("port", "端口"))
		fs.Int64Var(&r.Since, "since", 0, i18n.T("start time (Unix milliseconds; get the Windows time with wingrid now)", "起始时刻（Unix 毫秒，用 wingrid now 取 Windows 侧时间）"))
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/events", r, 10*time.Second)
	case "env":
		p := port()
		if err := parse(); err != nil {
			return nil, err
		}
		if _, err := instance.UserDirName(*p); err != nil {
			return nil, err
		}
		var text string
		if err := client.Call("/env", api.PortReq{Port: *p}, &text, 5*time.Second); err != nil {
			return nil, err // never build an address from a dead token: it may already belong to another instance
		}
		return text, nil
	case "now":
		return fmt.Sprintf("%d\n", time.Now().UnixMilli()), nil
	case "reap":
		var r api.ReapReq
		fs.StringVar(&r.Older, "older", "", i18n.T("registered instances that started longer ago than this (default 2h; 0 to ignore the age, otherwise at least 2h)", "启动超过此时长的登记实例（缺省 2h；须为 0（不按时长）或不小于 2h）"))
		fs.StringVar(&r.Idle, "idle", "", i18n.T("instances idle for at least this long (default 30m; 0 to ignore idle time, otherwise at least 30m)", "空闲达到此时长的实例（缺省 30m；须为 0（不按空闲）或不小于 30m）"))
		fs.BoolVar(&r.Dry, "dry", false, i18n.T("only print the instances to reap", "只输出要回收的实例"))
		if err := parse(); err != nil {
			return nil, err
		}
		if _, _, err := state.ReapLimits(r.Older, r.Idle, 0); err != nil {
			return nil, usageError{err}
		}
		return call("/reap", r, 0)
	case "yield", "reclaim":
		m := fs.String("monitor", "", i18n.T("monitor: left / center / right (screen 1, screen 2, ... with more than 3 monitors), primary, a model (such as M27Q100) or DISPLAYn", "显示器：左屏 / 中屏 / 右屏（多于 3 块为屏 1、屏 2…）、主屏、型号（如 M27Q100）或 DISPLAYn"))
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/"+cmd, api.MonitorReq{Monitor: *m}, time.Minute)
	case "gpu":
		var r api.GPUReq
		fs.IntVar(&r.Port, "port", 0, i18n.T("port", "端口"))
		fs.IntVar(&r.Seconds, "seconds", 10, i18n.T("seconds to sample", "采样秒数"))
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/gpu", r, 0)
	case "audio":
		var r api.AudioReq
		fs.IntVar(&r.Port, "port", 0, i18n.T("port", "端口"))
		fs.StringVar(&r.Out, "out", "", i18n.T("WAV path (Windows path)", "WAV 路径（Windows 路径）"))
		fs.IntVar(&r.Seconds, "seconds", 0, i18n.T("seconds to record (0 to record until audio-stop, at most 1 hour)", "录制秒数（0 为直到 audio-stop，最长 1 小时）"))
		if err := parse(); err != nil {
			return nil, err
		}
		if abs, err := filepath.Abs(r.Out); err == nil {
			r.Out = abs
		}
		return call("/audio", r, 0)
	case "audio-stop":
		p := port()
		if err := parse(); err != nil {
			return nil, err
		}
		return call("/audio-stop", api.PortReq{Port: *p}, 10*time.Second)
	case "version":
		var raw json.RawMessage
		err := client.Call("/version", nil, &raw, 5*time.Second)
		if errors.Is(err, api.ErrNotRunning) {
			return map[string]any{"version": serve.Version()}, nil
		}
		return raw, err
	case "status":
		text := fs.Bool("text", false, i18n.T("print readable text", "输出人读文本"))
		if err := parse(); err != nil {
			return nil, err
		}
		var st serve.StatusView
		if err := client.Call("/status", nil, &st, 30*time.Second); err != nil {
			if !errors.Is(err, api.ErrNotRunning) {
				return nil, err
			}
			local, err := serve.LocalStatus()
			if err != nil {
				return nil, err
			}
			st = *local
		}
		if *text {
			return serve.StatusText(st), nil
		}
		return st, nil
	case "monitors":
		return winmgr.ListMonitors()
	case "slots", "free":
		return serve.LocalSlots(cmd == "free")
	case "windows":
		all := fs.Bool("all", false, i18n.T("also list excluded windows (with the reason)", "同时列出被排除的窗口（附原因）"))
		if err := parse(); err != nil {
			return nil, err
		}
		return serve.LocalWindows(*all)
	case "proc-chain":
		pid := fs.Int("pid", 0, i18n.T("process PID (default: serve)", "进程 PID（缺省 serve）"))
		if err := parse(); err != nil {
			return nil, err
		}
		if *pid == 0 {
			h, err := client.Health()
			if err != nil {
				return nil, err
			}
			*pid = int(h.PID)
		}
		return winmgr.ProcChain(uint32(*pid)), nil
	case "-h", "--help", "help":
		fmt.Fprint(os.Stderr, usage())
		return nil, nil
	}
	fmt.Fprint(os.Stderr, usage())
	return nil, fmt.Errorf(i18n.T("unknown command: %s", "未知子命令：%s"), cmd)
}
