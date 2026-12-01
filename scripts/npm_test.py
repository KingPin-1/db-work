"""Install test for the npm packages in dist/npm (run scripts/npm-pack.sh first), on Linux, with no
registry: the main package is installed from its file, and the platform package is placed where npm
puts an installed optional dependency. Everything happens in a throwaway HOME and npm prefix.
Usage: python3 scripts/npm_test.py"""
import json
import os
import pathlib
import socket
import subprocess
import tarfile
import tempfile

root = pathlib.Path(__file__).resolve().parent.parent
name = (root / "npm/NAME").read_text().strip()
version = (root / "VERSION").read_text().strip()
file = name.lstrip("@").replace("/", "-")
main_tgz = root / f"dist/npm/{file}-{version}.tgz"
linux_tgz = root / f"dist/npm/{file}-{version}-linux-x64.tgz"


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


with tarfile.open(main_tgz) as t:
    names = sorted(t.getnames())
    assert names == ["package/LICENSE", "package/README.md", "package/bin/db-work.js", "package/package.json"], names
    manifest = json.load(t.extractfile("package/package.json"))
assert manifest["optionalDependencies"] == {f"{name}-linux-x64": f"npm:{name}@{version}-linux-x64", f"{name}-win32-x64": f"npm:{name}@{version}-win32-x64"}
with tarfile.open(linux_tgz) as t:
    platform_manifest = json.load(t.extractfile("package/package.json"))
assert platform_manifest["name"] == name and platform_manifest["version"] == f"{version}-linux-x64" and platform_manifest["os"] == ["linux"]

with tempfile.TemporaryDirectory(prefix="db work npm ") as temp:
    base = pathlib.Path(temp)
    home, prefix = base / "home", base / "prefix"
    home.mkdir()
    (base / "npmrc").write_text("")
    env = {k: v for k, v in os.environ.items() if not k.startswith(("DB_WORK_", "PG", "npm_", "NPM_"))}
    env.update(HOME=str(home), XDG_CACHE_HOME=str(home / ".cache"), DB_WORK_HOME=str(home / ".db-work"), DB_WORK_PORT=str(free_port()),
               npm_config_cache=str(base / "npm-cache"), npm_config_userconfig=str(base / "npmrc"), npm_config_update_notifier="false")

    def npm(*args):
        subprocess.run(["npm", *args, "--prefix", str(prefix)], env=env, cwd=base, check=True, capture_output=True, text=True)

    def install():
        npm("install", "-g", "--offline", "--omit=optional", "--no-audit", "--no-fund", str(main_tgz))
        # Where npm puts the optional dependency `name-linux-x64` (an alias of name@version-linux-x64).
        target = prefix / "lib/node_modules" / name / "node_modules" / f"{name}-linux-x64"
        target.mkdir(parents=True, exist_ok=True)
        with tarfile.open(linux_tgz) as t:
            for member in t.getmembers():
                member.name = member.name.removeprefix("package/")
            t.extractall(target, filter="data")

    def db_work(*args):
        out = subprocess.run([prefix / "bin/db-work", *args, "--json"], env=env, cwd=base, text=True, capture_output=True)
        return json.loads(out.stdout)

    install()
    assert db_work("version")["rows"][0]["version"] == version
    status = db_work("status")["rows"][0]
    copy = home / ".cache/db-work-npm" / version / "db-work"
    # The service runs from the per-version copy, not from node_modules.
    assert pathlib.Path(f"/proc/{status['pid']}/exe").resolve() == copy.resolve(), status
    stale = home / ".cache/db-work-npm/2.9.9"
    stale.mkdir()
    copy.unlink()
    assert db_work("targets")["ok"]
    assert copy.exists() and not stale.exists(), "a fresh copy replaces older ones"
    install()
    assert db_work("status")["rows"][0]["pid"] == status["pid"], "reinstalling keeps the running service"
    guide = db_work("guide", "setup")["rows"][0]["guide"]
    assert name in guide, "the setup guide names this package"
    db_work("stop")
    npm("uninstall", "-g", name)
    assert not (prefix / "bin/db-work").exists()
    assert (home / ".db-work/personal.sqlite").exists(), "uninstall keeps the data"
print(f"npm packages verified: {main_tgz.name} and {linux_tgz.name} install, run from the per-version copy, reinstall over a running service, uninstall.")
