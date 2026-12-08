#!/bin/sh
# Fails when a source file is longer than MAX_LINES (default 500). Function length and
# complexity are checked by golangci-lint (.golangci.yml) and ESLint (eslint.config.mjs).
set -eu
max=${MAX_LINES:-500}
cd "$(dirname "$0")/.."
status=0
for f in $(git ls-files -co --exclude-standard '*.go' '*.ts' '*.tsx' | grep -v '^\.config/'); do
  n=$(wc -l < "$f")
  if [ "$n" -gt "$max" ]; then
    echo "$f: $n lines, more than $max; split it" >&2
    status=1
  fi
done
exit $status
