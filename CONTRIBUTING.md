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
make test        # go vet, go test, TypeScript type check
make lint        # ESLint
make plugin      # frontend and backend binaries into dist/
make cli         # bin/gfctl
```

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

`make dev-keys` makes a throwaway signing key in `.dev/keys/`. After a change to the backend, run
`make backend && docker compose restart grafana`; after a change to the frontend, `npm run build`
and reload the page.

## Pull requests

- Keep changes focused, with tests for behavior changes (`pkg/app_test.go`, `cmd/gfctl/gfctl_test.go`).
- Update `docs/` when behavior or options change, and add a line to `CHANGELOG.md`.
- Changes to the token flow or to what the plugin trusts need a note in `docs/security.md`.
