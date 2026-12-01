"""Upgrade test for the Linux zip: install 2.0.1 into a throwaway HOME, use it, upgrade to v3 over the
running 2.0.1 service, check targets and history survived, replace a leftover 2.0.1 service, then
uninstall. Usage: python3 scripts/release_test.py dist/db-work-VERSION-linux-x64.zip [db-work-2.0.1.zip]"""
import json
import os
import pathlib
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import zipfile

version = (pathlib.Path(__file__).resolve().parent.parent / "VERSION").read_text().strip()

new_zip = pathlib.Path(sys.argv[1]).resolve()
old_zip = pathlib.Path(sys.argv[2] if len(sys.argv) > 2 else "/home/athar/Projects/db-work/dist/db-work-2.0.1-linux-windows-x64.zip").resolve()


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


with tempfile.TemporaryDirectory(prefix="db work release ") as temp:
    base = pathlib.Path(temp)
    for name, path in (("old", old_zip), ("new", new_zip)):
        with zipfile.ZipFile(path) as archive:
            assert archive.testzip() is None
            names = archive.namelist()
            assert not any(n.endswith(("/.env", "personal.sqlite", "/config.json")) for n in names), names
            if name == "new":
                assert not any("team/" in n or n.endswith("MIGRATE-FROM-2.md") for n in names), names
            archive.extractall(base / name)
    home = base / "tester"
    data = home / ".db-work"
    data.mkdir(parents=True)
    # 2.0.1 publishes a new service on a tunnel address unless the remote setting is off.
    with sqlite3.connect(data / "personal.sqlite") as db:
        db.execute("CREATE TABLE settings(key TEXT PRIMARY KEY, value TEXT)")
        db.execute("INSERT INTO settings VALUES ('remote_address', 'off')")
    os.chmod(data / "personal.sqlite", 0o600)
    env = {k: v for k, v in os.environ.items() if not k.startswith(("DB_WORK_", "PG"))}
    env.update(HOME=str(home), XDG_DATA_HOME=str(home / "share"), XDG_CONFIG_HOME=str(home / "config"),
               DB_WORK_HOME=str(data), DB_WORK_PORT=str(free_port()), RELEASE_TEST_URI="postgres://u:p@127.0.0.1:1/x")
    cli = home / ".local/bin/db-work"
    cli.parent.mkdir(parents=True)
    original = cli.parent / "old-cli"
    original.touch()
    cli.symlink_to("old-cli")

    def run(*args):
        return subprocess.run(args, env=env, cwd=base, text=True, capture_output=True, check=True).stdout

    def command(*args, launcher=cli):
        out = subprocess.run([launcher, *args, "--json"], env=env, cwd=base, text=True, capture_output=True)
        return json.loads(out.stdout)

    try:
        assert "Installed db-work 2.0.1" in run("bash", base / "old/db-work/install.sh")
        first = command("status")["rows"][0]
        assert first["version"] == "2.0.1", first
        target = base / "target.json"
        target.write_text(json.dumps(dict(alias="release", database="fixture", environment="local", engine="postgres", uri_env="RELEASE_TEST_URI")))
        assert command("target", "add", "--file", target)["ok"]
        command("targets")
        assert command("doctor", "release")["error"]["code"] == "CONNECTION_FAILED"

        out = run("bash", base / "new/db-work/install.sh")
        assert f"Installed db-work {version}" in out, out
        after = command("status")["rows"][0]
        assert after["version"] == version and after["pid"] != first["pid"], (first, after)
        root = home / "share/db-work"
        assert (root / "current/run").resolve() == (root / "current/db-work").resolve()
        assert len([p for p in root.iterdir() if p.name.startswith("release.")]) == 1, "the 2.0.1 release folder should be gone"
        assert command("history")["rows"][0]["stats"]["calls"] == 2
        assert [t["alias"] for t in command("targets")["rows"]] == ["release"]
        assert command("version")["rows"][0]["version"] == version
        view = command("doctor", "release")
        assert view["error"]["code"] == "CONNECTION_FAILED", view
        assert command("remote", "status")["rows"][0]["enabled"] is False

        # A leftover 2.0.1 service on the same home and port is stopped and replaced by v3.
        command("stop")
        old_node = sorted((base / "old/db-work").glob("runtime/linux-x64/node"))[0]
        os.chmod(old_node, 0o755)
        subprocess.Popen([old_node, "--disable-warning=ExperimentalWarning", base / "old/db-work/app/src/server.js"], env=env, cwd=base,
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
        for _ in range(50):
            time.sleep(0.1)
            try:
                with socket.create_connection(("127.0.0.1", int(env["DB_WORK_PORT"])), timeout=0.5):
                    break
            except OSError:
                continue
        replaced = command("status")["rows"][0]
        assert replaced["version"] == version, replaced
        command("stop")
        assert command("status")["ok"]
    finally:
        run("bash", base / "new/db-work/install.sh", "--uninstall")
    assert (data / "personal.sqlite").exists()
    assert cli.resolve() == original
    assert not (home / "config/autostart/db-work.desktop").exists()
print("Linux zip verified: 2.0.1 install, upgrade over a running 2.0.1 service, data kept, leftover 2.0.1 service replaced, uninstall and launcher restore.")
