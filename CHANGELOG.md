# Changelog

The format is based on [Keep a Changelog](https://keepachangelog.com/en/2.0.0/). Only changes that users notice are listed.

## [Unreleased]

## [0.2.0] - 2026-12-24

### Added

- macOS (tested on macOS 26), without GPU measurement and audio recording. See [Usage](docs/usage.md#macos).
- `wingrid version`, `/version` and `serve.log` show the version of wingrid. The command also works while the background process is not running.

### Fixed

- The tray menu could show the instances of an earlier moment when it was opened with a quick click.
- Closing a dialog of wingrid while an instance was the foreground window reported that the instance had come to the front.

## [0.1.0] - 2026-12-24

First version, for Windows 11.

### Added

- Instances of Chrome in a grid of slots on all monitors, without taking the keyboard focus.
- A CDP address with a random token for every instance.
- A queue for slots, groups on one monitor, a minimum refresh rate, locks and leases.
- Yielding and reclaiming monitors.
- Automatic cleanup of idle instances.
- GPU usage and audio recording of a single instance, and events that tell whether a recording was disturbed.
- Tray icon with a panel and a menu, in English and Chinese.
- Command line and HTTP API.

[Unreleased]: https://github.com/bugstan/wingrid/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/bugstan/wingrid/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/bugstan/wingrid/releases/tag/v0.1.0
