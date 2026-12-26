.PHONY: all server web test e2e run

all: server web

server:
	go build -trimpath -o bin/alwayson ./cmd/alwayson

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
