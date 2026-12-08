# Configuration

This guide sets up the gfctl plugin on a self-hosted Grafana. Read [security.md](security.md) first.

## 1. Install the plugin

Download the plugin archive of a [release](https://github.com/nethinwei/gfctl/releases), unpack it
into the Grafana plugin directory (by default `/var/lib/grafana/plugins/nethinwei-gfctl-app`), and
check its SHA-256 sum against the release.

The plugin is not signed yet, so allow it in `grafana.ini`:

```ini
[plugins]
allow_loading_unsigned_plugins = nethinwei-gfctl-app
```

The plugin is enabled in every organization (`autoEnabled`), so each user can open the approval page
in whatever organization they are in.

## 2. Create the signing key

The plugin signs access tokens with an RSA key (2048 bits or more); Grafana checks them with the
public key.

```sh
mkdir -p /etc/grafana/gfctl
openssl genrsa -out /etc/grafana/gfctl/jwt.key 2048
openssl rsa -in /etc/grafana/gfctl/jwt.key -pubout -out /etc/grafana/gfctl/jwt.pub
chown grafana:grafana /etc/grafana/gfctl/jwt.key
chmod 600 /etc/grafana/gfctl/jwt.key
```

Whoever can read `jwt.key` can sign in as any Grafana user. Keep it out of backups that others can read.

## 3. Configure grafana.ini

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

Restart Grafana after the change.

### Plugin options

Grafana passes the keys of `[plugin.nethinwei-gfctl-app]` to the plugin; environment variables
`GF_PLUGIN_<KEY>` (for example `GF_PLUGIN_ACCESS_TOKEN_TTL`) override them.

| Key                 | Default           | Meaning                                                                                                                                                    |
| ------------------- | ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `private_key_file`  | required          | PEM file of the RSA private key that signs access tokens                                                                                                   |
| `data_dir`          | required          | Directory where the plugin keeps approved devices (`grants.json`)                                                                                          |
| `grafana_url`       | `root_url`        | How the plugin reaches Grafana's API to check users; set it (for example `http://127.0.0.1:3000`) when `root_url` is not reachable from the Grafana server |
| `jwt_header`        | `X-JWT-Assertion` | Header that carries the access token; must equal `header_name` in `[auth.jwt]`                                                                             |
| `issuer`            | `gfctl`           | `iss` of the access tokens; must match `expect_claims`                                                                                                     |
| `audience`          | `gfctl`           | `aud` of the access tokens; must match `expect_claims`                                                                                                     |
| `access_token_ttl`  | `15m`             | Lifetime of an access token; also the longest delay of a sign-out                                                                                          |
| `refresh_token_ttl` | `720h`            | A device that does not refresh for this long is signed out                                                                                                 |
| `device_code_ttl`   | `10m`             | How long a login waits for approval                                                                                                                        |

### JWT authentication options

| Key                  | Value                              | Why                                                                   |
| -------------------- | ---------------------------------- | --------------------------------------------------------------------- |
| `username_claim`     | `sub`                              | The plugin puts the user's login in `sub`                             |
| `key_file`           | the public key                     | Only tokens signed by the plugin are accepted                         |
| `expect_claims`      | `{"aud": "gfctl", "iss": "gfctl"}` | Rejects other JWTs signed with the same key                           |
| `auto_sign_up`       | `false`                            | Tokens never create users                                             |
| `skip_org_role_sync` | `true`                             | **Required.** Without it Grafana resets the user's organization roles |

Do not set `email_claim`, `url_login`, `role_attribute_path` or `groups_attribute_path`: the tokens
carry none of these, and some of them would change users on every request.

## 4. Create the pairing service account

Grafana plugins only answer signed-in requests, so before it is logged in, gfctl reaches the plugin
with a pairing token. The token alone gives no access: a login also needs a person's approval.

1. Create an organization that holds nothing, for example `gfctl-pairing`, or use an existing empty
   one, such as an organization where new users wait for access.
2. In it, create a service account with the **Viewer** role (the **No basic role** option cannot use
   the plugin) and add a token.
3. Give the token to your users, for example in internal docs. It is not a personal secret, but keep
   it inside your organization.

Keep that organization empty: the pairing token can read whatever it holds.

## 5. Check

- **Administration > Plugins and data > Plugins > gfctl** runs the health check. It reports a missing
  or unreadable key or data directory.
- On a workstation, `gfctl login --url https://your-grafana` should print a link and a code.

## Troubleshooting

| Symptom                                                       | Cause                                                                                                                                                                    |
| ------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `the gfctl plugin is not installed or not enabled`            | The plugin did not load; check the Grafana log for `nethinwei-gfctl-app`                                                                                                 |
| `Grafana rejected the pairing token`                          | Wrong or deleted service account token                                                                                                                                   |
| `not_configured`                                              | `private_key_file` or `data_dir` missing or unreadable; see the health check                                                                                             |
| Approving says `Grafana did not accept a gfctl token for you` | The plugin could not call `/api/user` as the user: `[auth.jwt]` disabled or not matching the plugin options, or `grafana_url` unreachable; the Grafana log has the cause |
| `the access token was rejected by Grafana; check [auth.jwt]`  | `[auth.jwt]` disabled, wrong public key, or `header_name` / `expect_claims` do not match the plugin options                                                              |
| Health check: `… is readable by other users`                  | `chmod 600` the private key                                                                                                                                              |
| Login works but users lost roles                              | `skip_org_role_sync` is not `true`                                                                                                                                       |
