#!/usr/bin/env bash
# Runs all checks that do not need Windows: formatting, vet for the three systems, tests. Works on Linux, WSL, macOS and Git Bash.
# The macOS version is checked only on a Mac: it needs cgo, and elsewhere vet sees the stubs.
set -euo pipefail
cd "$(dirname "$0")"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
  printf 'not formatted with gofmt:\n%s\n' "$unformatted" >&2
  exit 1
fi
for os in linux windows darwin; do
  GOOS=$os go vet ./...
done
go test ./...
