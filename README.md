# wingrid

English | [中文](README.zh-CN.md)

Run many Chrome windows on Windows in a tidy grid, one for each script or AI agent, **without losing your keyboard focus**.

[Usage](docs/usage.md) | [HTTP API](docs/http-api.md) | [Design](docs/design.md) | [Changelog](CHANGELOG.md) | [TODO](TODO.md)

<img src="assets/panel-en.png" width="400" alt="The panel of the tray icon">

- **Tidy grid**: every new instance gets a free slot on a monitor, and windows that are dragged away or minimized go back to it. Your primary monitor is left alone unless you open it.
- **No focus stealing**: starting instances, `window.focus()` in a page and `Page.bringToFront` over CDP all leave your foreground window alone.
- **One CDP address per instance**: works with Playwright, Puppeteer or any CDP client.
- **Made for many clients at once**: requests queue when no slot is free, recordings can take a lock, and forgotten instances are closed automatically.

Unlike headless mode, pages are rendered by the real GPU at the refresh rate of a real monitor.

## Requirements

- Windows 11 (Windows 10 is untested); macOS and Linux are not supported yet
- Google Chrome and a working GPU: instances that fall back to software rendering are refused

## Install

Download `wingrid.exe` from the [releases](https://github.com/bugstan/wingrid/releases/latest). It is not signed, so Windows may warn when you start it. Or install it with Go (version in `go.mod`):

```
go install github.com/bugstan/wingrid@latest
```

To build it yourself, clone the repository and run `./build.sh`, which writes `dist/wingrid.exe`. This also works on Linux, WSL and macOS; run the program from a local Windows disk.

## Quick start

With only one monitor, open it for wingrid first: `wingrid serve-start`, then `wingrid reclaim -monitor primary`.

```
wingrid start -owner demo
```

This starts the background process if necessary (its icon appears in the tray) and prints the new instance:

```json
{
  "port": 9533,
  "slot": 1,
  "token": "…",
  "cdpUrl": "http://127.0.0.1:9533/…",
  "version": "Chrome/…",
  "gpuDevice": "…"
}
```

Connect to `cdpUrl`:

```js
import { chromium } from 'playwright';

const browser = await chromium.connectOverCDP(cdpUrl);
const page = browser.contexts()[0].pages()[0]; // use the existing tab; new tabs are refused
await page.goto('https://example.com');
await page.screenshot({ path: 'shot.png' });
```

Close it when you are done, with the token of the instance:

```powershell
$env:WINGRID_TOKEN = "<token>"
wingrid stop -port 9533
```

[Usage](docs/usage.md) describes the other commands, the configuration and troubleshooting. Programs can use the [HTTP API](docs/http-api.md) directly.

## Security

wingrid listens on `127.0.0.1` only and refuses requests sent by web pages. Working with an instance needs its token, but listing instances, yielding monitors, cleaning up and quitting do not: every program on the computer can do that. Do not run it where you do not trust the other local users.

## Known limits

- CDP cannot open new tabs (`browser.newPage()` fails); use the existing one.
- All instances close when the background process exits.
- While the session is locked or the screen is off, pages are not rendered at a realistic pace.

## Development

After a change run `./check.sh` (on Windows in Git Bash). [Design](docs/design.md) explains the structure and how to test.

## License

[MIT](LICENSE)
