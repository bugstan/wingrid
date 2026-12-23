#!/usr/bin/env bash
# Builds the Windows version: compiles the resources (icons and manifest) and writes dist/wingrid.exe. On a Mac it also builds the macOS
# version, dist/wingrid, which needs cgo (Xcode or the Command Line Tools).
# Runs on Linux, WSL, macOS or Git Bash and needs only Go. rsrc_windows_amd64.syso is committed so that "go install" includes
# the icons and the manifest; run this script and commit the result after changing the icons or winres/.
set -euo pipefail
cd "$(dirname "$0")"
go run github.com/tc-hib/go-winres@v0.3.3 make --in winres/winres.json --out rsrc --arch amd64
mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o dist/wingrid.exe .
echo "dist/wingrid.exe"
if [ "$(uname)" = Darwin ]; then
  CGO_ENABLED=1 go build -trimpath -ldflags='-s -w' -o dist/wingrid .
  echo "dist/wingrid"
fi
