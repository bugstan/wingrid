#!/usr/bin/env bash
# Creates app.ico and tray.ico (committed; run only after changing an icon) from app.svg and tray.svg.
# Needs ImageMagick and rsvg-convert.
set -euo pipefail
cd "$(dirname "$0")"
command -v magick >/dev/null || { echo "missing ImageMagick (magick)" >&2; exit 1; }
command -v rsvg-convert >/dev/null || { echo "missing rsvg-convert (librsvg)" >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for name in app tray; do
  for size in 16 24 32 48 64 256; do
    rsvg-convert -w "$size" -h "$size" "$name.svg" -o "$work/$name-$size.png"
  done
  magick "$work/$name-16.png" "$work/$name-24.png" "$work/$name-32.png" "$work/$name-48.png" "$work/$name-64.png" "$work/$name-256.png" "$name.ico"
done
