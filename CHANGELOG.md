# Changelog

All notable changes are listed here. The project follows [Semantic Versioning](https://semver.org/).

## 0.1.2 (2026-12-08)

### Features

- Queries that return a frame per series (`timeseries-multi`, `numeric-multi`, such as Prometheus)
  print as one table, as in Explore's table view.
- `gfctl query --columns a,b`: keep only these columns, in this order.

### Fixes

- A failed query no longer prints an empty table, and gfctl exits with 1 when every query failed.
  The empty frame that came with the error made it look like a result.

## 0.1.1 (2026-12-08)

### Features

- `gfctl query -q <text>`: the query in the data source's own language, without JSON. gfctl puts it
  in the right field by data source type (`--query-field` for other types); `-p key=value` sets
  other query fields.

## 0.1.0 (2026-12-08)

### Features

- Device login (RFC 8628 style) for the gfctl CLI: approval page, devices page and sign-out.
- Short-lived JWT access tokens for Grafana's JWT authentication, and rotating refresh tokens.
- gfctl CLI: `login`, `logout`, `whoami`, `ds`, `query` (with TSV, JSON and CSV output) and `api`.
- Agent skill built into the CLI: `gfctl skill install` writes a `SKILL.md` for AI agents.
- Server admins see every user's devices and can sign out any device, or all devices of a user.

### Security

- Grants are bound to the user's Grafana UID, checked on every refresh.
- A refresh token reused after rotation signs the device out.
- The health check fails on a private key that other users can read; keys under 2048 bits are refused.
- The CLI refuses plain `http://` except to localhost, unless `--insecure`.

### Bug fixes

- Data source notices (such as "incomplete results") are shown: `# <refId> warning: …` in TSV
  and the CSV summary, `notices` in JSON. They were dropped before, so partial results looked complete.
- Column names no longer repeat the series labels when the data source already puts them in the display name (Prometheus).
