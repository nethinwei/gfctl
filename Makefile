VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
PLUGIN_TARGETS := linux/amd64 linux/arm64 linux/arm darwin/amd64 darwin/arm64 windows/amd64
CLI_TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

.PHONY: all plugin frontend backend cli cli-dist test lint clean dev-keys

all: plugin cli

# Grafana plugin: frontend into dist/, then the backend binaries next to it.
plugin: frontend backend

frontend:
	npm run build

backend:
	@for p in $(PLUGIN_TARGETS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "backend $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -ldflags "$(LDFLAGS)" -o dist/gpx_gfctl_$${os}_$${arch}$$ext ./pkg || exit 1; \
	done

cli:
	go build -ldflags "$(LDFLAGS)" -o bin/gfctl ./cmd/gfctl

cli-dist:
	@for p in $(CLI_TARGETS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -ldflags "$(LDFLAGS)" -o bin/gfctl-$$os-$$arch ./cmd/gfctl || exit 1; \
	done

test:
	go vet ./cmd/... ./pkg/...
	go test ./cmd/... ./pkg/...
	npm run typecheck

lint:
	npm run lint

# Throwaway signing key for docker-compose.yaml; readable by the container's Grafana user.
dev-keys:
	mkdir -p .dev/keys
	[ -f .dev/keys/jwt.key ] || openssl genrsa -out .dev/keys/jwt.key 2048
	openssl rsa -in .dev/keys/jwt.key -pubout -out .dev/keys/jwt.pub
	chmod 644 .dev/keys/jwt.key .dev/keys/jwt.pub

clean:
	rm -rf dist bin
