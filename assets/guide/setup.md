# Set up db-work

Steps for an agent setting up db-work for the user. Do them in order and check each one. Setup is done only when step 6 is done: the user has two `DBWORK` prompts to try.

Rules:
- Never ask the user to paste a connection URI or password into chat, and never put one in a command or a file yourself. If the user pastes one anyway, do not use it or repeat it: ask them to enter it themselves on the Connections page (or in the `.env` file), and suggest they change that password later, because chat text may be stored.
- Never use sudo. Never write to a database.
- Add `--json` to every db-work command. Each prints one JSON object with `"ok"`.

1. **Check the install.** Run `db-work version --json`. The version must be 3.0.0 or newer. (To update later, run `npm install -g @athartools/db-work` again, adding `--prefix ~/.local` if it was installed into the home folder.)
   - Command not found (only then): run it by full path instead. That is `~/.local/bin/db-work` after a home-folder install, otherwise `"$(npm prefix -g)/bin/db-work"`, or `& "$(npm prefix -g)\db-work.cmd"` in PowerShell. Agents in later sessions need `db-work` on PATH, so ask the user if you may add that folder to PATH, then append `export PATH="FOLDER:$PATH"` (with the real folder) to `~/.profile` and to `~/.bashrc` (or `~/.zshrc` for zsh). Until then, keep using the full path.
   - Version 2.x: an older install comes first on PATH. Tell the user. They remove it with the uninstaller in its old package folder (`bash install.sh --uninstall`, or `install.ps1 -Uninstall`). Their connections in `~/.db-work` stay.
2. **See what exists.** Run `db-work targets --json`. If the database the user needs is listed, go to step 4 with its alias.
3. **Add a target.** Run `db-work open --json` and give the user the `url` from `rows[0]`. Tell them to add the connection on the Connections page: an alias they will recognise (for example `shop:beta`), the engine, the exact database name for MongoDB or PostgreSQL, the environment (`production`, `beta` or `local`) and the URI of a read-only database user. The page tests the connection before it saves. Wait until they say it is saved, then run `db-work targets --json` to get the alias. If they cannot use a browser, use the file way below instead.
4. **Check it.** Run `db-work doctor ALIAS --json`. Report the result and any warnings in plain words. On `ACCESS_DENIED`, `CONNECTION_FAILED`, `TIMEOUT` or `DATABASE_UNAVAILABLE`, tell the user; do not try to fix database permissions.
5. **Offer the DBWORK keyword.** Run `db-work guide agents --json` and read `rows[0].guide`. Ask the user which agent tools they use. Once they agree, append the block to each of their files listed there, keeping what is already in them. If the installed block lists only MongoDB and PostgreSQL, offer the small update and wait for approval.
6. **Finish.** End your last message with two prompts the user can try now, starting with `DBWORK`: pick from the examples in `db-work guide agents` and reword them to use their own aliases. If they skipped step 5, say that `DBWORK` works once the block is in their agent's instructions.

## Three ways to add a target

1. Browser (the usual way): run `db-work open --json`. The user adds the connection and URI on the Connections page. The page tests the connection before it saves. The form previews the alias, project and environment. The user can rename a dashboard connection from Edit by changing Project or Alias and confirming the rename. Past activity keeps the old alias. Afterwards, confirm the alias with `db-work targets --json`.
2. File: ask the user for the alias, engine (`mongo`, `postgres` or `redis`), exact database name for MongoDB or PostgreSQL, and environment. Write `{"alias":"logs:production","engine":"mongo","database":"logs","environment":"production","uri_env":"LOGS_PRODUCTION_URI"}` to a temporary file, run `db-work target add --file FILE --json`, then delete the file. The user then adds the line `LOGS_PRODUCTION_URI=...` to the private `.env` file in DB_WORK_HOME (default `~/.db-work/.env`, on Windows `%USERPROFILE%\.db-work\.env`) in an editor; tell them the exact line to add, and how to open the file (for example `nano ~/.db-work/.env`, or `notepad "$env:USERPROFILE\.db-work\.env"`). On Linux, a user who would rather not use an editor can paste this into their own terminal; it asks for the URI without showing it: `read -rsp 'URI: ' u && printf 'LOGS_PRODUCTION_URI=%s\n' "$u" >> ~/.db-work/.env && unset u`. Values are literal. The service rereads `.env` on every call. A value set in the calling shell overrides it. Use `target edit` to update an existing connection; edit tests the connection before it saves.
3. Shared file: run `db-work import --file connections.json --json` with a file made by Export or `db-work export`. It contains plain-text URIs, so never print or paste it. Existing aliases are skipped unless you pass `--replace`. Import does not test connections.

Use only read-only database identities. Setup and doctor do not create or change database objects.

## Redis and Valkey setup

Use a v3 build that includes `db-work guide redis`. Choose engine `redis` for either product. For file-based setup, save this as `target.json` and run `db-work target add --file target.json --json`:

```json
{"alias":"cache:beta","engine":"redis","environment":"beta","uri_env":"CACHE_URI"}
```

The user sets `CACHE_URI` in their private `.env`. For password-only auth, use `redis://:PASSWORD@cache.example.invalid:6379/0`. For a named ACL account and TLS, use `rediss://reader:PASSWORD@cache.example.invalid:6379/0`. Replace these placeholders in the private file or on the Connections page. A Redis URI with a username and no password opens a connection without sending AUTH. Percent-encode reserved characters in credentials, for example `%40` for `@`. `rediss://` verifies the certificate and host using system trust roots. On Linux, `SSL_CERT_FILE` can point to a private CA bundle.

The Redis target uses the database index from the URI path, such as `/3`, or 0 when the URI has no index. An optional `database` string in the target sets the index. If both the target and the URI specify an index, they must agree. Use a decimal string from 0 to 2147483647 without leading zeroes. Use `--db N` with Redis `list`, `inspect`, `count` or `read` to choose a different index for one call. Keep the flag when paging. The account needs `+select` for indexes other than 0. The dashboard shows the index from the connection.

The user enters the URI directly in the Connections page or their private file, so it stays out of chat, CLI arguments and shell history. A URI saved in the dashboard is stored in plaintext on the service computer. Local Copy URI and Export include passwords. Keep those copies private.

Ask the database owner to provision a dedicated read account. The recommended Redis ACL is `ACL SETUSER reader on >PASSWORD ~* +@read`, with a private password in place of `PASSWORD`. This works for database 0. Add these grants as needed:

- `+select` allows db-work to select a database other than 0.
- `+info` lets db-work check the server product, version and mode and list indexes with keys.
- `+acl|whoami` lets `doctor` report which account the connection uses.
- `+client|no-touch` lets supported servers avoid changing eviction metadata when db-work reads.

An ordinary reader can get `acl_assessment:"unknown"` from `doctor`. Check the account's rules with the database owner. An ACL can apply across logical databases.

A home with only MongoDB and PostgreSQL entries can still be shared with 2.0.1. Once you add Redis, use v3 for that home. If you need both builds, set a separate `DB_WORK_HOME` and port for Redis-enabled v3. To return a home to 2.0.1, first remove dashboard Redis targets and file-based Redis definitions (ask the user first), or restore a pre-Redis backup into a separate home. Disabling targets leaves them in the home.

## Optional legacy team template
Run `db-work setup` to create placeholder ~/.db-work/config.json and .env files. Either existing file causes refusal. Use `--template PATH` for an approved nonsecret team config. For isolated environments set DB_WORK_HOME to an absolute directory. Repository .env files are never loaded.

Copy only a nonsecret team config; fill your own private credentials. Never copy another person's .env. Environment values override matching private .env values, even an explicitly empty environment value. Dotenv values are literal: no dollar expansion, escaping, interpolation or shell execution. Matching outer quotes are removed; comments must occupy their own lines. Do not pass credentials as CLI arguments. Restrict file ACLs on Windows; POSIX modes alone do not configure Windows ACLs.

Config version 1 strictly accepts connections and targets. Mongo connections have engine `mongo` and uri_env; the URI supplies authentication source/mechanism. PostgreSQL connections have engine `postgres` and either uri_env or host/port/user_env/password_env, optionally ssl. ssl true validates server certificates; a private CA comes from the system trust store, or SSL_CERT_FILE on Linux. URI sslmode require/verify-ca/verify-full also validates certificates; disable turns TLS off. Other URI query settings are intentionally ignored. Database always comes from the target, including when the URI contains a different database. Shared connections do not imply shared database permissions.

Redis connections have engine `redis` and `uri_env`, for example `{"engine":"redis","uri_env":"CACHE_URI"}`.

Targets require connection, exact database, environment (production/beta/local), shared_with string array; notes are optional. Unknown keys/references fail. Do not put passwords in notes or names. The CLI cannot identify arbitrary secret text embedded in fields intended to be nonsecret. targets prints only the target map, never connection configuration.

No database discovery across the server is required. Add only authorized exact database targets. Known ACCESS_DENIED results are gaps to report, never repair automatically.
