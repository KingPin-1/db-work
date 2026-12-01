# Install db-work

**Agents:** follow [AGENTS.md](AGENTS.md). It has the exact steps and checks for Linux and Windows.

Extract the ZIP for your system to a local directory: `db-work-{{VERSION}}-linux-x64.zip` for Linux x86-64, `db-work-{{VERSION}}-windows-x64.zip` for Windows x64. The program is a single file. Installing needs no network access or administrator rights.

## 1. Remove an older version

Skip this step if db-work was never installed, or if version 2.x or 3.x is installed: installing again upgrades it in place, stops the running service first and keeps your data. Your connections in `~/.db-work` (`config.json`, `.env` and `personal.sqlite`) are not touched by these steps.

Version 1.x was installed with npm. Check what you have, then remove it.

**Linux**
```bash
command -v db-work && db-work version     # what runs today
npm ls -g db-work --depth=0               # shows the npm install and its folder
npm uninstall -g db-work                  # if npm ls showed ~/.local, add: --prefix ~/.local
hash -r                                   # make the shell forget the old path
command -v db-work || echo "old version removed"
```

**Windows (PowerShell)**
```powershell
Get-Command db-work -All -ErrorAction SilentlyContinue | Format-Table Name, Source
npm ls -g db-work --depth=0
npm uninstall -g db-work
Remove-Item "$env:APPDATA\npm\db-work", "$env:APPDATA\npm\db-work.cmd", "$env:APPDATA\npm\db-work.ps1" -ErrorAction SilentlyContinue
Get-Command db-work -All -ErrorAction SilentlyContinue    # should print nothing
```

## 2. Install

From the extracted directory:

- Linux: `bash install.sh`
- Windows: `powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\install.ps1` (the execution policy setting applies only to this run)

The installer ends with the commands for your terminal.

## 3. Update PATH and check

**Linux.** The launcher is `~/.local/bin/db-work`.
```bash
case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc ;; esac
source ~/.bashrc          # zsh: use ~/.zshrc in both lines
hash -r
command -v db-work        # should print /home/<you>/.local/bin/db-work
db-work version           # should print {{VERSION}}
```

**Windows.** The launcher is `%LOCALAPPDATA%\db-work\bin\db-work.cmd`, and the installer adds its folder to your user PATH. Open a new terminal, or refresh the current PowerShell window:
```powershell
$env:Path = [Environment]::GetEnvironmentVariable('Path', 'User') + ';' + [Environment]::GetEnvironmentVariable('Path', 'Machine')
Get-Command db-work       # should show ...\AppData\Local\db-work\bin\db-work.cmd
db-work version           # should print {{VERSION}}
```
Terminals inside VS Code and other editors keep the old PATH until you restart the editor.

## 4. Add connections

Run `db-work open` and add a connection on the Connections page. The page tests the connection before it saves. If a teammate gave you a connections file, click **Import** instead. Then run `db-work doctor ALIAS` to check a target, and `db-work guide starter` for a prompt to give your agent.

## 5. Tell your agents about db-work

Add a short block to your agent's global instructions so it uses db-work without being asked. Then you can also start a prompt with `DBWORK`, for example `DBWORK how many orders were placed on shop beta last week?`. Copy the block from **Use with an agent** in the dashboard, or print it with `db-work guide agents`. It goes in `~/.claude/CLAUDE.md` for Claude Code, `~/.codex/AGENTS.md` for Codex, `~/.gemini/GEMINI.md` for Gemini CLI, or Settings → Rules → User Rules in Cursor.

## How db-work runs

Nobody needs to start it by hand. The first db-work command, from you or an agent, starts the service. It stops after 30 minutes without use and starts again with the next command.

While it runs, the dashboard is at the address `db-work status` prints, and only this computer can open it. To manage db-work from another computer (for example a computer without a screen), run `db-work remote on`. db-work then also listens on this computer's tunnel network address (such as `tun0`), waits while that network is down, and moves to a new address if it changes. Use `db-work remote on --address IP` for a fixed address and `db-work remote off` to turn it off. **Anyone who can reach that address can open the dashboard without signing in**: they can view connections and Activity, and test, add, edit and disable connections. They cannot run queries, and Export and environment-variable credentials work only on this computer. A firewall on this computer must allow the port shown.

Connections and history stay on this computer in `~/.db-work`, or in `DB_WORK_HOME` if it is set. URIs entered in the browser are stored in plain text in `personal.sqlite` in that directory. History records commands, targets, timings, row counts and outcomes, never query text or results, and entries older than 90 days are deleted automatically.

**Sharing connections:** **Export** on the Connections page downloads all your connections as a JSON file. The file includes each connection URI with its password in plain text, so send it only through a private channel and never commit it. A teammate clicks **Import** to add them. The import preview shows what is new or different before anything is saved, and it does not test the connections; use **Test** afterwards. The CLI equivalents are `db-work export --file PATH` and `db-work import --file PATH [--replace]`.

**Disabling** a connection with the switch in its row hides it from agents and from Test all. It is a convenience, not a security boundary: anyone using this computer can enable it again.

## Uninstall

From the extracted directory, run `bash install.sh --uninstall` or `powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\install.ps1 -Uninstall`. It stops the service and removes the program and the launcher. Your connections and history in `~/.db-work` are kept; delete that folder too for a complete removal.
