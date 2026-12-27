.PHONY: all server terminal tui client cli cli-tui serve test e2e tui-e2e cli-e2e recovery-e2e run

all: server client terminal

server: client
	go build -trimpath -o bin/batond ./cmd/alwayson
	ln -sfn batond bin/alwayson

terminal:
	go build -trimpath -o bin/baton-tui ./cmd/alwayson-tui
	ln -sfn baton-tui bin/alwayson-tui

serve: server
	./bin/batond $(ARGS)

tui: terminal
	./bin/baton-tui $(ARGS)

client:
	go build -trimpath -o bin/baton ./cmd/ao
	ln -sfn baton bin/ao

cli: client
	./bin/baton $(if $(ARGS),$(ARGS),--help)

cli-tui: tui

cli-e2e: server client
	python3 tests/cli_e2e.py
	python3 tests/tasks_e2e.py
	python3 tests/wakeup_e2e.py
	python3 tests/wakeup_p1_e2e.py
	python3 tests/stability_e2e.py --rate-limit
	bash scripts/selfhost.sh --self-test
	python3 tests/session_e2e.py
	python3 tests/chat_e2e.py
	python3 tests/workspace_e2e.py
	python3 tests/runtime_e2e.py
	python3 tests/logs_e2e.py

tui-e2e: client terminal
	ALWAYSON_TUI_TEST=1 go test -count=1 -run '^TestTerminal$$' -v ./internal/tui

recovery-e2e: server
	python3 tests/recovery_e2e.py ./bin/batond

test:
	go vet ./cmd/... ./docs/... ./internal/... ./skills/...
	go test -count=1 -race ./cmd/... ./docs/... ./internal/... ./skills/...

e2e: cli-e2e recovery-e2e tui-e2e

run: all
	./bin/batond $(ARGS)
