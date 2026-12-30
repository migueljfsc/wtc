BIN := bin/wtc
PORTAL := web/static/portal/index.html

.PHONY: build test lint run fixtures demo live-demo

# wtc with the portal in it. `go build ./cmd/wtc` alone needs no Node, and keeps
# whatever portal was built last.
build: $(PORTAL)
	go build -o $(BIN) ./cmd/wtc

$(PORTAL): ui/node_modules/.package-lock.json ui/index.html ui/vite.config.ts $(shell find ui/src ui/public -type f)
	npm --prefix ui run build

ui/node_modules/.package-lock.json: ui/package-lock.json
	npm --prefix ui ci

test:
	go test ./...

lint:
	golangci-lint run

run: build
	$(BIN) serve --config ./dev/wtc.yaml

# One-command demo: wtc with made-up data (http://localhost:8484).
demo:
	docker compose up --build

# The browser-only demo, built into ui/dist-demo (needs `npm ci` in ui/).
live-demo:
	./deploy/demo/build.sh

fixtures:
	go test ./... -run 'Golden'
