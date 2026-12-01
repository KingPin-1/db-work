# db-work: agent setup guide

Follow these steps in order. Each step has a check. If a check fails, stop and use the troubleshooting table at the end. Installing needs no administrator rights and no network access.

Rules:
- Never ask the user to paste a connection URI or password into chat. Never put one in a command argument, an output, or a report. Credentials go only into the browser form (step 4A) or into the private `.env` file (step 4B).
- Never run database writes, and never create or grant database users. db-work only reads.
- Add `--json` to every db-work command. Each one prints one JSON object. On success it has `"ok": true`. On failure it has `"ok": false` and `error.code`, and the exit code is 1.

## 1. Find the platform and the package directory

The package directory is the extracted `db-work` folder that contains this file and the installer: `install.sh` and `db-work` on Linux, `install.ps1` and `db-work.exe` on Windows. If you only have the ZIP, extract it to a new empty directory first:

| Shell | Extract command |
|---|---|
| Linux bash | `mkdir -p ~/db-work-pkg && unzip -q db-work-*-linux-x64.zip -d ~/db-work-pkg` (without `unzip`: `python3 -m zipfile -e db-work-*-linux-x64.zip ~/db-work-pkg`) |
| Windows PowerShell | `Expand-Archive -Path .\db-work-*-windows-x64.zip -DestinationPath "$env:USERPROFILE\db-work-pkg" -Force` |

Then change to `<destination>/db-work`. Supported platforms are Linux x86-64 and Windows x64. On Windows, use PowerShell. Git Bash also works if you call the same commands through `powershell.exe`.

## 1b. Check for an older version

Check whether db-work is already installed: on Linux `command -v db-work && db-work version --json`, in PowerShell `Get-Command db-work -All -ErrorAction SilentlyContinue`.

- **2.x or 3.x already installed:** go to step 2. Installing again upgrades it in place. It stops the running service first.
- **1.x from npm:** ask the user before removing it. Then follow "1. Remove an older version" in INSTALL.md.
- **Never delete** `~/.db-work`. db-work reads its `config.json`, `.env` and `personal.sqlite` unchanged.

## 2. Install

| Platform | Run from the package directory |
|---|---|
| Linux | `bash install.sh` |
| Windows (PowerShell, Git Bash or cmd) | `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./install.ps1` |

Check: the exit code is 0 and the output contains `Installed db-work {{VERSION}} at`. Running it again upgrades in place. Saved connections and history are kept. Nobody needs to start the service: any db-work command starts it, and it stops after 30 minutes without use.

## 3. Use the launcher in this shell

The installer ends with a **Next steps** block. It is written for the user's terminal: a line that puts the launcher on PATH for that terminal, then the first commands to run.

You should call the launcher by its full path instead. Many agent tools start a new shell for each command, so a PATH change does not carry over between commands. The full path works in every command:

| Shell | Launcher full path |
|---|---|
| Linux bash | `"$HOME/.local/bin/db-work"` |
| PowerShell | `& "$env:LOCALAPPDATA\db-work\bin\db-work.cmd"` |
| Git Bash on Windows | `"$(cygpath -u "$LOCALAPPDATA")/db-work/bin/db-work"` |
| cmd | `"%LOCALAPPDATA%\db-work\bin\db-work.cmd"` |

Commands in the rest of this guide, such as `targets --json`, are run through that launcher.

Check: `version --json` returns `"version":"{{VERSION}}"`. Next, `status --json` returns `"ok":true` and a `url` row. If a plain `db-work` reports another version, an older install comes first on the user's PATH. Tell the user to follow "3. Update PATH and check" in INSTALL.md for their terminal.

Run `targets --json` to see the targets that already exist. If the alias you need is listed, skip to step 5.

## 4. Add a target

If the user has a connections file exported from a teammate's db-work (a JSON file with `"db_work_export": 1`), use 4C. Otherwise you need four facts from the user: an **alias** (a short name such as `logs`), the **engine** (`mongo` or `postgres`), the exact **database** name, and the **environment** (`production`, `beta` or `local`). Ask for these values. They are not secret.

Choose 4A when the user is at this computer and can use a browser. Otherwise use 4B.

### 4A. The user enters the URI in the browser

1. Run `open --json`. It opens the Connections page and prints its URL. If no browser opens, give the user the `url` from the output.
2. Tell the user to click **Add connection** and enter the four facts and the connection URI. The page tests the connection before it saves.
3. Wait until the user says it is saved. Then run `targets --json` and confirm that the alias is listed.

### 4B. The URI goes in the private `.env` file

1. Write a target file. Use any directory except the package directory. `uri_env` is the name of the environment variable that will hold the URI:
   ```json
   {"alias":"logs","engine":"mongo","database":"logs","environment":"production","uri_env":"LOGS_URI"}
   ```
2. Run `target add --file target.json --json`. This only saves the reference. It does not need the credential yet. To change an existing alias, use `target edit` instead. Edit tests the connection, so the credential must already be set.
3. Ask the user to add one line to the private file in an editor and save it:
   `LOGS_URI=mongodb://user:password@host:27017/logs`
   - Linux: `~/.db-work/.env`. Create it first with `install -D -m 600 /dev/null ~/.db-work/.env` if it does not exist.
   - Windows: `%USERPROFILE%\.db-work\.env`. Create it first with `New-Item -ItemType File -Force "$env:USERPROFILE\.db-work\.env"` if it does not exist.
   Values are literal: no quotes are needed, and nothing is expanded. Postgres URIs start with `postgres://` or `postgresql://`. Mongo URIs start with `mongodb://` or `mongodb+srv://`. The URI should belong to a read-only database user.

The service rereads `.env` on every call, so a restart is not needed. If `DB_WORK_HOME` is set, the file is in that directory instead of `~/.db-work`.

### 4C. Import a teammate's connections file

The file contains connection URIs with passwords in plain text. Do not print it, open it in your output, copy it into a repository, or paste it into chat.

1. Run `import --file PATH --json`. Each row has an `alias` and a `result`: `imported`, `replaced`, `skipped` (the alias already exists), or `failed` with a `message`.
2. If aliases were `skipped`, ask the user whether to replace them. If yes, run `import --file PATH --replace --json`. Targets the user disabled stay disabled.
3. A row with `needs_env` was exported without a credential. Handle it as in step 4B, item 3, with that variable name.
4. Import does not test connections. Run step 5 for each imported alias.

To create a file for teammates, the user clicks **Export** on the Connections page, or you run `export --file PATH --json`. The command refuses to overwrite an existing file. Its `without_credentials` list names targets whose credential was not available.

## 5. Verify the target

Run `doctor ALIAS --json`.
- `"ok":true`: the target works. Report the target, the database, and any `warnings` (for example, a privileged role).
- `"ok":false`: look up `error.code` in the table below. Report it to the user. Do not try to fix database permissions.

Then run `guide --json` once and read `rows[0].guide`. It gives the investigation workflow: `list`, `inspect`, `find`, `aggregate`, `count`, `sql`, `explain`. `guide shells` explains how to pass queries through files in each shell.

## 6. Tell the user's agents about db-work

Run `guide agents --json` and read `rows[0].guide`. It has a short block for the user's global agent instructions. It makes their agents use db-work for database questions, and lets them start a prompt with `DBWORK`.

1. Ask the user whether to add it, and for which tools: Claude Code, Codex, Gemini CLI or Cursor.
2. For each tool they choose, append the block to the file listed in the guide. Create the file if it does not exist. Never replace or reorder existing content. Skip a file that already mentions `db-work guide`. For Cursor, give the user the block to paste under Settings → Rules → User Rules.
3. Tell the user which files you changed, and that new agent sessions pick it up.

Check: each chosen file contains `db-work guide` exactly once.

## 7. Access from other computers (only if the user asks)

The dashboard is reachable only from this computer. On a computer without a screen that is managed from another one, the user can run `remote on --json`. That opens the dashboard on this computer's tunnel network address (for example `tun0`), or on a fixed address with `remote on --address IP --json`. Anyone who can reach that address can then manage connections without signing in. Export and environment-variable credentials stay on this computer. `remote off --json` turns it off again. Only do this when the user asks for it.

## Troubleshooting

| Symptom or `error.code` | Action |
|---|---|
| `Requires Linux x86-64` / `Requires Windows x64` | Platform not supported. Stop. |
| `Existing regular file at ~/.local/bin/db-work` (Linux) | Ask the user before moving that file. Then rerun the installer. |
| `Service is still stopping` (Windows) | Wait a few seconds and rerun the installer. |
| `CONFIG_ERROR` with "required private environment value is missing" | The `.env` line from step 4B is missing, misspelled, or saved in another directory. |
| `ACCESS_DENIED` | The credentials are wrong or the user lacks read access to that database. Report it. |
| `CONNECTION_FAILED`, `SERVER_SELECTION`, `TIMEOUT` | Network or firewall problem. Report it to the user. |
| `DATABASE_UNAVAILABLE` | The database name is wrong. Check it with the user. |
| `SERVICE` "Port is in use by another service" | Set `DB_WORK_PORT` to a free port (for example 18555) in the environment, then retry. |
| `SERVICE` "failed to start" | Run `serve` in the foreground and read its error output. Stop it with Ctrl+C. |
| `UNKNOWN_TARGET` | Run `targets --json` and use an exact listed alias. |
| `TARGET_DISABLED` | The user disabled this connection in the dashboard. Tell them; only they can enable it on the Connections page. |

## Uninstall

Run this from the package directory: `bash install.sh --uninstall` on Linux, or `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./install.ps1 -Uninstall` on Windows. It stops the service and removes the program and the launcher. Connections and history in `~/.db-work` are kept. Delete that directory only if the user asks.
