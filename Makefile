# OpenOutbox developer entrypoints. Generated-code tools are pinned here and installed into ./bin (never globally).

PROTOC_GEN_GO_VERSION         := v1.36.12
PROTOC_GEN_CONNECT_GO_VERSION := v1.21.1
BUF_VERSION                   := v1.75.0
GOVULNCHECK_VERSION           := v1.10.0
STATICCHECK_VERSION           := v0.8.2

SHELL := /bin/bash
.SHELLFLAGS := -ec
BIN := $(CURDIR)/bin
GO_SOURCES = $(shell git ls-files --cached --others --exclude-standard -- '*.go' | grep -v -e '^gen/' -e '^sdk/openoutbox/internal/gen/')

.PHONY: tools gen lint test build web web-test build-ui hooks vulncheck security breaking

tools:
	mkdir -p $(BIN)
	GOBIN=$(BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	GOBIN=$(BIN) go install connectrpc.com/connect/cmd/protoc-gen-connect-go@$(PROTOC_GEN_CONNECT_GO_VERSION)
	GOBIN=$(BIN) go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)

# Generates the server's code (gen/) and the Go SDK's own copy (sdk/openoutbox/internal/gen) from the same proto.
gen:
	$(BIN)/buf lint proto
	$(BIN)/buf generate proto --template proto/buf.gen.yaml
	$(BIN)/buf generate proto --template proto/buf.gen.sdk-go.yaml

breaking:
	$(BIN)/buf breaking proto --against '.git#ref=origin/master,subdir=proto'

lint:
	@out="$$(gofmt -l $(GO_SOURCES))"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	cd sdk/openoutbox && go vet ./...
	$(BIN)/buf lint proto

# The Go SDK (sdk/openoutbox) is a separate module, so it is tested on its own line.
# Integration tests start a postgres:18-alpine container (Docker) unless OPENOUTBOX_TEST_DATABASE_URL is set.
test:
	go test -race ./...
	cd sdk/openoutbox && go test -race ./...

build:
	CGO_ENABLED=0 go build -trimpath -o $(BIN)/openoutbox ./cmd/openoutbox

# Admin UI (web/): typecheck, tests, then the build into internal/admin/ui/dist, which `-tags ui` embeds. Needs node 24.
web-test:
	cd web && npm ci --no-audit --no-fund && npm run typecheck && npm test

web: web-test
	cd web && npm run build

# The binary with the admin UI embedded. `make build` serves a notice page at /admin/ instead.
build-ui: web
	CGO_ENABLED=0 go build -trimpath -tags ui -o $(BIN)/openoutbox ./cmd/openoutbox

hooks:
	git config core.hooksPath .githooks

# govulncheck fails only on a vulnerability the code calls (its default); a module-level entry the code does not reach
# is reported but does not fail.
vulncheck:
	GOBIN=$(BIN) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	$(BIN)/govulncheck ./...
	cd sdk/openoutbox && $(BIN)/govulncheck ./...

security: vulncheck
	GOBIN=$(BIN) go install honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)
	$(BIN)/staticcheck ./...
	cd sdk/openoutbox && $(BIN)/staticcheck ./...
