#!/usr/bin/env bash
# Build the extension program for each platform into bin/session-handoff-<os>-<arch> (static, no cgo, so a binary
# built on a Mac runs on the Ubuntu hub). PLATFORMS="linux-amd64 darwin-arm64" limits the set; the default is every
# platform persona-extension.json names a program for.
set -euo pipefail
cd "$(dirname "$0")/.."
PLATFORMS="${PLATFORMS:-linux-amd64 linux-arm64 darwin-amd64 darwin-arm64}"
mkdir -p bin
for p in $PLATFORMS; do
  os="${p%-*}"; arch="${p#*-}"
  out="bin/session-handoff-$p"
  echo "build $out"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "-s -w" -o "$out" .
done
