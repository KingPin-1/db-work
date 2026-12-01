# Changelog

## 3.1.0

### Added

- Standalone Redis 6.0+ and Valkey 7.2+ support through engine `redis`. List keys, inspect types and TTLs, count keys or elements, and read six built-in types with bounded pages and binary-safe JSON. The dashboard supports Redis setup, TLS and connection checks.
- Redis targets can take their database index from the URI or default to 0. Use `--db N` for one read, list, inspect or count. Redis checks list indexes with keys when the account allows it.
- Redis checks report what they can learn from the account's ACLs and whether reads may affect eviction metadata. Cluster and Sentinel are outside the supported scope. Use v3 for homes with Redis entries. Use a separate MongoDB and PostgreSQL home if you still run 2.0.1.
- Redis `list` accepts `"details": true` to return each key's type, expiry and size with the key. An empty page that still has more to scan says so in a warning.
- Redis URIs of the form `redis://NAME@host` are accepted and connect without signing in, as common Node and Python clients do. An unsupported server version error names the version found.
- The dashboard previews the saved alias, project and environment. Edit Project or Alias to rename a dashboard connection. Its settings and last check move to the new name, and past activity keeps the old name.
- `--file` and `--params-file` accept named pipes and process substitution such as `--file <(echo '{}')` for every engine.

### Changed

- New connection aliases cannot start with `-`, because the command line would read them as options. Existing aliases keep working.
- A failed dashboard save no longer replaces the connection's last check. An edit that leaves the database field untouched keeps the stored name exactly.
- History records the database index used for Redis calls in a new `database` column. 2.0.1 still opens the home, and its `history --json` shows `"database": null` on those rows.
- Redis key lists return any key that fits the 1 MiB response, instead of reserving a fixed margin.

## 3.0.0

db-work is now a single Go program per platform instead of a bundled Node.js runtime. The release ZIP is about 7 MB instead of 82 MB. It reads an existing `~/.db-work` unchanged (same `config.json`, `.env` and `personal.sqlite` schema), so 2.x can still read it after an upgrade. Command-line flags, envelope fields and error codes stay the same apart from the changes below.

### Changed

- **SQL guard.**
  - A `--` comment now also ends at a carriage return, as in PostgreSQL. Before, `SELECT 1 --` followed by a carriage return could hide a function call from the guard.
  - String literals continued on the next line (`E'...'` then `'...'`) are read the way PostgreSQL reads them, keeping the first part's escape rules. Before, this could hide a function call.
  - SQL containing a NUL character is refused.
  - Ordinary reads that 2.0.1 refused are now allowed: subqueries in `FROM` and `JOIN`, `WHERE (...)`, `BETWEEN (...)`, `ORDER BY (...)`, `GROUP BY (...)`, `PARTITION BY (...)`, `LIMIT (...)`, `OFFSET (...)`, `ARRAY(...)`, `ROW(...)`, `AS MATERIALIZED (...)`, `GROUPING SETS (...)`, set operations with parenthesized parts, and statements that start with `(`.
  - `percentile_cont`, `percentile_disc` and `mode` are on the function list.
  - `filter`, `within` and `over` are accepted before `(` only right after a call's `)`, and `rollup` and `cube` only in GROUP BY. 2.0.1 accepted them anywhere, so a database function with one of those names could be called.
  - Unicode spaces outside strings and comments (such as a no-break space) are refused, because PostgreSQL reads them as part of a name.
- **PostgreSQL doctor flags logins that can write.** A login that owns the database, or may insert, update, delete or truncate rows in any table or view, now gets the privileged warning and the flag on the Connections page. 2.x flagged only special role powers such as superuser, so a database owner passed as if it were read-only. Test the connection again to update its flag.
- **Mongo find** sends `allowDiskUse: false`, like aggregate already did.
- **`db-work import --replace`** keeps a disabled target disabled. An entry with `"disabled": true` in the file still disables it. Import in the dashboard is unchanged.
- **Access from other computers is off by default.** A home without a saved setting no longer starts the extra listener; run `db-work remote on`. A setting saved by 2.x is kept. What a remote viewer may do is unchanged.
- **Mongo key order.** Keys stay in the order you write them (request files) and the order the server returns them (rows). 2.x moved keys that look like whole numbers, such as `"2"`, to the front. In a sort like `{"b":1,"2":-1}` that silently made `"2"` the main sort key.
- **Mongo `$date` strings** must be ISO 8601. 2.x sent 1970-01-01 for text it could not read.
- **Stored Mongo regular expressions** come back exactly as stored. 2.x changed `/` to `\/`, dropped the x, l and u options, and failed the whole read when a stored regex had the s option.
- **Mongo guard** also checks inside DBRef-shaped objects and refuses the key `$codeWithScope`. It checks a nested pipeline once; 2.x walked it again at every level, so a request nested a few dozen levels deep could keep the service busy for hours.
- **History** keeps the target only when it is a known alias, so text typed in the alias position by mistake (such as a query) is not stored.
- `db-work remote off` reports an error if the setting cannot be saved, and stops listening anyway.
- **Private certificate authorities for PostgreSQL TLS** come from the system trust store, or `SSL_CERT_FILE` on Linux. `NODE_EXTRA_CA_CERTS` no longer applies.
- **One ZIP per platform** (`linux-x64`, `windows-x64`) instead of one combined ZIP.
- The CLI replaces a running service of another version (for example a leftover 2.x service) with its own.
- **Remote viewers** (with `db-work remote on`):
  - A caller environment sent with a dashboard save or test from another computer is ignored. In 2.x it could replace the URI that had passed the remote check.
  - A URI from another computer must not contain `#` or `;`, and a `?` in the user name or password must be written `%3F`, so the option check reads the URI the same way the driver does.
  - The import preview no longer compares an imported URI with the saved one, which could confirm a password guess.

### Added

- **npm package** `@athartools/db-work` for Linux x64 and Windows x64: `npm install -g @athartools/db-work` puts `db-work` on PATH. Each machine downloads only its own program. The README starts with one line to give your agent; it follows the README's install steps and the setup guide built into db-work. Both were tested, as a pasted prompt, with small models on fresh Linux accounts (including ones where npm needs sudo or its folder is not on PATH).
- **`db-work guide setup`** is a step-by-step checklist for agents: check the install and PATH, add a connection in the browser (or a file), check it, offer the `DBWORK` keyword, and finish with two example prompts.

- **`error.detail`** with `{message, hint?, position?}` from the server when the error is in your own query: PostgreSQL SQLSTATE classes 42, 22, 21 and 0A, and Mongo server errors other than access, network and timeout. At most 1000 characters, with control characters escaped. It is never stored in history or connection checks, and never sent to remote viewers.
- **`--max-text N`** on `find`, `aggregate` and `sql` (N from 100 to 1,000,000, off by default). Longer text becomes `{"db_work_shortened":{"prefix","length"}}` and longer Mongo binary becomes `{"db_work_shortened":{"type":"binary","length"}}`. `meta.shortened_values` counts them and a warning says so.
- **Delete** in a connection's details on the Connections page removes a connection added in the dashboard, with its saved URI and last check, after you confirm. Past activity stays. Connections from `config.json` are removed by editing that file. Works from another computer too, like edit and import.
- **Copy URI** in a connection's details copies its full URI, password included, the same URI Export would write. Like Export, it works only on the computer running db-work, not from another computer. The page never shows the URI.
- A `Content-Security-Policy` header on the dashboard.

### Removed

- The bundled Node.js runtime and npm dependencies.
