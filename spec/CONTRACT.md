# db-work contract

This is the behaviour v3 keeps from 2.0.1, plus the intended differences listed at the end. The black-box suite in `blackbox/` checks it against both the 2.0.1 Node build and the v3 Go build. Where the two differ on purpose, the test names the difference (`differs:N`).

## Processes

- `db-work` is one program. Most commands are sent to a local service on `127.0.0.1:PORT`. Any command starts the service when it is not running. Nobody needs to start or stop it by hand.
- Commands that run without the service: `guide`, `help`, `version`, `setup`, `serve`, and any command with `--help`.
- Service commands: `status`, `open`, `stop`, `history`, `target add|edit`, `export`, `import`, `remote`. Investigation commands (`targets`, `doctor`, `list`, `inspect`, `find`, `aggregate`, `count`, `sql`, `explain`) are sent to the service as `POST /api/run`.
- `DB_WORK_HOME` sets the data directory (default `~/.db-work`), made absolute. `DB_WORK_PORT` sets the port. Without it the port is `18000 + parseInt(sha256hex(home)[0:4], 16) % 12000`.
- The client starts the service as a detached copy of itself (`serve`), with `DB_WORK_HOME` set to the absolute home and the user's home directory as working directory. It polls `/api/status` every 80 ms, up to 80 times.
- `/api/status` returns `{app:"db-work", version, instance, url, pid}`. `instance` is `sha256hex(home)`. If the port answers with another app or instance the client fails with `SERVICE` "Port is in use by another service. Choose DB_WORK_PORT."
- A service that is stopping answers `503 {error:{code:"STOPPING"}}` or resets connections. The client waits up to 10 s for the port to go quiet, then starts a new service. An investigation command that hits a stopping service is retried once.
- `stop` asks the service to stop, waits up to 10 s for the port to close and returns `{ok:true, pid}` (`pid` is null when nothing was running).
- Idle stop: the service stops after `DB_WORK_IDLE_MINUTES` (default 30, minimum 1) minutes without an `/api/` request. It checks every `min(60 s, idle/4)`. Stopping waits for requests in progress.
- On start the service sets umask 077, opens the store, marks `running` history rows as `interrupted`, prunes history older than 90 days (and every 6 hours), and applies the remote setting.
- A second service on the same port fails to bind, prints the error code to stderr and exits with status 1. Two clients starting at once end up with one service.

## Command line

- `db-work` alone is `db-work guide`. `--help` as the first argument is `guide --help`. `--version` as the first argument is `version`.
- Flags are long options only. A short option (`-x`) is `USAGE` "Unsupported short option. Use --help." An unknown or repeated flag is `USAGE` "Unsupported or repeated command flag. Use --help." Value flags need a value that does not start with `--`, else `USAGE` "Flag requires a value."
- `--json`, `--help` and `--all` take no value. Every investigation command accepts `--json` and `--help`.
- Positional counts per command, else `USAGE` "Incorrect positional arguments. Use --help." (not checked with `--help`):

| Command | Positions | Flags |
|---|---|---|
| guide, help | 0 to 1 | |
| version, targets | 0 | |
| setup | 0 | template |
| doctor | 1 | |
| list | 1 | all |
| inspect | 2 | sample, file |
| find, aggregate | 2 | file, max-text (v3) |
| count | 2 | file |
| sql | 1 | file, params-file, pagesize, page_no, max-text (v3) |
| explain | 1 to 2 | file, params-file |

- Unknown command: `USAGE` "Unknown command. Run db-work guide."
- `--help` prints `{help:"db-work <usage>\nAll commands support --help and --json. ..."}` for investigation commands, and `{help:"db-work <usage>"}` for service commands.
- `guide [TOPIC]` topics: setup, mongo, postgres, output, safety, recipes, shells, starter, agents. Anything else is `USAGE`.
- Human mode prints `guide` text and `version` as plain text. Other results print `COMMAND: N row(s)` (plus ` — ALIAS / DATABASE` with a target) and the rows as indented JSON to stdout. Dates `{"$date":{"$numberLong":"N"}}` show as ISO text. Output longer than 12,000 characters is cut with a note. Warnings, truncation notes and errors go to stderr. Control characters are shown as `\uXXXX` (tab and newline are kept).
- `remote on|off|status` prints a short text summary in human mode.

## Envelope

`--json` prints exactly one line, a JSON object, to stdout. The exit status is 1 when `ok` is false.

```
{ok, command, target, count, rows, meta, warnings, next, error?}
meta: {duration_ms, pagesize, page_no, has_more, truncated, truncation_reason, query_timeout_ms, ...command meta, serialized_row_bytes}
target: {alias, engine, database, environment, shared_with}
error: {code, message, driver_code?, driver_code_name?, error_class?, detail? (v3)}
```

- `count` is the number of returned rows. `query_timeout_ms` is 30000 for PostgreSQL, 10000 for Mongo, null without a target.
- Errors raised while running a command have `next:["Run db-work guide or the command with --help."]` and a meta without `serialized_row_bytes`. Errors raised in the client (service unreachable, bad local arguments) have `next:[]` and `serialized_row_bytes:2`.
- `error.driver_code` is set when the error code is 1 to 8 digits or 5 characters of `[0-9A-Z]` (so `USAGE` has `driver_code:"USAGE"`). `error_class` is the JavaScript error class name for known driver and plain errors (validation errors report `"Error"`).
- Error categories: ACCESS_DENIED (13, 18, 28000, 28P01, 42501), SERVER_SELECTION, TIMEOUT (50, 262, 57014, 55P03, ETIMEDOUT, timeout errors, PostgreSQL read deadlines), CONNECTION_FAILED (ECONNREFUSED, ENOTFOUND, EHOSTUNREACH, ECONNRESET), DATABASE_UNAVAILABLE (3D000), CONNECTION_CONFIG, SERVER_COMPATIBILITY, DRIVER_OPTIONS, DATABASE_ERROR (anything else). Validation codes: USAGE, INVALID_INPUT, INPUT_FILE, CONFIG_ERROR, CONFIG_EXISTS, UNKNOWN_TARGET, OBJECT_NOT_FOUND, SQL_REJECTED, UNSUPPORTED_FUNCTION, TARGET_DISABLED, FORBIDDEN, SERVICE, STOPPING.
- Raw driver messages, URIs and query text never appear in errors.

### Budgets

- The whole envelope has a 1 MiB budget. The row budget is `1 MiB - (bytes of the envelope with no rows + 512)`.
- If that overhead is already 1 MiB or more, meta is replaced by the fixed keys with `truncation_reason:"metadata_byte_budget"`, `has_more:true`, `truncated:true`, and warnings by "Oversized metadata omitted. Narrow the query or projection."
- Rows are added in order while `2 + sum(row bytes + 1 per separator)` fits. A row that does not fit stops the list: `byte_budget`, or `oversized_document` when it is the first row. More rows than `pagesize` gives `row_budget`. Any of these sets `has_more` and `truncated`, and adds a `next` hint. Values are never shortened (except with `--max-text`, v3).
- Mongo rows are canonical Extended JSON. PostgreSQL rows are arrays.

## Configuration

- Files in the home: `config.json`, `.env`, `personal.sqlite`. Repository `.env` files are never read.
- Text files may be UTF-8 (BOM allowed) or UTF-16 with a BOM.
- `.env`: lines split on `\n` or `\r\n` only (a lone `\r` stays in the line and makes it invalid unless at the end). Each line is trimmed with JavaScript `trim()`. Empty lines and lines starting with `#` are skipped. A line is `[export ]KEY = VALUE` with KEY `[A-Za-z_][A-Za-z0-9_]*`. A value starting with a quote must end with the same quote and loses both. No expansion. Later keys win. A bad line is `CONFIG_ERROR` "Invalid line in private .env file." An unclosed quote is `CONFIG_ERROR` "Unclosed quote in private .env."
- A credential comes from the caller's environment first (even when set to an empty string, which then fails), then `.env` (and URIs saved in the dashboard). A missing or empty value is `CONFIG_ERROR`.
- `config.json` is strict: `{version:1, connections, targets}`. Mongo connections are `{engine:"mongo", uri_env}`. PostgreSQL connections are either `{engine:"postgres", uri_env, ssl?}` or `{engine:"postgres", host, port?, user_env, password_env, ssl?}`. Targets are `{connection, database, environment, shared_with, notes?}`. Environment is production, beta or local. One legacy label from earlier internal use is still accepted and reported as production.
- `setup [--template PATH]` writes `config.json` (validated template, 2-space JSON) and a `.env` with one empty line per key, refusing either existing file (`CONFIG_EXISTS`).

## Inputs

- `--file PATH` or `-` for stdin. Only one input per command may be stdin. Files and stdin are limited to 4 MiB (`INVALID_INPUT` "Input exceeds 4 MiB."). An unreadable file is `INPUT_FILE`.
- JSON inputs are checked for numbers before parsing: a non-finite literal or an integer outside +-(2^53-1) is `INVALID_INPUT`.
- Mongo inputs are canonical Extended JSON. Plain integers become Int32 when they fit, else Int64. Other numbers are Double. `1.0` is Int32.
- Mongo `find`: `{filter, projection, sort, pagesize, page_no}`. `aggregate`: `{pipeline, pagesize, page_no}`. `count` and `inspect --file`: a filter document. Unknown keys fail. `pagesize` 1 to 200 (default 20). `page_no` from 1, skipping at most 10,000 records. Sort values are 1, -1 or `{$meta:"textScore"}`.
- PostgreSQL `sql`/`explain`: one SQL text. `--params-file`: a JSON array. Parameters are sent as text with unknown type: null is NULL, numbers and booleans use their JSON text, arrays become PostgreSQL array literals, objects become JSON text. `inspect --file`: `{columns:[1 to 20 exact column names]}`, sampled with `--sample` 1 to 20 (default 2).

## Guards

- SQL: one `SELECT` or `WITH` statement (an optional trailing `;`). Comments, strings, quoted identifiers and dollar quotes are skipped. Forbidden words anywhere: insert, update, delete, merge, create, alter, drop, truncate, grant, revoke, vacuum, analyze, analyse, explain, copy, call, do, begin, start, commit, rollback, savepoint, release, set, reset, show, discard, prepare, execute, deallocate, listen, unlisten, notify, refresh, reindex, cluster, checkpoint, security, label, comment, lock, into, returning, operator, tablesample, and `FOR SHARE|KEY|NO|UPDATE`. A word before `(` must be an allowlisted function, optionally `pg_catalog.`-qualified, or a syntax word. Quoted function names fail. Codes: `SQL_REJECTED`, `UNSUPPORTED_FUNCTION`, `INVALID_INPUT` (lexing).
- Mongo: `$out`, `$merge`, `$where`, `$function`, `$accumulator` and BSON Code are rejected at any depth. Every pipeline stage (including `$lookup`/`$unionWith` pipelines and `$facet` branches) must be one of the allowlisted read stages. Code `INVALID_INPUT`.
- PostgreSQL runs in `BEGIN READ ONLY` with startup settings `default_transaction_read_only=on`, `statement_timeout=30000`, `lock_timeout=3000`, `timezone=UTC`, `search_path=pg_catalog,public`, `standard_conforming_strings=on`, application name `db-work`.
- Mongo: pool of 2, no retries, 10 s server selection and connect timeouts, about 10 s per operation, `allowDiskUse:false` on aggregate.
- Targets whose notes mention root, superuser or privileged get a warning.
- `doctor` warns "Privileged account detected" for a PostgreSQL login with superuser, create role, create database, replication or bypass row security (directly or through a role), or one that owns the database or holds insert, update, delete or truncate on any table or view outside the system schemas; and for a Mongo login with a root, dbOwner, readWrite, dbAdmin, userAdmin, clusterAdmin, restore or backup role.

## Paging

- Mongo find: skip `(page_no-1)*pagesize`, limit `pagesize+1`. Aggregate: `$skip` (when not 0) and `$limit pagesize+1` appended to the pipeline.
- PostgreSQL sql: a server cursor, skipping the offset and fetching `pagesize+1` rows, all under one 30 s deadline.
- A fetched extra row becomes `row_budget`, `has_more:true`.

## Service API

- Loopback listener only accepts `Host: 127.0.0.1:PORT` or `localhost:PORT`. The remote listener only accepts `Host: ADDRESS:PORT`. Anything else is `403 FORBIDDEN`.
- POST bodies need the exact header `Content-Type: application/json` and are limited to 26 MiB locally and 4 MiB remotely.
- Routes: `GET /api/status|info|keys|targets|stats|history|agent-snippet|remote`, `GET /`, `/app.js`, `/style.css`, `POST /api/targets|targets/test|targets/disable|targets/delete|targets/uri|export|import/preview|import|clear|stop|remote|run`. Unknown routes are `404 {error:{message:"Unknown route."}}`. Errors are `400 {ok:false,error}` or `403` for `FORBIDDEN`.
- Local only: keys, remote, export, targets/uri, clear, stop. From the remote listener `/api/run` only allows `doctor TARGET` without stdin or caller environment, and env-key credentials are refused.
- Disabled targets are hidden from agents (`TARGET_DISABLED`), but can still be tested and edited in the dashboard.
- `POST /api/targets/delete {alias}` removes a dashboard target with its saved credentials and last check, and its disabled flag unless a config.json target of that alias remains. A config.json-only alias is `INVALID_INPUT`; an unknown alias is `UNKNOWN_TARGET`. History rows stay.
- `POST /api/targets/uri {alias}` returns `{alias, uri}` with the full URI as Export builds it. `CONFIG_ERROR` when the credential is not set. Not stored in history.

## Data files

`personal.sqlite` (WAL) has five tables, unchanged from 2.0.1:

```
targets(alias TEXT PRIMARY KEY, value TEXT NOT NULL)        -- JSON {id, created, connection, uri?, target}
history(id INTEGER PRIMARY KEY, started INTEGER, command TEXT, target TEXT, outcome TEXT DEFAULT 'running', duration INTEGER, rows INTEGER)
disabled(alias TEXT PRIMARY KEY)
checks(alias TEXT PRIMARY KEY, started INTEGER, outcome TEXT, duration INTEGER, detail TEXT)
settings(key TEXT PRIMARY KEY, value TEXT)                  -- remote_address: off | auto | IP
```

History stores command, target, timing, row count and outcome, never query text or results. In v3 an unknown alias is stored as an empty target.

## Intended differences in v3

1. SQL guard: `\r` ends `--` comments; PostgreSQL string continuation (literals separated by whitespace with a newline join and keep the first part's escape mode); NUL bytes are rejected; reserved words (from, where, between, limit, offset, union, except, intersect, array, row) may come before `(`; `by` after order/group/partition, `materialized` after as/not, `sets` after grouping, `group` after within, `join` after `)` or a name may come before `(`; a statement may start with `(`; percentile_cont, percentile_disc and mode are allowed. Approved on 2026-11-22 as well: `filter`, `within` and `over` count as grammar only right after `)`, and `rollup` and `cube` only where a GROUP BY element starts (2.0.1 allowed all five anywhere, so a user function with such a name could be called); Unicode spaces outside strings and comments (U+00A0, U+2028, U+FEFF and the rest) are refused as unsupported tokens, because PostgreSQL reads them as part of a name.
2. Mongo `find` sends `allowDiskUse:false`.
3. CLI `import --replace` keeps disabled targets disabled. A file entry with `disabled:true` still disables. Dashboard import is unchanged.
4. A missing remote setting means off. A setting saved by 2.0.1 is kept.
5. `error.detail` `{message, hint?, position?}` (at most 1,000 characters, control characters escaped) for PostgreSQL SQLSTATE classes 42, 22, 21, 0A and Mongo server command errors other than auth, network and timeout, only for the agent's own query. Never stored, never sent to remote viewers.
6. `--max-text N` (100 to 1,000,000) on find, aggregate and sql shortens longer strings to `{"db_work_shortened":{"prefix","length"}}` and long Mongo binary to `{"db_work_shortened":{"type":"binary","length"}}`, adds `meta.shortened_values` and a warning. Lengths count UTF-16 code units, like JavaScript.
7. PostgreSQL TLS trusts the system store (or `SSL_CERT_FILE` on Linux). `NODE_EXTRA_CA_CERTS` no longer applies.
8. Mongo key order is kept exactly, in requests and in returned rows.
9. One zip per platform.
10. Stored Mongo regular expressions come back exactly as stored, `{"$regularExpression":{"pattern","options"}}`, and inspect names their type `BSONRegExp`. 2.0.1 converted them through JavaScript RegExp: `/` became `\/`, the x, l and u options were dropped, and a regex with the s option made the whole read fail with DATABASE_ERROR.
11. Mongo `$date` strings must be ISO 8601 (date-only forms are UTC, date-time forms without an offset are local time, days up to 31 roll over as in V8). Other text is INVALID_INPUT; 2.0.1 sent 1970-01-01 or V8's guess.
12. The Mongo guard also checks inside DBRef-shaped objects (`$ref`/`$id`), and refuses the key `$codeWithScope` like `$code`.

Wording: the remote access text describes access from other computers, and the docs and examples are neutral.
