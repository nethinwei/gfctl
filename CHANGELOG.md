# Changelog

All notable changes are listed here. The project follows [Semantic Versioning](https://semver.org/).

## 0.1.0 (unreleased)

### Features

- Device login (RFC 8628 style) for the gfctl CLI: approval page, devices page and sign-out.
- Short-lived JWT access tokens for Grafana's JWT authentication, and rotating refresh tokens.
- gfctl CLI: `login`, `logout`, `whoami`, `ds`, `query` (with TSV, JSON and CSV output) and `api`.
