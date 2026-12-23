# wingrid design

For usage see [usage.md](usage.md), for the control API [http-api.md](http-api.md). This document describes the structure, the rules and the reasons behind them. Measured facts come from Windows 11 with Chrome 154–159 and, in the macOS section, from macOS 26 with Chrome 159. Unless stated otherwise, the text describes Windows; [macOS](#macos) lists what is different there.

## Structure

`wingrid serve` is the background process (package `internal/serve`). It owns all state: instances, slots, the queue, locks and leases. The other subcommands are HTTP clients of it; `monitors`, `slots`, `free`, `windows`, `status` and `version` also work locally when it is not running.

```
CDP client ──HTTP/WebSocket──> proxy 127.0.0.1:9533+ ──pipe──> Chrome
CLI / program ──HTTP──> control API 127.0.0.1:9530 ──> serve ──Win32──> windows, monitors, tray
```

| Package | Responsibility |
|---|---|
| main | The command line: usage and subcommands |
| `internal/serve` | The background process: control API routes, starting, placing and closing instances, allocation, monitor changes, cleanup, tray data |
| `internal/config` | `config.json` and the environment variables of a development instance |
| `internal/instance` | Port range, mapping of ports to profile directories, recognizing instances by command line (pure logic) |
| `internal/geom` | Monitors, slots, viewports, occupancy (pure logic) |
| `internal/layout` | Reassigns instances to slots after a monitor is yielded or changes (pure logic) |
| `internal/alloc` | Plans queued requests by slot count and refresh rate (pure logic) |
| `internal/state` | Registrations, locks, events, idle tracking; saves the persisted part to `state.json` |
| `internal/lease` | Lease expiry, renewal, close retries and receipts (pure logic) |
| `internal/api` | Types, server and client of the control API |
| `internal/cdpproxy` | CDP proxy: many clients share one pipe; commands that would steal focus or open windows are rewritten or refused |
| `internal/chromeproc` | Starts Chrome, passes the pipe handles, converts the initial position |
| `internal/winmgr` | Lists and places windows, watches and restores the foreground, auto-restore, stacking of popup windows |
| `internal/syswatch` | Session lock and screen off, keep-awake |
| `internal/measure` | GPU counters and per-process audio recording |
| `internal/ui` | Tray icon, popup panel, menu, dialogs |
| `internal/osutil` | Data directory, opening files, starting a process detached from the foreground, display language, rotating log |
| `internal/mac` | System calls of macOS (Cocoa, IOKit), used by the `*_darwin.go` files; the only package with cgo |
| `internal/i18n` | English and Chinese versions of user-visible text |

### Supporting another system

System-specific code lives in `*_windows.go` and `*_darwin.go`. The `*_other.go` files of the same packages are stubs with the same functions; `measure` also uses them on macOS. To support another system, implement `chromeproc`, `winmgr`, `syswatch`, `measure`, `ui` and `osutil` for it and narrow the build constraints of `_other.go`. No other file makes system calls.

The macOS files need cgo and therefore a Mac to build. A build for macOS without cgo contains the stubs and only prints an error.

### Text

User-visible text is written in both languages at the place of use, `i18n.T("English", "中文")`; log lines and comments are English only. `i18n_test.go` checks that no text is left untranslated and that the format verbs of both versions match. The logic must never depend on displayed text.

## Not stealing focus

- Chrome is started with `--remote-debugging-pipe` and opens no TCP debugging port, so the proxy is the only way in. The proxy answers `Page.bringToFront`, `Target.activateTarget`, `/json/activate` and window-moving `Browser.setWindowBounds` with success without forwarding them, refuses commands that open other windows or bypass the proxy, and turns on focus emulation so that every page believes it is focused.
- An intermediate process starts serve outside the process tree of the user's foreground program, so Chrome has no right to take the foreground. As soon as a window appears it gets `WS_EX_NOACTIVATE` and is placed without activation.
- The foreground window is remembered before starting, placing or restoring. It is given back only if an instance window really took the foreground, to the last user window before that. If the user clicked the instance window or its taskbar button, nothing is given back.
- Whether it was the user is decided from the position and time of recent button presses recorded by a low-level mouse hook. Movements and injected clicks do not count. The results are `focus:user-click`, `focus:user-taskbar`, `focus:user-shell`, `focus:returned` (the foreground was given back after a dialog of wingrid) and `focus:transient`; anything else is `focus:foreground` and triggers a notification.
- After about 200 seconds without user input the foreground lock of Windows times out and a page script could still take the foreground. This is recorded and reported.

## macOS

What is different from the rest of this document:

- **Starting**: a Chrome that opens a window at startup always takes the foreground. So it is started with `--no-startup-window`, and `chromeproc.Launch` creates the window over the pipe with `Target.createTarget` and `background: true`, which does not activate the app. The result is a normal window with a tab strip, 87 points higher than the page and at least 500 × 375 points large.
- **Coordinates** are points (`geom.UsePoints`), and one point is one CSS pixel whatever `scale` is. `scale` still determines the pixels of a screenshot.
- **Moving windows** of another program needs the accessibility permission, so the windows of an instance are listed and moved over its CDP connection (`winmgr.Attach`, `browserwin.go`). Tracking reads them every 500 ms instead of using events.
- **Foreground**: macOS cannot stop a program from activating itself. The proxy blocks the CDP commands that would do it, and starting, placing, input and screenshots do not. What remains is a page that calls `window.open` or focuses such a window. serve is notified, and unless the user caused the change it activates the previous app again. Measured with 30 rounds of opening and focusing a window while typing 12 keys per second: the foreground was gone for 4 to 19 ms each time, and 1 of 769 keys was lost. None of 2735 keys was lost while the end-to-end test started and closed instances.
- **Who caused it** is decided without permissions by sampling the mouse button, Command and Tab every 25 ms: a click on the window or the Dock and Command+Tab are the user's. The Dock is recognized by the part of the screen outside the work area. A Dock that hides automatically has no such part; its window exists only while it is shown, so then a click near an edge counts.
- **Work area**: every instance adds an icon to the Dock, which changes its height by a few points. Changes up to 24 points are ignored (`steadyWork`), otherwise every start would lay out all slots again.
- **Closing the last window** does not end Chrome on macOS; serve then closes the browser.
- **Keychain**: `--use-mock-keychain` avoids the keychain dialog, which would take the foreground.
- **serve** runs the Cocoa event loop on the main thread (`osutil.RunMain`) as an app without a Dock icon, and turns off App Nap, which would slow down its timers.
- **Menu bar icon**: layout, menu and commands are the same code as on Windows; `internal/mac/ui_darwin.m` only draws the operations of the layout and shows the menu and the dialogs. The panel is a window that never becomes active, so it does not take the focus. The confirmation dialog does, and gives the foreground back when it closes. Notices are such panels too, because the notifications of the system are only available to app bundles.
- **Dialogs and the menu run their own event loop.** They are started from the run loop itself, not from a block of the main queue, which would hold up every other call to the main thread until they close. When serve exits, it ends them before it stops the main loop.

## Life of an instance

- serve holds the pipe. When serve exits or crashes, Chrome exits too; a new serve cannot take over old instances.
- After the start the GPU is checked: if WebGL, rasterization or compositing runs in software, the instance is closed with `start_failed`. Then only one blank tab is kept and the storage of `cleanOrigins` is cleared; `-keep-state` skips this.
- Every port has its own profile directory (9533 is `wingrid-chrome`, 9534 is `wingrid-chrome-2`). The range is always 32 ports; ports used by other programs are skipped.
- Closing sends `Browser.close` first and terminates through the process handle only after a timeout. Every operation by port checks the PID and the creation time of the process, so an instance that reused the port is never closed by mistake.
- Only the cleanup settings, the yielded monitors, the open primary monitor and the last Chrome version are persisted (`state.json`). Everything else ends with serve.

## Slots

- The work area of each monitor is divided into as many slots as can hold `viewport`, with a gap of 4 pixels (dropped if it would cost a slot). Landscape monitors are numbered first, then portrait ones, the primary monitor last, so opening it does not renumber the others.
- Viewport = (slot size − window frame) ÷ `scale`. The frame depends on `scale`; the formula is in `geom.FramePhysW` and the measurements in `view_test.go`.
- A slot is occupied when instance windows cover more than 10% of it. Ordinary windows only lower its priority: rendering, screenshots and recording were measured to be unaffected by a window on top.
- A window that leaves its slot, is minimized or maximized is put back after 2 seconds. While minimized, CDP keeps working but animation frames can be about 1 second apart, so a recording with such an event should be discarded.
- The primary monitor is yielded by default. Yielded and opened monitors are remembered by device instance, so they are recognized after a dock renumbers `DISPLAYn`.
- Monitor changes are found by polling about every 3 seconds and take effect after two equal samples; then the slots are laid out again. Instances that no longer fit stay where they are and wait.
- Every path that changes slots holds the same `layoutMu` while it takes a snapshot, plans and registers. `relayout_test.go` checks this statically.

### One scale for all

Instances are forced to `scale` with `--force-device-scale-factor`. When they followed the monitor, the same page differed in about 7% of its pixels between monitors with different scaling, and windows changed size back and forth during screenshots. With a fixed scale the pixels are identical.

With a forced scale Chrome converts the initial position in an unusual way: monitor sizes are divided twice, the offsets between monitors once. `chromeproc.ToDIP` reproduces this so that a window first appears on the right monitor. Otherwise Explorer puts its taskbar button on the primary monitor and never moves it. When the monitor differs before and after placing, `winmgr.PlaceWindow` registers the button again.

### Popup windows

Windows that a page opens with `window.open` are stacked in the slot of their instance and take no slot of their own. Developer tools, picture-in-picture and windows opened while auto-restore is paused belong to the user and are not moved. Ordinary windows have a minimum width; one that is wider than the slot extends to the side where it does not reach another monitor.

## Allocation and queue

- First come, first served. A request that cannot be served yet reserves the free slots of its target monitor, and later requests can only use other slots, so single requests cannot starve a group.
- `group` + `groupSize`: when all members have arrived they are placed on one monitor together. If a member cancels or times out, the whole group fails. A group name cannot be used again for 10 minutes; add a random part to it.
- If no monitor can satisfy a request it fails at once and says what would help, such as raising a refresh rate or reclaiming a monitor.

## Locks and recording

- `rec` is the recording lock with a capacity of `recordCapacity`. `units` is the number of recordings to reserve; 0 takes all. Any other name is a mutex; names consist of lowercase letters, digits, dots, underscores and hyphens.
- Locks are granted in order and released when the holder exits.
- The default of 2 was measured on one laptop, where whole segments were delayed and frames dropped from 3 recordings on. Measure your own machine.
- Animation timing is distorted while the session is locked or the screen is off. A request for `rec` then fails with `session_locked`. A lock already held is kept; the recorder should query `/events` at the start and at the end and discard the recording if `moved` is true.

## Cleanup

- **Automatic cleanup** closes instances whose tabs are all blank and that had no request for 30 minutes. Scope and time can be changed in the tray, and single instances can be kept. An instance is not closed while it has an operation running, while it holds the `rec` lock or while the user is looking at it.
- **`reap`** closes local instances that were started more than 2 hours ago or have been idle for 30 minutes. A threshold can only be raised or set to 0 (ignore this condition), so that instances in use are not closed by accident. The environment variable `WINGRID_IDLE` raises the default idle threshold.
- **Orphans**, whose pipe is broken so that nobody can control them, are closed by the next periodic check.
- **Leases** expire after 60 seconds without a renewal.

## Development

### Isolated development instance

These four variables start a second serve that does not touch the one in daily use. Set all of them or none; they must not overlap with the defaults:

| Variable | Example |
|---|---|
| `WINGRID_API` | `127.0.0.1:9620` |
| `WINGRID_PORT_MIN` | `9633` |
| `WINGRID_USERDIR_PREFIX` | `wg-dev` |
| `WINGRID_DIR` | absolute path |

`WINGRID_SLOTS=x,y,w,h[@DISPLAYn][;…]` sets the slots explicitly (physical pixels, points on macOS). On Windows, slots outside the screen disturb nobody, and screenshots still work; macOS moves such windows back onto the screen. From WSL, pass the variables with `WSLENV`. The instance has its own `config.json`, profiles, state and logs in `WINGRID_DIR`.

### Tests

- `check.sh` runs gofmt, `go vet` for the three systems and `go test ./...`, which tests the pure logic on any system.
- `*_windows_test.go` must run on Windows: use `go test ./...` there, or cross-compile the test programs and run them in the source directories.
- `*_darwin_test.go` must run on a Mac: use `./check.sh` there. A development instance must be started in the desktop session.
- `e2e/lease.mjs` (Node 22 or later) tests the whole lease flow. It connects to a development instance only and needs exactly two `WINGRID_SLOTS` on the same monitor.

### Build

`build.sh` builds the Windows version, and on a Mac the macOS version as well. It uses go-winres to compile the icons and the application manifest into `rsrc_windows_amd64.syso`, which is committed so that `go install` includes it. Without the manifest the task dialogs do not open. After changing an icon run `assets/build.sh`, then `build.sh`.

### Pointers passed to Win32

The address of a Go variable must be written directly in the call, `proc.Call(uintptr(unsafe.Pointer(&x)))`, or go through a wrapper marked `//go:uintptrescapes`. Do not store it as a `uintptr` first and do not pass it to `syscall.SyscallN`: the variable would stay on the goroutine stack, which may move when Windows calls back into Go, and Windows would write to freed memory. `syscall_args_test.go` checks this statically. Buffers that are written asynchronously belong on the process heap. `syscall.NewCallback` is never freed, so call it only once at package level.
