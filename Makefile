VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
PLUGIN_TARGETS := linux/amd64 linux/arm64 linux/arm darwin/amd64 darwin/arm64 windows/amd64
CLI_TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
GO_PKGS := ./cmd/... ./pkg/... ./internal/...
PLUGIN_VERSION := $(shell node -p "require('./package.json').version")

# Tools run at pinned versions, the same locally and in CI.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
GOVULNCHECK := go run golang.org/x/vuln/cmd/govulncheck@v1.10.0
PLUGIN_VALIDATOR := docker run --rm --platform linux/amd64 -v $(CURDIR)/build:/archive:ro \
	-v $(CURDIR)/.plugin-validator.yaml:/config.yaml:ro grafana/plugin-validator-cli -config /config.yaml

.PHONY: all ci plugin frontend backend cli cli-dist test lint vuln package validate release-assets hooks dev-keys clean

all: plugin cli

# Everything CI checks. The pre-push hook (make hooks) runs it before every push.
ci: test lint vuln plugin cli-dist validate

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
	go vet $(GO_PKGS)
	go test -race $(GO_PKGS)
	npm run typecheck

# Style and size rules: .golangci.yml, eslint.config.mjs and scripts/check-size.sh.
lint:
	$(GOLANGCI_LINT) run $(GO_PKGS)
	npm run lint
	scripts/check-size.sh

vuln:
	$(GOVULNCHECK) $(GO_PKGS)

# The plugin archive, as Grafana's catalog expects it.
package: plugin
	rm -rf build && mkdir -p build
	cp -R dist build/nethinwei-gfctl-app
	cd build && zip -qr nethinwei-gfctl-app.zip nethinwei-gfctl-app

validate: package
	$(PLUGIN_VALIDATOR) /archive/nethinwei-gfctl-app.zip

# Files of a GitHub release: the plugin archive, the CLI binaries and their SHA-256 sums.
# Run after `make ci`, which builds them.
release-assets:
	rm -rf build/release && mkdir -p build/release
	cp build/nethinwei-gfctl-app.zip build/release/nethinwei-gfctl-app-$(PLUGIN_VERSION).zip
	cp bin/gfctl-* build/release/
	cd build/release && shasum -a 256 * > SHA256SUMS

hooks:
	git config core.hooksPath scripts/git-hooks

# Throwaway signing key for docker-compose.yaml; readable by the container's Grafana user.
dev-keys:
	mkdir -p .dev/keys
	[ -f .dev/keys/jwt.key ] || openssl genrsa -out .dev/keys/jwt.key 2048
	openssl rsa -in .dev/keys/jwt.key -pubout -out .dev/keys/jwt.pub
	chmod 644 .dev/keys/jwt.key .dev/keys/jwt.pub

clean:
	rm -rf dist bin build
