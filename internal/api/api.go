// Package api is the control interface of serve: HTTP + JSON on Addr (127.0.0.1:9530 for the default instance), bound to loopback only.
// Operations on an instance need X-Wingrid-Token; global management trusts local callers.
// Requests are POST with JSON (/status, /slots, /env, /health, /now and /version also accept GET with query parameters); requests from web pages
// are always refused (see checkCaller). Decoding is strict: unknown fields, wrong types, extra content after the JSON and bodies over 1 MiB all
// get 400. Errors are HTTP 4xx / 5xx with {"error": "readable text", "code": "machine code"} (see Error).
// Long-running clients can manage instances with service leases through /start (with lease), /renew and /stop: if the client dies or stops
// renewing, the instance is closed automatically.
// The wingrid.exe subcommands use the Client of this package.
package api

// DefaultAddr is the control interface address of the default instance.
const DefaultAddr = "127.0.0.1:9530"

// Addr is the control interface address in effect (serve listens on it and clients use it); for a development instance internal/config sets it from WINGRID_API at startup.
var Addr = DefaultAddr

// ---------- requests ----------

// StartReq is /start: start an instance (serve assigns the port and the slot, and queues the request when resources are full).
type StartReq struct {
	Owner     string `json:"owner,omitempty"`     // owner (also the window name; a default name with the port is used when empty)
	Caller    string `json:"caller,omitempty"`    // description of the caller (recorded as the owner if no owner is given)
	WaitSec   int    `json:"waitSec,omitempty"`   // seconds to wait in the queue when all ports or slots are taken (0 means 300)
	KeepState bool   `json:"keepState,omitempty"` // skip the startup cleanup
	Slot      int    `json:"slot,omitempty"`      // a specific slot (must be free; no queueing; cannot be combined with group or lease)
	// Allocation constraints (see docs/design.md): once the GroupSize requests of a Group have all arrived, they get slots on the same monitor;
	// MinRefreshHz is the lowest refresh rate of that monitor (0: no requirement). Fails at once if no connected monitor can satisfy them.
	Group        string  `json:"group,omitempty"`
	GroupSize    int     `json:"groupSize,omitempty"`
	MinRefreshHz float64 `json:"minRefreshHz,omitempty"`
	// A non-empty Lease requests a service lease (registered as LeaseMode=service; needs an owner): the response has the lease id, and the instance is closed unless /renew is called within 60 seconds.
	Lease *LeaseReq `json:"lease,omitempty"`
}

// LeaseReq holds the service lease parameters of /start.
type LeaseReq struct {
	IdleCleanup bool `json:"idleCleanup"` // the tray cleanup of blank / idle instances may close it early (still through the lease close, with a receipt)
}

// LeaseGrant is the lease granted by /start.
type LeaseGrant struct {
	ID    string `json:"id"`
	TTLMs int64  `json:"ttlMs"`
}

// RenewReq is /renew: renew one lease (the header must have the X-Wingrid-Token of that instance).
type RenewReq struct {
	LeaseID string `json:"leaseId"`
}

// RenewResp is the result of /renew.
type RenewResp struct {
	LeaseID string `json:"leaseId"`
	TTLMs   int64  `json:"ttlMs"`
}

// StopReq is /stop: either leaseId or port; timeoutSec is how many seconds to wait for a normal close (0-60, 0 means 10) before the process is killed.
type StopReq struct {
	LeaseID    string `json:"leaseId,omitempty"`
	Port       int    `json:"port,omitempty"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
}

// Display describes the monitor of an instance (results of /start and /events).
// Device / RefreshHz / Scale / Adapter / Output are the current settings of the slot's monitor; WindowDevice is the monitor that the window actually
// overlaps most (different from Device if the window was moved to another monitor, empty if it is minimized or off-screen).
type Display struct {
	Slot         int     `json:"slot"`
	Device       string  `json:"device"`
	RefreshHz    float64 `json:"refreshHz"`
	Scale        float64 `json:"scale"`
	Adapter      string  `json:"adapter,omitempty"`
	Output       string  `json:"output,omitempty"`
	Name         string  `json:"name,omitempty"`
	WindowDevice string  `json:"windowDevice,omitempty"`
}

// Session is the live state of the Windows session at the time of the query (session in /events and /status). Locked follows the lock / unlock
// notifications received by serve (if the session was locked before serve started, the WTSQuerySessionInformation query at startup tells);
// ScreenOff follows the latest monitor power notification (dimming does not count).
// While the session is locked or the screen is off, vertical sync does not work and recording timing does not reflect real display; /events also reports moved as true if either is true.
// The response has no session if the system event listener could not start (state unknown).
type Session struct {
	Locked    bool `json:"locked"`
	ScreenOff bool `json:"screenOff"`
}

// PortReq is a request with only a port: /hold, /release, /env, /audio-stop.
type PortReq struct {
	Port int `json:"port"`
}

// PlaceReq is /place: put an instance into a slot (adopting an old instance); with all, put all instance windows back into slots.
type PlaceReq struct {
	Port  int    `json:"port,omitempty"`
	Slot  int    `json:"slot,omitempty"`
	All   bool   `json:"all,omitempty"`
	Dry   bool   `json:"dry,omitempty"`
	Owner string `json:"owner,omitempty"`
}

// LockReq is /lock: the lock name is rec or a custom name.
type LockReq struct {
	Units   int    `json:"units,omitempty"` // rec: 0 to the recording capacity (0 takes the whole pool); other locks: 0-1
	Name    string `json:"name"`
	Port    int    `json:"port"`
	WaitSec int    `json:"waitSec,omitempty"` // seconds to wait in the queue (0-3600, 0 means 600)
	Owner   string `json:"owner,omitempty"`
}

// UnlockReq is /unlock.
type UnlockReq struct {
	Name string `json:"name"`
	Port int    `json:"port"`
}

// EventsReq is /events: events of the instance's windows after since (Unix milliseconds on the Windows side, from /now).
type EventsReq struct {
	Port  int   `json:"port"`
	Since int64 `json:"since"`
}

// ReapReq is /reap: durations in Go format (2h, 30m, 90s). older must be 0 (ignore age) or at least 2h, idle must be 0 (ignore idle time) or
// at least 30m; anything else gets 400 (state.ReapLimits).
type ReapReq struct {
	Older string `json:"older,omitempty"` // default 2h
	Idle  string `json:"idle,omitempty"`  // default 30m (WINGRID_IDLE if that is longer)
	Dry   bool   `json:"dry,omitempty"`
}

// MonitorReq is /yield and /reclaim: a monitor name, which can be a position (left / center / right, or screen 1, screen 2 and so on with more than 3 monitors),
// primary, a model (EDID model or vendor code, such as M27Q100) or a device name DISPLAYn (geom.ResolveMonitor).
type MonitorReq struct {
	Monitor string `json:"monitor"`
}

// GPUReq is /gpu.
type GPUReq struct {
	Port    int `json:"port"`
	Seconds int `json:"seconds,omitempty"` // default 10
}

// AudioReq is /audio: out is a Windows path (convert it with wslpath -w in a shell); with seconds 0 it records until /audio-stop (at most 1 hour).
type AudioReq struct {
	Port    int    `json:"port"`
	Out     string `json:"out"`
	Seconds int    `json:"seconds,omitempty"`
}

// QuitReq is /quit: force is required while instances are running (in pipe mode the CDP channel of an instance breaks when serve exits, so the instance closes too).
type QuitReq struct {
	Force bool `json:"force,omitempty"`
}

// ---------- responses ----------

// Health is /health.
type Health struct {
	OK        bool   `json:"ok"`
	PID       uint32 `json:"pid"`
	StartedAt int64  `json:"startedAt"` // Unix milliseconds
	Build     string `json:"build"`     // build id of the exe (modification time)
}

// StartResp is the result of /start.
type StartResp struct {
	Port       int         `json:"port"`
	Slot       int         `json:"slot"`
	PID        uint32      `json:"pid"`
	Created    int64       `json:"created"` // process creation time (FILETIME)
	Token      string      `json:"token"`
	CDPURL     string      `json:"cdpUrl"`
	WindowName string      `json:"windowName"`
	Version    string      `json:"version"`
	GPUDevice  string      `json:"gpuDevice"`
	ClosedTabs int         `json:"closedTabs"`
	Cleaned    bool        `json:"cleaned"`
	Messages   []string    `json:"messages,omitempty"` // version upgrade hints and the like; the shell prints them to stderr
	Display    *Display    `json:"display,omitempty"`  // the monitor it is on
	Lease      *LeaseGrant `json:"lease,omitempty"`    // only if the request had lease
}

// StopResp is the result of /stop (the close receipt): closed is normal / forced / already-exited for lease instances and normal / forced / none for others;
// unknown only occurs with {leaseId} (no record of that lease, treated as closed). confirmedAt is when the exit was confirmed, in Unix milliseconds.
type StopResp struct {
	LeaseID     string `json:"leaseId,omitempty"`
	Port        int    `json:"port"`
	PID         uint32 `json:"pid"`
	Created     int64  `json:"created"`
	Closed      string `json:"closed"`
	ConfirmedAt int64  `json:"confirmedAt,omitempty"`
}

// LockResp is the result of /lock: holder is the owner recorded for this hold.
type LockResp struct {
	Lock     string `json:"lock"`
	Units    int    `json:"units"`
	Capacity int    `json:"capacity"`
	WaitedMs int64  `json:"waitedMs"`
	Holder   string `json:"holder"`
}

// UnlockResp is the result of /unlock: units is the number of units held before the release.
type UnlockResp struct {
	Lock     string `json:"lock"`
	Released bool   `json:"released"`
	Units    int    `json:"units"`
}

// Error is the response body of a failure: code is the machine code (Code* constants in server.go), error the readable text;
// 503 close_unconfirmed also has attempts and lastError.
type Error struct {
	Error     string `json:"error"`
	Code      string `json:"code"`
	Attempts  int    `json:"attempts,omitempty"`
	LastError string `json:"lastError,omitempty"`
}

// KeepReq is /keep: exempt a single instance from automatic cleanup.
type KeepReq struct {
	Port int  `json:"port"`
	Keep bool `json:"keep"`
}

// KeepResp is the result of /keep.
type KeepResp struct {
	Port int  `json:"port"`
	Keep bool `json:"keep"`
}
