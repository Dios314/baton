.PHONY: all server terminal tui cli serve web test e2e tui-e2e recovery-e2e run

all: server terminal web

server:
	go build -trimpath -o bin/alwayson ./cmd/alwayson

terminal:
	go build -trimpath -o bin/alwayson-tui ./cmd/alwayson-tui

serve: server
	./bin/alwayson -web="" $(ARGS)

tui: terminal
	./bin/alwayson-tui $(ARGS)

cli: terminal
	./bin/alwayson-tui -server http://127.0.0.1:8787/cli

tui-e2e: terminal
	ALWAYSON_TUI_TEST=1 go test -count=1 -run '^TestTerminal$$' -v ./internal/tui

recovery-e2e: server
	python3 tests/recovery_e2e.py ./bin/alwayson

web/node_modules/.installed: web/package.json web/package-lock.json
	npm --prefix web ci --no-audit --no-fund
	touch $@

web: web/node_modules/.installed
	npm --prefix web run build

test:
	go vet ./...
	go test -count=1 -race ./...

e2e: web
	ALWAYSON_BROWSER_TEST=1 go test -count=1 -run '^TestBrowser$$' -v ./internal/httpapi

run: all
	./bin/alwayson $(ARGS)
