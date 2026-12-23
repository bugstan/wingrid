# Usage

English | [中文](usage.zh-CN.md)

## Commands

Run `wingrid` without arguments for all commands and flags. Results are JSON on standard output.

| Command | What it does |
|---|---|
| `wingrid start -owner NAME` | Start an instance; waits in the queue when no slot is free |
| `wingrid stop -port N` | Close an instance |
| `wingrid status -text` | Show monitors, slots, instances and locks |
| `wingrid yield -monitor left` / `reclaim -monitor left` | Take a monitor back for yourself / give it to wingrid; the primary monitor is yielded by default |
| `wingrid hold -port N` / `release -port N` | Pause / resume putting the window back into its slot |
| `wingrid lock -name rec -port N` / `unlock` | Take / release a lock |
| `wingrid events -port N -since MS` | Whether the window was disturbed or the session locked since then (take the time before recording with `wingrid now`); discard a recording when `moved` is true |
| `wingrid env -port N` | Print shell lines (bash) that set `WINGRID_CDP_URL`, `WINGRID_PORT` and `WINGRID_TOKEN` |
| `wingrid gpu -port N` / `audio -port N -out a.wav` | Measure GPU usage / record audio (Windows only) |
| `wingrid reap` | Close leftover instances |
| `wingrid version` | Show the versions of wingrid and Chrome |
| `wingrid serve-stop` | Stop the background process (with `-force` if instances are running; they close with it) |

Commands for one instance (`-port N`) need its token in the environment variable `WINGRID_TOKEN`.

Monitors are named by position (`left`, `center`, `right`; with more than 3 monitors `screen 1`, `screen 2` and so on), `primary`, model or device name (`DISPLAY2`). `wingrid monitors` lists them.

## Configuration

The optional file is `config.json` in the [data directory](#files). Restart the background process after a change (`serve-stop`, then `serve-start`). Defaults:

```json
{
  "chromePath": "",
  "scale": 1.5,
  "viewport": { "width": 400, "height": 800 },
  "cleanOrigins": [],
  "recordCapacity": 2
}
```

| Field | Meaning |
|---|---|
| `chromePath` | Full path of `chrome.exe`, on macOS of the program inside the app (`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`); empty finds it automatically. Only Chrome is supported, not Edge or other file names |
| `scale` | Device scale factor of all instances (1–4), independent of the monitor's scaling, so that screenshots are the same on every monitor. If you emulate a viewport over CDP, use the same `deviceScaleFactor`, otherwise the window flickers on every screenshot |
| `viewport` | Smallest page size every slot must hold (CSS pixels, at least 200 wide and 100 high). The default height on macOS is 700, because the windows have a tab strip there and 800 would not fit on a MacBook. Smaller means more slots. A monitor that cannot hold one slot is not used |
| `cleanOrigins` | Origins whose cookies, localStorage and IndexedDB are cleared when an instance starts, such as `"http://localhost:3000"`. Other sites keep their logins and caches. Cookies are not separated by port, so cookies of other ports on the same host are cleared too |
| `recordCapacity` | How many recordings the `rec` lock admits at the same time (1–6) |

## Language

The interface is available in English and Chinese and follows the system language. The environment variable `WINGRID_LANG` (`en` or `zh`) overrides it.

## Files

Everything is in the data directory, `%LOCALAPPDATA%\wingrid` or on macOS `~/Library/Application Support/wingrid`:

| File | Content |
|---|---|
| `config.json` | Your configuration (optional) |
| `profiles` | Chrome profiles, one per port, reused. On macOS their cookies and saved passwords are not protected by the login keychain, so that starting an instance never opens a keychain dialog |
| `state.json` | Cleanup settings, yielded and opened monitors, last Chrome version |
| `serve.log` | Log of the background process (also: icon menu → Open log) |
| `serve-crash.log` | Output of a crash |

## macOS

- Run wingrid as the user who is logged in at the desktop, for example in Terminal. Over SSH it works only as that same user.
- It needs no permissions (accessibility, screen recording or input monitoring).
- The icon is in the menu bar. Rest the pointer on it for the panel, click it for the menu. When the menu bar is full, macOS hides icons; everything except the automatic cleanup settings and keeping an instance is also available on the command line. Notices appear at the top right of the screen for 8 seconds and are not kept in Notification Center.
- Sizes and positions are in points, not in physical pixels.
- Every instance has its own icon in the Dock. Clicking it or the window, or choosing it with Command+Tab, brings the instance to the front as usual.
- When a page opens a window with `window.open` or focuses it, macOS lets Chrome take the focus. wingrid gives it back within about 5 to 20 milliseconds; a key pressed at that moment can be lost.

## Using it from WSL

wingrid listens on `127.0.0.1` of Windows only, so WSL must run in mirrored networking mode (`networkingMode=mirrored` in `.wslconfig`). Run `wingrid.exe` from a local Windows disk, not from `\\wsl.localhost`, and pass environment variables on with `WSLENV`.

## Troubleshooting

Look at `serve.log` first.

| Problem | Reason and solution |
|---|---|
| `start` fails: no connected monitor can satisfy the request | The primary monitor gets no instances by default: open it with `wingrid reclaim -monitor primary`. The error message lists other ways. A monitor with 0 slots is too small for `viewport` |
| `start` fails: the port does not use the GPU | Chrome could not use the GPU. Check the graphics driver and that the session is not a virtual machine without a GPU |
| `browser.newPage()` fails | An instance has only one tab. Use the existing page, `browser.contexts()[0].pages()[0]`; windows that a page opens with `window.open` are stacked in the same slot |
| The window flickers on every screenshot | The emulated `deviceScaleFactor` differs from `scale` |
| A command answers 403 | `WINGRID_TOKEN` is missing or belongs to another instance |
| The `rec` lock is refused | The session is locked or the screen is off |
| `start` fails on macOS: no display found | wingrid runs as a user who is not logged in at the desktop. Run `serve-stop`, log in on the Mac, then start it as that user |
| An instance window came to the front | Clicking it or its taskbar button or Dock icon does that on purpose. Otherwise wingrid shows a notice and `serve.log` has the details |
