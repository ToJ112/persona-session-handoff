#!/usr/bin/env bash
# Build and pack the extension: dist/session-handoff-<version>.tar.gz (all platforms, the file `personad extension
# install` takes) and dist/session-handoff-<version>-linux-amd64.tar.gz (only the Ubuntu hub's program, smaller).
# Prints the sha256 of each. `personad extension pack` produces an equivalent package if you have it; this script
# needs only bash, go, tar and a sha256 tool.
set -euo pipefail
cd "$(dirname "$0")/.."
version="$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' persona-extension.json | head -1)"
[ -n "$version" ] || { echo "no version in persona-extension.json" >&2; exit 1; }
sha() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi; }
export COPYFILE_DISABLE=1 # no macOS ._* files in the archive

pack() { # pack <name> <platforms...>
  local name="$1"; shift
  local stage; stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN
  local root="$stage/session-handoff"
  mkdir -p "$root/bin" "$root/l10n"
  PLATFORMS="$*" ./scripts/build.sh >&2
  for p in "$@"; do cp "bin/session-handoff-$p" "$root/bin/"; done
  cp persona-extension.json "$root/persona-extension.json"
  cp persona-extension.json "$root/persona-plugin.json" # the name hubs from before the rename read
  cp l10n/*.json "$root/l10n/"
  cp README.md "$root/"
  mkdir -p dist
  tar -C "$stage" -czf "dist/$name.tar.gz" session-handoff
  sha "dist/$name.tar.gz"
}

pack "session-handoff-$version" linux-amd64 linux-arm64 darwin-amd64 darwin-arm64
pack "session-handoff-$version-linux-amd64" linux-amd64
pack "session-handoff-$version-darwin-arm64" darwin-arm64
