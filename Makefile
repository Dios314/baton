.PHONY: all server terminal tui client cli cli-tui serve web test e2e tui-e2e cli-e2e recovery-e2e run

all: server client terminal web

server: client
	go build -trimpath -o bin/batond ./cmd/alwayson
	ln -sfn batond bin/alwayson

terminal:
	go build -trimpath -o bin/baton-tui ./cmd/alwayson-tui
	ln -sfn baton-tui bin/alwayson-tui

serve: server
	./bin/batond -web="" $(ARGS)

tui: terminal
	./bin/baton-tui $(ARGS)

client:
	go build -trimpath -o bin/baton ./cmd/ao
	ln -sfn baton bin/ao

cli: client
	./bin/baton $(if $(ARGS),$(ARGS),--help)

cli-tui: terminal
	./bin/baton-tui -server http://127.0.0.1:8787/cli

cli-e2e: server client
	python3 tests/cli_e2e.py
	python3 tests/session_e2e.py

tui-e2e: terminal
	ALWAYSON_TUI_TEST=1 go test -count=1 -run '^TestTerminal$$' -v ./internal/tui

recovery-e2e: server
	python3 tests/recovery_e2e.py ./bin/batond

web/node_modules/.installed: web/package.json web/package-lock.json
	npm --prefix web ci --no-audit --no-fund
	touch $@

web: web/node_modules/.installed
	npm --prefix web run build

test:
	go vet ./cmd/... ./docs/... ./internal/... ./skills/...
	go test -count=1 -race ./cmd/... ./docs/... ./internal/... ./skills/...

e2e: web
	ALWAYSON_BROWSER_TEST=1 go test -count=1 -run '^TestBrowser$$' -v ./internal/httpapi

run: all
	./bin/batond $(ARGS)
