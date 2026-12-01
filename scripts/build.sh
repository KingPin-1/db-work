#!/usr/bin/env bash
# Builds dist/db-work-VERSION-linux-x64.zip, dist/db-work-VERSION-windows-x64.zip and dist/SHA256SUMS.
# team/ is never packaged.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${VERSION:-$(tr -d '[:space:]' < VERSION)}
repo=$PWD
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p dist
for os in linux windows; do
  dir="$stage/$os/db-work"
  mkdir -p "$dir"
  exe=db-work
  [[ $os == windows ]] && exe=db-work.exe
  GOOS=$os GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dir/$exe" ./cmd/db-work
  if [[ $os == linux ]]; then cp packaging/install.sh "$dir/"; else cp packaging/install.ps1 "$dir/"; fi
  for doc in AGENTS.md INSTALL.md; do sed "s/{{VERSION}}/$version/g" "packaging/$doc" > "$dir/$doc"; done
  cp LICENSE THIRD_PARTY_NOTICES "$dir/"
  zip_path="$repo/dist/db-work-$version-$os-x64.zip"
  rm -f "$zip_path"
  (cd "$stage/$os" && zip -qrX "$zip_path.tmp" db-work)
  mv "$zip_path.tmp" "$zip_path"
done
(cd dist && sha256sum "db-work-$version-linux-x64.zip" "db-work-$version-windows-x64.zip" > SHA256SUMS)
ls -l dist
