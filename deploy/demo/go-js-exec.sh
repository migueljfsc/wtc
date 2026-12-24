#!/bin/sh
# Runs a Go program built for the browser under Node, with the SQLite it expects:
#   GOOS=js GOARCH=wasm go test -exec "$PWD/deploy/demo/go-js-exec.sh" ./internal/store
exec node --stack-size=8192 "$(dirname "$0")/go-js-exec.mjs" "$@"
