#!/usr/bin/env bash
# Writes THIRD_PARTY_NOTICES from the licence files of every module linked into the Linux and Windows builds.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for os in linux windows; do
  GOOS=$os go-licenses save ./cmd/db-work --save_path="$tmp/$os" --force 2>/dev/null
done
declare -A seen
{
  echo "db-work includes the following third-party software. Each entry is followed by its licence."
  echo
  echo "================================================================================"
  echo "Go standard library and runtime (https://go.dev)"
  echo "================================================================================"
  cat "$(go env GOROOT)/LICENSE"
  while IFS= read -r file; do
    rel=${file#"$tmp"/*/}
    module=$(dirname "$rel")
    [[ $module == db-work || -n ${seen[$module]:-} ]] && continue
    seen[$module]=1
    echo
    echo "================================================================================"
    echo "$module"
    echo "================================================================================"
    cat "$file"
  done < <(find "$tmp" -type f -iname 'LICENSE*' | sort -t/ -k5)
  # Some modules carry further notices next to their LICENSE (bundled C sources, SQLite, driver code).
  while read -r module dir; do
    for extra in "$dir"/LICENSE-3RD-PARTY* "$dir"/LICENSE-SQLITE* "$dir"/THIRD-PARTY-NOTICES*; do
      [[ -f $extra ]] || continue
      echo
      echo "================================================================================"
      echo "$module: $(basename "$extra")"
      echo "================================================================================"
      cat "$extra"
    done
  done < <( (GOOS=linux go list -deps -f '{{with .Module}}{{.Path}} {{.Dir}}{{end}}' ./cmd/db-work; GOOS=windows go list -deps -f '{{with .Module}}{{.Path}} {{.Dir}}{{end}}' ./cmd/db-work) | grep -v '^db-work ' | sort -u)
} > THIRD_PARTY_NOTICES
grep -A1 '^=====' THIRD_PARTY_NOTICES | grep -v '^=====\|^--'
