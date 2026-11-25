#!/usr/bin/env bash
# Sets the npm package name (for example @someone/db-work) in npm/NAME and in the docs and guides.
# Rebuild afterwards: the guides are built into the program.
set -euo pipefail
cd "$(dirname "$0")/.."
new=${1:?Usage: scripts/set-npm-name.sh @scope/db-work}
[[ $new =~ ^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$ ]] || { echo "Not a valid npm package name: $new" >&2; exit 1; }
old=$(tr -d '[:space:]' < npm/NAME)
grep -rlF "$old" README.md RELEASING.md CHANGELOG.md assets/guide.md assets/guide packaging | while read -r f; do
  sed -i "s|$old|$new|g" "$f"
done
echo "$new" > npm/NAME
echo "npm package name: $old -> $new"
