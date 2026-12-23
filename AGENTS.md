# AGENTS.md

For AI coding assistants working in this repository. Where things are documented:

| File | Content |
|---|---|
| `README.md` | Introduction, installation, quick start. Keep it short: details go into `docs/` |
| [docs/usage.md](docs/usage.md) | Commands, configuration, files, troubleshooting |
| [docs/http-api.md](docs/http-api.md) | Leases, routes, error codes |
| [docs/design.md](docs/design.md) | Structure, rules and their reasons, testing |
| [CHANGELOG.md](CHANGELOG.md) | Changes that users notice; add them under `Unreleased` |
| [TODO.md](TODO.md) | Unfinished work only; delete finished items |

Rules:

- After a change run `./check.sh`; it must pass. For changes to `*_darwin.go` or `internal/mac` also run it on a Mac.
- No third-party Go dependencies.
- System calls only in `*_windows.go`, in `*_darwin.go` and in `internal/mac` (the only package with cgo), with a stub of the same name in the `*_other.go` of the package.
- Pass pointers to Win32 as described in [docs/design.md](docs/design.md#pointers-passed-to-win32).
- User-visible text needs English and Chinese through `internal/i18n`; comments and log lines are English.
- When the control API changes, update `internal/api`, `testdata/http-contract.json` and `docs/http-api.md`.
- Keep `README.md` / `README.zh-CN.md` and `docs/usage.md` / `docs/usage.zh-CN.md` in step.
- Code in `internal/serve` that changes slot registrations must hold `layoutMu`.
- Operations by port must check the PID and the creation time of the process.
- Tests must not connect to the default serve (9530). Use the isolated development instance from `docs/design.md`, on Windows with slots outside the screen.
- This repository is public: no user names, local paths, real monitor device IDs or tokens.
