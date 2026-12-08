# gfctl

Use Grafana from the command line as yourself: device login for the gfctl CLI and AI agents.

## Overview

The gfctl app plugin lets the [gfctl command-line tool](https://github.com/nethinwei/gfctl/blob/main/docs/cli.md)
sign in to a self-hosted Grafana **as the person who approves it**. It works like `gh auth login`:

1. `gfctl login` prints a link and a short code.
2. You open the link in a browser where you are signed in to Grafana, check the code and approve.
3. From then on, gfctl calls the Grafana API with **your own permissions**: your organizations,
   teams, roles and data source access.

There is no service account with permissions of its own, and the machine that runs gfctl needs no
browser. That makes it a fit for AI agents, scripts and remote machines.

The plugin adds two pages:

- **Approve a gfctl login**: shows the code, the device and the client, and lets you approve or deny.
- **Devices**: the devices you approved, with a way to sign each one out. Grafana server admins
  also see every user's devices and can sign out any of them, or all devices of a user.

![Approve a gfctl login](https://raw.githubusercontent.com/nethinwei/gfctl/main/src/img/screenshots/approve.jpg)

![Devices](https://raw.githubusercontent.com/nethinwei/gfctl/main/src/img/screenshots/devices.jpg)

![All devices, for server admins](https://raw.githubusercontent.com/nethinwei/gfctl/main/src/img/screenshots/admin.jpg)

Under the hood the plugin issues short-lived JWTs that Grafana's
[JWT authentication](https://grafana.com/docs/grafana/latest/setup-grafana/configure-access/configure-authentication/jwt/)
accepts as the approving user, and refresh tokens that rotate on every use.

## Requirements

- Grafana OSS or Enterprise 12.0 or later, self-hosted, with one Grafana instance.
- Access to `grafana.ini` to enable JWT authentication and configure the plugin.
- A service account that can see nothing (a Viewer in an empty organization), used to pair new devices.

On Grafana Cloud, use the official `gcx login` instead.

## Getting started

1. Create an RSA key pair. Only the Grafana process should be able to read the private key.
2. Configure the plugin and JWT authentication in `grafana.ini`, then restart Grafana:

   ```ini
   [plugin.nethinwei-gfctl-app]
   private_key_file = /etc/grafana/gfctl/jwt.key
   data_dir = /var/lib/grafana/gfctl

   [auth.jwt]
   enabled = true
   header_name = X-JWT-Assertion
   username_claim = sub
   key_file = /etc/grafana/gfctl/jwt.pub
   expect_claims = {"aud": "gfctl", "iss": "gfctl"}
   auto_sign_up = false
   skip_org_role_sync = true
   ```

3. Create the pairing service account (Viewer, in an organization that holds nothing) and give its
   token to your users.
4. Open **Administration > Plugins and data > Plugins > gfctl** and check that the health check passes.
5. Users run `gfctl login --url https://your-grafana` and approve the login in their browser.

See the [configuration guide](https://github.com/nethinwei/gfctl/blob/main/docs/configuration.md) for
every option and the [security notes](https://github.com/nethinwei/gfctl/blob/main/docs/security.md)
before you enable it.

## Documentation

- [Configuration](https://github.com/nethinwei/gfctl/blob/main/docs/configuration.md)
- [Using the gfctl CLI](https://github.com/nethinwei/gfctl/blob/main/docs/cli.md)
- [Security](https://github.com/nethinwei/gfctl/blob/main/docs/security.md)

## Contributing

Report bugs and request features in [GitHub issues](https://github.com/nethinwei/gfctl/issues).
See [CONTRIBUTING.md](https://github.com/nethinwei/gfctl/blob/main/CONTRIBUTING.md) to work on the code.
