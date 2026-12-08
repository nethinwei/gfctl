#!/bin/sh
# Prepares the local test Grafana (docker compose up) for a gfctl login:
# a user alice (Editor in Main Org., Viewer in "Team B"), an empty organization with the pairing
# service account, and its token in .dev/pairing.token. Local use only: the passwords are fixed.
set -eu
G=${GRAFANA_URL:-http://localhost:3000}
A=${GRAFANA_ADMIN:-admin:admin}
cd "$(dirname "$0")/.."
mkdir -p .dev

api() { # METHOD PATH [BODY] [ORG]
  curl -sf -u "$A" -X "$1" -H 'Content-Type: application/json' ${4:+-H "X-Grafana-Org-Id: $4"} \
    ${3:+-d "$3"} "$G$2"
}
id_of() { python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }

until curl -sf "$G/api/health" >/dev/null; do sleep 1; done

uid=$(api POST /api/admin/users '{"name":"Alice","login":"alice","email":"alice@example.com","password":"alice"}' | id_of id)
api PATCH "/api/org/users/$uid" '{"role":"Editor"}' >/dev/null
team=$(api POST /api/orgs '{"name":"Team B"}' | id_of orgId)
api POST "/api/orgs/$team/users" '{"loginOrEmail":"alice","role":"Viewer"}' >/dev/null

pairing=$(api POST /api/orgs '{"name":"gfctl-pairing"}' | id_of orgId)
sa=$(api POST /api/serviceaccounts '{"name":"gfctl-pairing","role":"Viewer"}' "$pairing" | id_of id)
api POST "/api/serviceaccounts/$sa/tokens" '{"name":"pairing"}' "$pairing" | id_of key > .dev/pairing.token
chmod 600 .dev/pairing.token

echo "Ready: user alice / alice; pairing token in .dev/pairing.token"
