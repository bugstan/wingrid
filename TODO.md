# TODO

Work that is known and not done. Delete an item when it is finished and verified; decisions and their reasons belong in [docs/design.md](docs/design.md).

## macOS

- Find out whether a Chrome window can be started, moved and shown on macOS without taking the focus. Everything else depends on this.
- If it can, implement the system-specific packages as described in [Supporting another system](docs/design.md#supporting-another-system).

## Not verified yet

- Run it on Windows 10.
- Plug and unplug real monitors while instances are running. So far only unit tests cover this.
- Look at the tray menu and the dialogs in both languages. So far only their texts were checked.
- Run `check.sh` in Git Bash on Windows.
