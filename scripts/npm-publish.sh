#!/usr/bin/env bash
# Publishes dist/npm to the public npm registry. Run it yourself after `npm login`; platform versions
# go first under their own tags, so `latest` only ever points at the main package.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${VERSION:-$(tr -d '[:space:]' < VERSION)}
name=$(tr -d '[:space:]' < npm/NAME)
file=$(echo "$name" | sed 's/^@//; s|/|-|')
for platform in linux-x64 win32-x64; do
  npm publish "dist/npm/$file-$version-$platform.tgz" --access public --tag "$platform"
done
npm publish "dist/npm/$file-$version.tgz" --access public
npm view "$name" version optionalDependencies
