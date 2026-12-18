#!/usr/bin/env bash
# Build a private lab package without overwriting the ordinary embedded UI.
set -euo pipefail
umask 077
test "$(id -u)" != 0
test "$(uname -sm)" = "Linux x86_64"
out=$(realpath -m "${1:?provide a new package directory}")
mkdir -m 700 "$out"
cd "$(dirname "$0")/../.."
stage=$(mktemp -d "$out/.build.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT
cp -R cmd internal manifests go.mod go.sum ui.go "$stage/"
node_modules/.bin/vite build --outDir "$stage/dist" --mode qa8
python3 - "$stage/dist" <<'PY'
from pathlib import Path
import sys
root = Path(sys.argv[1])
index = root / 'index.html'
s = index.read_text()
assert s.count('<body>') == 1 and s.count('</head>') == 1
index.write_text(s.replace('</head>', '<link rel="stylesheet" href="/qa8.css"></head>')
                 .replace('<body>', '<body><aside id="qa8-marker">PRIVATE QA8 · SYNTHETIC WALLETS ONLY</aside>'))
(root / 'qa8.css').write_text('#qa8-marker{position:fixed;bottom:0;left:50%;transform:translateX(-50%);pointer-events:none;background:#611500;color:white;font:700 12px/20px monospace;z-index:2147483647;padding:0 6px;white-space:nowrap}')
PY
v="$(git describe --tags --abbrev=0 | sed s/^v//)-qa8+$(git rev-parse --short HEAD).local"
(
 cd "$stage"
 CGO_ENABLED=0 GOWORK=off GOPROXY=off go build -buildvcs=false -trimpath -tags fasedqa8 \
   -ldflags "-s -w -X github.com/fased-ai/fased-app/internal/core.Version=$v" \
   -o "$out/fased-qa8" ./cmd/fased-app
)
cp scripts/qa8/{qa8.py,README.md} LICENSE NOTICE "$out/"
chmod 700 "$out"/{qa8.py,fased-qa8}
(cd "$out" && sha256sum qa8.py fased-qa8 README.md LICENSE NOTICE > SHA256SUMS && sha256sum -c SHA256SUMS)
