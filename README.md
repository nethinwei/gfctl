# gfctl

Use a self-hosted Grafana from the command line **as yourself**.

`gfctl login` works like `gh auth login`: it prints a link and a code, you approve it in a browser
where you are signed in to Grafana, and from then on the `gfctl` CLI calls the Grafana API with your
own permissions. No service account with permissions of its own, and no browser on the machine that
runs `gfctl`, which makes it a fit for AI agents and remote machines.

```console
$ gfctl login --url https://grafana.example.com
Open this link in a browser where you are signed in to Grafana, check the code and approve:

  https://grafana.example.com/a/nethinwei-gfctl-app/device?code=WDJB-MJHT

  Code: WDJB-MJHT (expires in 10 minutes)

Waiting for approval…
Logged in to https://grafana.example.com as Alice (alice)

$ gfctl query <prometheus-uid> '{"expr":"sum(rate(http_requests_total[5m]))"}' --from now-6h
$ gfctl query <mysql-uid> '{"rawSql":"select …","format":"table"}' --out result.csv
```

This repository holds both parts:

- **The gfctl app plugin** (`nethinwei-gfctl-app`, in `src/` and `pkg/`): the approval page and the
  list of devices in Grafana, and the backend that issues tokens. Its catalog page is
  [src/README.md](src/README.md).
- **The gfctl CLI** (`cmd/gfctl/`): login, queries like Explore (`/api/ds/query`) with CSV export,
  and any other Grafana API call. It carries an agent skill (`gfctl skill install`) that teaches AI
  agents to use it.

## Requirements

- Grafana OSS or Enterprise 12.0 or later, self-hosted.
- The gfctl CLI runs on Linux and macOS.

## Documentation

- [Configuration](docs/configuration.md): install the plugin, keys, `grafana.ini`, pairing account
- [Using the gfctl CLI](docs/cli.md)
- [Security](docs/security.md): how it works and what to watch for

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[Apache License 2.0](LICENSE)
