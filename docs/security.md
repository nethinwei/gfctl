# Security

gfctl lets a device act as a Grafana user. This page explains how, and what an administrator and a
user should know before enabling it.

## How a login works

```
gfctl ──(pairing token)──▶ plugin: POST /device/start ──▶ user code + device code
  │                                                          │
  │   the person opens /a/nethinwei-gfctl-app/device?code=…, signed in to Grafana, and approves
  │                                                          ▼
gfctl ──(pairing token)──▶ plugin: POST /device/token ──▶ access token + refresh token
gfctl ──(access token)───▶ Grafana API, authenticated by [auth.jwt] as the person
```

The flow follows the OAuth 2.0 device authorization grant (RFC 8628):

- **The approver comes from Grafana.** The plugin takes the identity from the signed-in user of the
  approval page, as Grafana reports it to the plugin. It never takes a user name from a request.
  Service accounts cannot approve.
- **The device code** (256 random bits) is known only to the gfctl process that started the login.
  It works once, and only after approval. **The user code** (8 letters) is what the person compares
  on the approval page. Both expire after `device_code_ttl` (10 minutes).
- **The access token** is a JWT signed with the plugin's RSA key, valid for `access_token_ttl`
  (15 minutes). It carries only `iss`, `aud`, `sub` (the user's login), `jti`, `iat`, `nbf` and `exp`:
  Grafana syncs `name` and `email` from tokens on every request, so a token never carries them.
- **The refresh token** (256 random bits) renews the access token. It rotates on every use; the
  previous one stays valid for one minute so that a lost response can be retried. A previous token
  used after that minute means someone else has a copy: the plugin signs the device out. The plugin
  stores only SHA-256 hashes, in `data_dir/grants.json` (mode 600).
- **The grant is bound to the person, not to the login.** Grafana finds the user of a JWT by login,
  and a login can come to mean someone else (a user deleted and created again with the same login).
  So the plugin records the user's Grafana UID at approval and checks it on every refresh, by asking
  Grafana's `/api/user` with a one-minute token for the login. When the UID differs or the user is
  gone, the device is signed out. Until then, an access token already issued (15 minutes at most)
  acts as whoever holds the login.
- **The pairing token** is the token of a Viewer service account in an empty organization. It lets a
  device that is not logged in reach the plugin, because Grafana plugins cannot serve anonymous
  requests. On its own it cannot get a login.

## What an administrator should know

- **The private key is the most sensitive part.** Anyone who has it can sign tokens for any user,
  including server administrators. Keep it readable by the Grafana process only. Anyone who can
  read it can usually also read Grafana's database and secret key.
- **`skip_org_role_sync = true` is required** in `[auth.jwt]`. Without it, Grafana would reset the
  organization roles of every user who uses gfctl.
- **Keep the pairing organization empty.** The pairing token can read whatever that organization holds.
- **Grafana records a JWT login** for users who use gfctl. It shows in their authentication labels,
  because Grafana's JWT client always syncs the user it authenticates.
- **Deleted users** are rejected at once: Grafana looks the user up on every request and
  `auto_sign_up` is off. Their devices are signed out at the next refresh.
- **Grafana cannot disable a user who used gfctl.** Once a user signs in through `[auth.jwt]`, Grafana
  treats the account as external and refuses to disable it ("Could not disable external user"),
  as it does for OAuth and LDAP users. To cut such a user off, a server admin signs out all their
  devices under **All devices** on the plugin page, then deletes the user or removes them from
  their organizations. Users who sign in with OAuth or LDAP
  were external already, so nothing changes for them.
- **Whoever has the pairing token can block new logins** by starting logins until the plugin's limit
  of 10,000 pending ones is reached, for `device_code_ttl` at a time. The plugin logs a warning when
  that happens. Change the pairing token to stop it; devices then need `gfctl login` again, because
  refreshes use the pairing token too.
- **One Grafana instance.** Pending logins live in the plugin's memory and grants in a local file;
  several Grafana instances behind a load balancer are not supported. A restart cancels pending logins.
- The plugin logs every approval, denial and sign-out with the user's login, and warns when it signs
  a device out by itself (a reused refresh token, a user that changed).
- The health check fails when the private key is readable by other users.
- **Server admins manage everyone's devices.** The plugin learns the organization role only, so for
  the admin pages it asks Grafana's `/api/user`, as the person, whether they are a server admin.
  Like an approval, this records a JWT login for the admin (see above).

## What a user should know

- **Approve only a login you started yourself.** Someone could send you the link of their own login
  to get your access. Compare the code on the page with the one in your terminal. The host name on
  the page is reported by the device and can be forged.
- **A device has all your permissions**, in every organization you belong to. Grafana JWTs have no
  scopes. `gfctl api` asks for `--write` before requests that change things, but that is a guard in
  the client, not a permission.
- **Signing out is not instant.** After you sign a device out on the **Devices** page or with
  `gfctl logout`, an access token already issued keeps working until it expires (15 minutes by default).
- **The session file is your login.** `gfctl/session.json` holds the refresh token; anyone who copies
  it can act as you until you sign the device out.

## Reporting a vulnerability

Please report security issues privately through
[GitHub security advisories](https://github.com/nethinwei/gfctl/security/advisories/new), not in
public issues.
