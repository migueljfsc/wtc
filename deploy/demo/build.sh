#!/bin/sh
# Builds the live demo into ui/dist-demo. Needs Go, Node and `npm ci` in ui/.
set -eu
cd "$(dirname "$0")/../.."

server=ui/demo/server
version=${WTC_VERSION:-$(git describe --tags --match 'v[0-9]*' 2>/dev/null || echo dev)}
mkdir -p "$server"
GOOS=js GOARCH=wasm go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$server/wtc.wasm" ./cmd/wtc-demo
# Not named .gz: some web servers would then unpack it on the way, others not.
gzip -9 -n -c "$server/wtc.wasm" >"$server/wtc.bin"
cp -f "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$server/"

npm --prefix ui run build:demo
cp deploy/demo/_headers ui/dist-demo/
rm ui/dist-demo/config.js # the page sets its own
