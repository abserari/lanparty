#!/usr/bin/env bash
set -euo pipefail

OUT_DIR="${1:-_site}"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR/gui-demo"

# Copy static documentation site (including .nojekyll and docs/gui-demo/mock-wails.js)
cp -R "$ROOT_DIR/docs/." "$OUT_DIR/"

# Sync the REAL Desktop GUI frontend assets directly from cmd/gui/frontend/dist/
cp -R "$ROOT_DIR/cmd/gui/frontend/dist/." "$OUT_DIR/gui-demo/"

# Inject mock-wails.js ahead of ui-kit.js so the real GUI runs interactively in browsers
python3 - "$OUT_DIR/gui-demo/index.html" <<'PY'
import sys
path = sys.argv[1]
with open(path, 'r', encoding='utf-8') as f:
    html = f.read()
marker = '<script src="ui-kit.js">'
inject = '<script src="mock-wails.js"></script>\n  ' + marker
if 'mock-wails.js' not in html:
    if marker not in html:
        raise SystemExit(f"Expected marker {marker!r} not found in {path}")
    html = html.replace(marker, inject, 1)
    with open(path, 'w', encoding='utf-8') as f:
        f.write(html)
PY

echo "Built GitHub Pages site with live Desktop GUI preview in $OUT_DIR"
