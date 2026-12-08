### Install

- **Plugin**: unpack `nethinwei-gfctl-app-*.zip` into Grafana's plugin directory and follow the
  [configuration guide](https://github.com/nethinwei/gfctl/blob/main/docs/configuration.md). The plugin
  is not signed yet: allow it with `allow_loading_unsigned_plugins = nethinwei-gfctl-app`.
- **CLI**: download `gfctl-<os>-<arch>`, make it executable and see
  [Using the gfctl CLI](https://github.com/nethinwei/gfctl/blob/main/docs/cli.md).
- Check the files against `SHA256SUMS`: `shasum -a 256 -c SHA256SUMS --ignore-missing`.
