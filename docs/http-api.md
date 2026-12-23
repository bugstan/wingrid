# HTTP API

The background process serves HTTP + JSON on `127.0.0.1:9530`; the command line is a client of it. Run `wingrid serve-start` first: it starts the background process, or does nothing if it is already running.

The types are in [internal/api/api.go](../internal/api/api.go), examples of requests and responses in [testdata/http-contract.json](../testdata/http-contract.json).

## Leases

Long-running programs should use a lease, so that their instances are closed when they crash:

1. `POST /start` with `{"owner":"my-app","lease":{"idleCleanup":true}}`. The response contains `cdpUrl`, `token` and `lease.id`.
2. `POST /renew` with `{"leaseId":"…"}` every 10 seconds, with the token in the header `X-Wingrid-Token`. After 60 seconds without a renewal the instance is closed.
3. `POST /stop` with `{"leaseId":"…"}` and the same header when done. It returns a receipt; repeated calls return the same one.

With `idleCleanup` the automatic cleanup may close the instance earlier if it is idle.

To get several instances on one monitor, send one `/start` for each with the same `group` and `groupSize`; use a new group name every time. `minRefreshHz` asks for a minimum refresh rate. [design.md](design.md#allocation-and-queue) has the rules of the queue.

## Requests

- Requests whose `Host` is not a loopback address or that carry an `Origin` get 403: any web page can send requests to loopback addresses, and global operations trust local callers.
- Requests are POST with a JSON body; the routes marked GET below also accept GET with query parameters.
- Decoding is strict: unknown fields, wrong types, trailing content and bodies over 1 MiB get 400.
- Operations with a `port` or `leaseId` need the token of the instance in the header `X-Wingrid-Token`. A wrong token gets 403, a vanished instance 410.

## Routes

| Route | Token | Purpose |
|---|---|---|
| `/start` | | Start an instance; waits until it is ready, in the queue if necessary |
| `/renew` | yes | Renew a lease |
| `/stop` | yes | Close an instance by `port` or `leaseId` and return the receipt |
| `/place` | with `port` | Put one instance into a slot, or all with `all` |
| `/hold`, `/release` | yes | Pause / resume auto-restore |
| `/hold-all`, `/release-all` | | The same for all instances |
| `/lock`, `/unlock` | yes | Take / release a lock |
| `/events` | yes | Window events since a time, and whether a recording is invalid |
| `/env` (GET) | yes | Shell lines that export the CDP address, port and token |
| `/keep` | yes | Exempt an instance from automatic cleanup |
| `/gpu`, `/audio`, `/audio-stop` | yes | Measure GPU usage, record audio |
| `/status` (GET) | | Monitors, slots, instances, locks and queue; `format=text` for readable text |
| `/slots` (GET) | | Slots and monitors |
| `/health`, `/version`, `/now` (GET) | | Whether serve runs, the versions of wingrid and Chrome, the current time in milliseconds |
| `/yield`, `/reclaim` | | Yield / reclaim a monitor |
| `/cleanup` | | Read or change the settings of automatic cleanup |
| `/reap` | | Close leftover instances |
| `/quit` | | End serve; needs `force` while instances are running |

A development instance also has `/debug/sysevent` and `/debug/tray`, which simulate system events and operate the tray for tests.

## Errors

Errors look like `{"error":"text","code":"machine code"}`. Clients should rely only on the status and `code`; the text follows the language of serve.

| HTTP | code |
|---|---|
| 400 | `bad_request` |
| 403 | `forbidden` |
| 405 | `bad_request` |
| 409 | `queue_timeout`, `alloc_failed`, `slot_busy`, `lock_timeout`, `units_mismatch`, `not_held`, `session_locked`, `conflict` |
| 410 | `instance_gone`, `lease_gone` |
| 500 | `internal` |
| 503 | `start_failed`, `close_unconfirmed`, `serve_quitting` |

- `closed` in the receipt of `/stop` is `normal`, `forced`, `already-exited`, `none` or `unknown`. Receipts are kept for 1 hour. An unknown lease returns `unknown`: leases live in memory only, and after a restart of serve the old instances are certainly closed.
- `close_unconfirmed` means that the exit was not confirmed in time. serve keeps retrying; call `/stop` again to query the result.
- A client leaves the queue of `/start` or `/lock` by disconnecting.
