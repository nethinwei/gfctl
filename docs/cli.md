# Using the gfctl CLI

gfctl runs on Linux and macOS. Download a binary from the
[releases](https://github.com/nethinwei/gfctl/releases), or build it with Go:

```sh
go install github.com/nethinwei/gfctl/cmd/gfctl@latest
```

## Log in

```sh
export GFCTL_PAIRING_TOKEN=…   # from your Grafana admin; or --pairing-token-file, or the prompt
gfctl login --url https://grafana.example.com
```

Use an `https://` URL: tokens travel in request headers. gfctl refuses plain `http://` except to
`localhost`, unless you add `--insecure`.

gfctl prints a link and a code and waits up to 10 minutes (Ctrl-C cancels). Open the link in any browser where you
are signed in to Grafana (it can be on another machine), check that the code matches, and approve.

The login is kept in `gfctl/session.json` in the user config directory
(`~/.config` on Linux, `~/Library/Application Support` on macOS), mode 600, or in
`$GFCTL_SESSION_FILE`. It renews itself while it is used and expires after 30 days without use
(the server's `refresh_token_ttl`). Several gfctl processes can share it.

`gfctl logout` signs the machine out on the server and deletes the file. You can also sign a device
out on the plugin's **Devices** page.

## Commands

| Command                                    | What it does                                     |
| ------------------------------------------ | ------------------------------------------------ |
| `gfctl whoami`                             | Current user, organizations and roles            |
| `gfctl ds [--org N]`                       | Data sources you can use: uid, type, name        |
| `gfctl query <ds-uid> -q <text> [options]` | Runs queries like Explore (`POST /api/ds/query`) |
| `gfctl api <METHOD> <path> [body]`         | Any Grafana API call; prints the response        |
| `gfctl logout`                             | Signs out                                        |

`--org N` (for `ds`, `query` and `api`) picks the organization (header `X-Grafana-Org-Id`); the default is the user's current one.
Options may come before or after the arguments.

### query

A query is given as text or as JSON:

- `gfctl query <ds-uid> -q <text> [-p key=value ...]`: `-q` is the query in the data source's own
  language. gfctl puts it in the field the data source type takes it in: `expr` (Prometheus, Loki),
  `rawSql` (MySQL, PostgreSQL, MSSQL; with `format=table`, `rawQuery=true`, `editorMode=code`),
  `query` (Tempo with `queryType=traceql`, Elasticsearch, SLS). For other types,
  `--query-field <name>` names the field. `-p` sets any other field and may repeat; a value that is
  valid JSON is taken as JSON (`-p limit=20`, `-p 'filters=[…]'`), anything else as a string.
- `gfctl query <ds-uid> <query>`: `<query>` is the whole query as a JSON object, or an array of
  them for several queries at once.

For both, `-` reads standard input and `@file` reads a file. gfctl fills `refId` (A, B, …),
`datasource` and an `intervalMs` that fits the time range.

| Option           | Default         |                                                                                    |
| ---------------- | --------------- | ---------------------------------------------------------------------------------- |
| `--from`, `--to` | `now-1h`, `now` | `now`, `now-15m`, `now-6h`, `now-7d`, epoch milliseconds or RFC 3339               |
| `--max-rows`     | `200`           | Rows printed per table; `0` prints all                                             |
| `--format`       | `tsv`           | `tsv`, `json` (rows and columns) or `raw` (Grafana's response)                     |
| `--out file.csv` |                 | Writes every row to CSV and prints only the file name, row count and 5 sample rows |
| `--columns a,b`  |                 | Keeps only these columns of every table, in this order                             |

A query that returns one frame per series (frame types `timeseries-multi` and `numeric-multi`,
such as Prometheus) prints as one table, like Explore's table view: a column per series joined
on time, or a row per series with its labels as columns. When every query failed, gfctl exits
with 1.

Remarks of the data source on a table print as `# <refId> warning: …` (or `info:`), and as
`notices` in JSON. A warning about incomplete results (for example from a heavy SLS query) means
the rows are partial: run the query again or narrow the time range.

Use `--out` for large results, so that they stay out of an agent's context. With several result
tables, each goes to its own file (`file-A-1.csv`, `file-B-2.csv`).

Query fields depend on the data source. The `targets` of a dashboard panel show the same fields
(`gfctl api GET /api/dashboards/uid/<uid>`). Examples:

```sh
gfctl query <prometheus-uid> -q 'sum(rate(http_requests_total[5m]))' --from now-6h
gfctl query <loki-uid> -q '{job="api"} |= "error"' -p queryType=range
gfctl query <tempo-uid> -q '{ resource.service.name = "api" }' -p limit=20
gfctl query <mysql-uid> -q @report.sql --out report.csv
gfctl query <prometheus-uid> '{"expr":"up","range":true}'   # the same query as JSON
```

### api

Only `GET` and `POST /api/ds/query` run by default. Add `--write` for requests that change things;
they still need your Grafana permissions.

## Exit codes

| Code | Meaning                                                               |
| ---- | --------------------------------------------------------------------- |
| 0    | Success                                                               |
| 1    | Error                                                                 |
| 3    | Not logged in, or the login expired or was revoked: run `gfctl login` |

## For AI agents

gfctl carries an agent skill (a `SKILL.md`) that teaches an AI agent how to use it: check the login,
find data sources and query fields, keep big results in files, and leave writes to the person.

```sh
gfctl skill install                       # Claude Code: ~/.claude/skills/gfctl/SKILL.md
gfctl skill install --dir <skills dir>    # another agent that reads SKILL.md skills
gfctl skill                               # print it, e.g. to paste into AGENTS.md
```

The skill matches the binary it comes with; run `gfctl skill install` again after an upgrade.
In short:

- `gfctl login` blocks until the person approves. Show them the link and code, or run it in the
  background and wait.
- Exit code 3 means a person has to log in again.
- Prefer `--out` and `--max-rows` to keep results small; prefer `gfctl ds` and panel targets to
  guessing data source uids and query fields.
