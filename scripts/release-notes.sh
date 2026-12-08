#!/bin/sh
# Prints the CHANGELOG.md section of a version (default: the version in package.json).
set -eu
cd "$(dirname "$0")/.."
version=${1:-$(node -p "require('./package.json').version")}
version=${version#v}
awk -v v="$version" '
  /^## / { if (found) exit; if (index($0, "## " v " ") == 1 || $0 == "## " v) { found = 1; next } }
  found { print }
' CHANGELOG.md | sed -e '/./,$!d'
