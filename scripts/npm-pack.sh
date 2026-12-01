#!/usr/bin/env bash
# Builds the npm packages into dist/npm: the main package (launcher only) and one package version per
# platform, published under the same name as VERSION-linux-x64 and VERSION-win32-x64 (the layout
# @openai/codex uses). The name comes from npm/NAME.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${VERSION:-$(tr -d '[:space:]' < VERSION)}
name=$(tr -d '[:space:]' < npm/NAME)
out="$PWD/dist/npm"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
rm -rf "$out"
mkdir -p "$out"

for platform in linux-x64 win32-x64; do
  goos=${platform%-x64}; [[ $goos == win32 ]] && goos=windows
  exe=db-work; [[ $goos == windows ]] && exe=db-work.exe
  dir="$stage/$platform"
  mkdir -p "$dir/bin"
  GOOS=$goos GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dir/bin/$exe" ./cmd/db-work
  cp LICENSE THIRD_PARTY_NOTICES "$dir/"
  cat > "$dir/package.json" <<JSON
{
  "name": "$name",
  "version": "$version-$platform",
  "description": "db-work program for ${platform}. Install $name instead.",
  "license": "MIT",
  "os": ["${platform%-x64}"],
  "cpu": ["x64"],
  "files": ["bin/$exe", "LICENSE", "THIRD_PARTY_NOTICES"]
}
JSON
  (cd "$out" && npm pack "$dir" --silent >/dev/null)
done

dir="$stage/main"
mkdir -p "$dir/bin"
cp npm/bin/db-work.js "$dir/bin/"
cp README.md LICENSE "$dir/"
cat > "$dir/package.json" <<JSON
{
  "name": "$name",
  "version": "$version",
  "description": "Read-only MongoDB, PostgreSQL, Redis and Valkey investigation CLI for AI agents, with a local dashboard.",
  "license": "MIT",
  "keywords": ["mongodb", "postgresql", "read-only", "cli", "ai-agents", "llm", "database"],
  "bin": { "db-work": "bin/db-work.js" },
  "files": ["bin/db-work.js", "README.md", "LICENSE"],
  "engines": { "node": ">=18" },
  "optionalDependencies": {
    "$name-linux-x64": "npm:$name@$version-linux-x64",
    "$name-win32-x64": "npm:$name@$version-win32-x64"
  }
}
JSON
(cd "$out" && npm pack "$dir" --silent >/dev/null)
ls -l "$out"
