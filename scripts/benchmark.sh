#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP_DIR=""
if [ -z "${GO_DJPEG:-}" ]; then
  TMP_DIR="$(mktemp -d)"
  trap 'rm -rf -- "$TMP_DIR"' EXIT
  GO_DJPEG="$TMP_DIR/djpeg"
fi

go build -o "$GO_DJPEG" "$ROOT/cmd/djpeg"
"$ROOT/scripts/perf_compare.py" --go-djpeg "$GO_DJPEG" "$@"
