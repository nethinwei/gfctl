# Contributing

Thanks for helping. Bug reports and feature requests go to
[GitHub issues](https://github.com/nethinwei/gfctl/issues); security issues go to
[security advisories](https://github.com/nethinwei/gfctl/security/advisories/new).

## Layout

| Path                                                           | What                                                                   |
| -------------------------------------------------------------- | ---------------------------------------------------------------------- |
| `src/`                                                         | Plugin frontend: approval page and devices page (React, `@grafana/ui`) |
| `pkg/`                                                         | Plugin backend (Go): device flow, token signing, grants                |
| `cmd/gfctl/`                                                   | The gfctl CLI (Go)                                                     |
| `docs/`                                                        | User and administrator documentation                                   |
| `provisioning/`, `docker-compose.yaml`, `scripts/dev-setup.sh` | Local test environment                                                 |
| `.config/`                                                     | Build configuration from `@grafana/create-plugin`; do not edit by hand |

## Prerequisites

- Go (see `go.mod`)
- Node.js (see `.nvmrc`) and npm
- Docker, for the test environment

## Build and test

```sh
npm install
make hooks       # once: run `make ci` before every git push
make ci          # everything CI checks; see below
make plugin      # frontend and backend binaries into dist/
make cli         # bin/gfctl
```

`make ci` is exactly what GitHub Actions runs:

| Target          | Checks                                                                                 |
| --------------- | -------------------------------------------------------------------------------------- |
| `make test`     | `go vet`, `go test -race`, TypeScript type check                                       |
| `make lint`     | golangci-lint (`.golangci.yml`), ESLint (`eslint.config.mjs`), `scripts/check-size.sh` |
| `make vuln`     | govulncheck on the Go code                                                             |
| `make validate` | Grafana's plugin-validator on the plugin archive (needs Docker)                        |

The lint rules keep the code small and readable: files at most 500 lines, functions at most
50 lines, cyclomatic complexity at most 15, lines at most 120 characters, and every error handled.
Split code rather than raise a limit.

## Run a test environment

```sh
make plugin cli dev-keys
docker compose up -d          # Grafana with the plugin on http://localhost:3000 (admin / admin)
scripts/dev-setup.sh          # creates the user alice, a second organization and the pairing token
export GFCTL_PAIRING_TOKEN=$(cat .dev/pairing.token)
export GFCTL_SESSION_FILE=.dev/session.json
bin/gfctl login --url http://localhost:3000
```

Open the printed link, sign in as `alice` (password `alice`), and approve. Then try
`bin/gfctl whoami`, `bin/gfctl ds` and `bin/gfctl query testdata '{"scenarioId":"random_walk"}'`.

`make dev-keys` makes a throwaway signing key in `.dev/keys/`, readable by the container, so the
plugin's health check warns about it; that is expected in the test environment. After a change to the backend, run
`make backend && docker compose restart grafana`; after a change to the frontend, `npm run build`
and reload the page.

## Pull requests

- Keep changes focused, with tests for behavior changes (`pkg/app_test.go`, `cmd/gfctl/gfctl_test.go`).
- Update `docs/` when behavior or options change, and add a line to `CHANGELOG.md`.
- Changes to the token flow or to what the plugin trusts need a note in `docs/security.md`.
