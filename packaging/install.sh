#!/usr/bin/env bash
# Installs db-work for this user: ~/.local/share/db-work/release.*/db-work, with current -> release and
# ~/.local/bin/db-work -> current/run. Upgrades in place over 2.x and keeps ~/.db-work.
set -euo pipefail
src=$(cd "$(dirname "$0")" && pwd)
root="${XDG_DATA_HOME:-$HOME/.local/share}/db-work"
bin="$HOME/.local/bin"
autostart="${XDG_CONFIG_HOME:-$HOME/.config}/autostart/db-work.desktop"
if [[ ${1:-} == --uninstall ]]; then
  if [[ -L "$bin/db-work" && $(readlink "$bin/db-work") == "$root/current/run" ]]; then
    "$bin/db-work" stop
    rm "$bin/db-work"
    if [[ -L "$root/previous-cli" ]]; then mv "$root/previous-cli" "$bin/db-work"; fi
  fi
  rm -f "$autostart"
  rm -rf "$root"
  exit
fi
[[ $(uname -sm) == "Linux x86_64" ]] || { echo 'Requires Linux x86-64'; exit 1; }
mkdir -p "$root" "$bin"
release=$(mktemp -d "$root/release.XXXXXXXX")
cp "$src/db-work" "$release/db-work"
chmod 755 "$release/db-work"
ln -s db-work "$release/run"
version=$("$release/db-work" version)
previous=$(readlink "$root/current" || true)
# Stops the running service through the installed version's own launcher (2.x or 3.x).
if [[ -L "$root/current" ]]; then "$root/current/run" stop; fi
if [[ -L "$bin/db-work" && $(readlink "$bin/db-work") != "$root/current/run" ]]; then
  # Keep the absolute destination of an earlier launcher (for example an npm symlink) for --uninstall.
  ln -sfn "$(readlink -f "$bin/db-work")" "$root/previous-cli"
elif [[ -e "$bin/db-work" && ! -L "$bin/db-work" ]]; then
  echo "Existing regular file at $bin/db-work. Move it before installing."; exit 1
fi
ln -s "$release" "$release.link"
mv -Tf "$release.link" "$root/current"
ln -sfn "$root/current/run" "$bin/db-work"
# db-work starts with the first command and stops when idle, so remove the start-at-login entry older builds created.
rm -f "$autostart"
url=$("$bin/db-work" status --json | sed -n 's/.*"url":"\([^"]*\)".*/\1/p')
[[ -n $url ]] || { echo 'db-work did not start. Run db-work serve to see why.'; exit 1; }
if [[ $(dirname "$previous") == "$root" && $(basename "$previous") == release.* && "$previous" != "$release" ]]; then
  rm -rf -- "$previous"
fi
found=$(command -v db-work || true)
echo
echo "Installed db-work $version at $bin/db-work"
echo "Service running at $url"
echo
echo "Next steps. Copy and paste into this terminal:"
if [[ $found != "$bin/db-work" ]]; then
  if [[ -n $found ]]; then echo "  # A different db-work comes first on PATH ($found). This line puts $version first:"; else echo "  # $bin is not on PATH in this terminal:"; fi
  echo "  export PATH=\"\$HOME/.local/bin:\$PATH\""
  echo "  # To keep it for new terminals: echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.bashrc"
fi
echo "  db-work version"
echo "  db-work open            # add a connection, or click Import for a teammate's file"
echo "  db-work doctor ALIAS    # check a connection"
echo
echo "Agents: run $bin/db-work by its full path in this session, then continue with AGENTS.md step 4."
