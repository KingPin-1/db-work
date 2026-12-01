# db-work contract

This is the behaviour v3 keeps from 2.0.1, plus the intended differences listed at the end. The black-box suite in `blackbox/` checks it against both the 2.0.1 Node build and the v3 Go build. Where the two differ on purpose, the test names the difference (`differs:N`).

## Processes

- `db-work` is one program. Most commands are sent to a local service on `127.0.0.1:PORT`. Any command starts the service when it is not running. Nobody needs to start or stop it by hand.
- Commands that run without the service: `guide`, `help`, `version`, `setup`, `serve`, and any command with `--help`.
- Service commands: `status`, `open`, `stop`, `history`, `target add|edit`, `export`, `import`, `remote`. Investigation commands (`targets`, `doctor`, `list`, `inspect`, `find`, `aggregate`, `count`, `sql`, `explain`, `read` in v3) are sent to the service as `POST /api/run`.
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
| list | 1 | all, file (Redis only), db (Redis only) |
| inspect | 2, or 1 with a Redis key file | sample, file, db (Redis only) |
| find, aggregate | 2 | file, max-text (v3) |
| count | 2 for Mongo, 1 or 2 for Redis | file, db (Redis only) |
| read (Redis only) | 1 | file, max-text, db |
| sql | 1 | file, params-file, pagesize, page_no, max-text (v3) |
| explain | 1 to 2 | file, params-file |

- Unknown command: `USAGE` "Unknown command. Run db-work guide."
- `--help` prints `{help:"db-work <usage>\nAll commands support --help and --json. ..."}` for investigation commands, and `{help:"db-work <usage>"}` for service commands.
- `guide [TOPIC]` topics: setup, mongo, postgres, redis (v3), output, safety, recipes, shells, starter, agents. Anything else is `USAGE`.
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

- `count` is the number of returned rows. `query_timeout_ms` is 30000 for PostgreSQL, 10000 for Mongo and Redis, null without a target.
- Errors raised while running a command have `next:["Run db-work guide or the command with --help."]` and a meta without `serialized_row_bytes`. Errors raised in the client (service unreachable, bad local arguments) have `next:[]` and `serialized_row_bytes:2`.
- `error.driver_code` is set when the error code is 1 to 8 digits or 5 characters of `[0-9A-Z]` (so `USAGE` has `driver_code:"USAGE"`). `error_class` is the JavaScript error class name for known driver and plain errors (validation errors report `"Error"`).
- Error categories: ACCESS_DENIED (13, 18, 28000, 28P01, 42501), SERVER_SELECTION, TIMEOUT (50, 262, 57014, 55P03, ETIMEDOUT, timeout errors, PostgreSQL read deadlines), CONNECTION_FAILED (ECONNREFUSED, ENOTFOUND, EHOSTUNREACH, ECONNRESET), DATABASE_UNAVAILABLE (3D000), CONNECTION_CONFIG, SERVER_COMPATIBILITY, DRIVER_OPTIONS, DATABASE_ERROR (anything else). Validation codes: USAGE, INVALID_INPUT, INPUT_FILE, CONFIG_ERROR, CONFIG_EXISTS, UNKNOWN_TARGET, OBJECT_NOT_FOUND, SQL_REJECTED, UNSUPPORTED_FUNCTION, TARGET_DISABLED, FORBIDDEN, SERVICE, STOPPING.
- Raw driver messages, URIs and query text never appear in errors.

### Budgets

- The whole envelope has a 1 MiB budget. Except for Redis list, the row budget is `1 MiB - (bytes of the envelope with no rows + 512)`.
- If that overhead is already 1 MiB or more, meta is replaced by the fixed keys with `truncation_reason:"metadata_byte_budget"`, `has_more:true`, `truncated:true`, and warnings by "Oversized metadata omitted. Narrow the query or projection."
- Rows are added in order while `2 + sum(row bytes + 1 per separator)` fits. A row that does not fit stops the list: `byte_budget`, or `oversized_document` when it is the first row. More rows than `pagesize` gives `row_budget`. Any of these sets `has_more` and `truncated`, and adds a `next` hint. Values are never shortened (except with `--max-text`, v3).
- Mongo rows are canonical Extended JSON. PostgreSQL rows are arrays.

## Configuration

- Files in the home: `config.json`, `.env`, `personal.sqlite`. Repository `.env` files are never read.
- Text files may be UTF-8 (BOM allowed) or UTF-16 with a BOM.
- `.env`: lines split on `\n` or `\r\n` only (a lone `\r` stays in the line and makes it invalid unless at the end). Each line is trimmed with JavaScript `trim()`. Empty lines and lines starting with `#` are skipped. A line is `[export ]KEY = VALUE` with KEY `[A-Za-z_][A-Za-z0-9_]*`. A value starting with a quote must end with the same quote and loses both. No expansion. Later keys win. A bad line is `CONFIG_ERROR` "Invalid line in private .env file." An unclosed quote is `CONFIG_ERROR` "Unclosed quote in private .env."
- A credential comes from the caller's environment first (even when set to an empty string, which then fails), then `.env` (and URIs saved in the dashboard). A missing or empty value is `CONFIG_ERROR`.
- `config.json` is strict: `{version:1, connections, targets}`. Mongo connections are `{engine:"mongo", uri_env}`. PostgreSQL connections are either `{engine:"postgres", uri_env, ssl?}` or `{engine:"postgres", host, port?, user_env, password_env, ssl?}`. Redis connections are `{engine:"redis", uri_env}` in v3. Targets are `{connection, database, environment, shared_with, notes?}`. The `database` field is optional for Redis. Environment is production, beta or local. One legacy label from earlier internal use is still accepted and reported as production.
- `setup [--template PATH]` writes `config.json` (validated template, 2-space JSON) and a `.env` with one empty line per key, refusing either existing file (`CONFIG_EXISTS`).

## Inputs

- `--file PATH` or `-` for stdin. Only one input per command may be stdin. Files and stdin are limited to 4 MiB (`INVALID_INPUT` "Input exceeds 4 MiB."). An unreadable file is `INPUT_FILE`. Relative paths resolve from the caller’s working directory. The CLI reads special files, such as FIFOs and Bash process substitution pipes, in flag order. The service opens regular files.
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
- POST bodies need the exact header `Content-Type: application/json` and are limited to 26 MiB locally and 4 MiB remotely. Local `/api/run` allows 50 MiB for the JSON encoding of two input files.
- Routes: `GET /api/status|info|keys|targets|stats|history|agent-snippet|remote`, `GET /`, `/app.js`, `/style.css`, `POST /api/targets|targets/test|targets/disable|targets/delete|targets/uri|export|import/preview|import|clear|stop|remote|run`. Unknown routes are `404 {error:{message:"Unknown route."}}`. Errors are `400 {ok:false,error}` or `403` for `FORBIDDEN`.
- Local only: keys, remote, export, targets/uri, clear, stop. From the remote listener `/api/run` only allows `doctor TARGET` without stdin, caller files or caller environment, and env-key credentials are refused.
- Disabled targets are hidden from agents (`TARGET_DISABLED`), but can still be tested and edited in the dashboard.
- `POST /api/targets` uses the existing engine when omitted on edit. An omitted database keeps the existing name when the engine stays MongoDB or PostgreSQL. Redis follows its URI and database index rules. Use `edit: true` and `rename_from: OLD_ALIAS` to rename a dashboard connection to the unused `alias`. Both dashboard and config.json aliases count as taken. New aliases on add or rename cannot start with a hyphen. A rename carries the credentials and disabled state to the new alias. If config.json also defines the old alias, that entry retains its disabled state. A rename with credential or database changes saves the successful connection check. A name-only rename carries over the prior check. History keeps the old alias. The response uses the existing save fields and contains no credentials. Remote edits and renames follow the same credential rules.
- `POST /api/targets/delete {alias}` removes a dashboard target with its saved credentials and last check, and its disabled flag unless a config.json target of that alias remains. A config.json-only alias is `INVALID_INPUT`; an unknown alias is `UNKNOWN_TARGET`. History rows stay.
- `POST /api/targets/uri {alias}` returns `{alias, uri}` with the full URI as Export builds it. `CONFIG_ERROR` when the credential is not set. Not stored in history.

## Data files

`personal.sqlite` (WAL) has five tables. At start-up v3 adds the nullable `history.database` column with `ALTER TABLE history ADD COLUMN database TEXT` if it is missing.

```
targets(alias TEXT PRIMARY KEY, value TEXT NOT NULL)        -- JSON {id, created, connection, uri?, target}
history(id INTEGER PRIMARY KEY, started INTEGER, command TEXT, target TEXT, outcome TEXT DEFAULT 'running', duration INTEGER, rows INTEGER, database TEXT)
disabled(alias TEXT PRIMARY KEY)
checks(alias TEXT PRIMARY KEY, started INTEGER, outcome TEXT, duration INTEGER, detail TEXT)
settings(key TEXT PRIMARY KEY, value TEXT)                  -- remote_address: off | auto | IP
```

History stores command, target, timing, row count, outcome and the Redis database index when known, never query text or results. In v3 an unknown alias is stored as an empty target.

## Home compatibility

2.0.1 and v3 can share MongoDB and PostgreSQL homes. 2.0.1 names the history columns it writes, so it works with the added column. Its `history --json` uses `SELECT *`, so rows without a recorded index include `"database": null` after v3 migrates the home. Redis entries use the same storage formats and require v3. A Redis connection anywhere in `config.json` makes 2.0.1 commands that load the map fail with `CONFIG_ERROR` and “Unknown connection engine.” Guide and version can still run. If Redis is present only in SQLite, 2.0.1 can list enabled Redis aliases and use existing MongoDB or PostgreSQL targets. Its dashboard can mislabel Redis. It handles a Redis alias as PostgreSQL for doctor, list and inspect and can fail before connecting with `CONFIG_ERROR` and “Invalid private PostgreSQL URI.” It does not recognize `read`. An unrelated dashboard save or draft test can fail on merged config validation while a Redis row remains, even when disabled. Old import preview marks Redis entries invalid, old import cannot apply them, and old local export can include their URIs.

Give Redis-enabled v3 a separate `DB_WORK_HOME` and port if both builds are needed. To roll back, remove Redis dashboard targets using v3 and remove Redis definitions from `config.json`, or restore a pre-Redis backup into a separate home.

## Redis and Valkey (v3)

### Commands and reads

Each form accepts `--help`.

```text
db-work targets [--json]
db-work doctor TARGET [--json]
db-work list TARGET [--file scan.json] [--db N] [--json]
db-work inspect TARGET KEY [--db N] [--json]
db-work inspect TARGET --file key.json [--db N] [--json]
db-work count TARGET [KEY] [--db N] [--json]
db-work count TARGET --file key.json [--db N] [--json]
db-work read TARGET --file read.json [--db N] [--max-text N] [--json]
```

The parser accepts the combined command forms and enforces engine-specific rules after resolving the alias. List rejects `--all` and inspect rejects `--sample` for Redis. Inspect requires one key selector. Inspect and count refuse a key argument together with a file. Find, aggregate, sql and explain on a Redis target fail with `INVALID_INPUT` before the service reads a file or connects to Redis. The CLI can already have buffered caller files or stdin. MongoDB and PostgreSQL reject read and Redis-only forms before driver dispatch. Existing invocation and flag errors for resolved MongoDB and PostgreSQL forms still apply. Multi-form help lists each usage with prefix `db-work` and one common help tail.

Use a strict JSON object in a request file or on `--file -`. Validate fields, types and bounds at every level before connection. Fields omitted are different from null. Duplicate names use the last value. Keys in arguments are exact UTF-8. In files, B below is a JSON string or exactly `{"base64":"..."}` with canonical padded standard base64. Empty strings and NUL bytes are allowed. Decoded keys and literal prefixes have limits of 1 MiB and 128 bytes. Request files have the common 4 MiB limit.

| Form | Request fields | Output |
|---|---|---|
| list | `{prefix:B, type:T, pagesize:N, position:{cursor:"C",skip:S}, details:R}`, all optional | `{"key":B}` per result, with inspect fields when `details:true` |
| inspect | Key argument or `{key:B}` | `{type:T, ttl_ms:I, size:I, unit:U}` |
| count | Target only, key argument, or `{key:B}` | Empty rows and `meta.{matched_count,exact:true,unit}` |
| read string | `{key:B, type:"string", length:N, position:{offset:O}}` | `{offset:O,value:B}` |
| read list | `{key:B, type:"list", pagesize:N, reverse:R, position:{offset:O}}` | `{index:I,value:B}` |
| read sorted set | `{key:B, type:"zset", pagesize:N, reverse:R, position:{offset:O}}` | `{rank:I,member:B,score:"S"}` |
| read hash | `{key:B, type:"hash", prefix:B, pagesize:N, position:{cursor:"C",skip:S}}` or `{key:B, type:"hash", fields:[B,...]}` | `{field:B,value:B}`. With fields, rows follow request order and missing fields have a null value. |
| read set | `{key:B, type:"set", prefix:B, pagesize:N, position:{cursor:"C",skip:S}}` | `{member:B}` |
| read stream | `{key:B, type:"stream", pagesize:N, reverse:R, position:{after:"ms-seq"}}`. Reverse uses `{before:"ms-seq"}`. | `{id:"ms-seq",fields:[{field:B,value:B},...]}` in field order, with repeats kept |

T for list is one of string, list, hash, set, zset and stream. Inspect reports `type:"other",size:null,unit:null` for an unfamiliar type with “This key type has no supported value reader.” TTL is in milliseconds. `-1` means persistent, and `-2` or an absent type means the key is missing. Key size comes from STRLEN (bytes), LLEN (elements), HLEN (fields), SCARD (members), ZCARD (members) or XLEN (entries). Bare count uses the server's DBSIZE counter for the full selected database (unit `"keys"`), including expired keys awaiting cleanup. Counts beyond safe JSON integer precision fail with `INVALID_INPUT` and “Count exceeds safe JSON integer precision.” After a positive TYPE, an empty or zero value or size can require a PTTL check for disappearance. There is no shared snapshot across these checks.

Read requires key and type. Explicit positions must contain exactly the fields shown. Cursors and each stream ID component are canonical unsigned uint64 decimal strings. Skip is 0 to 4096. Offsets start at 0 and are at most 536870911 for strings or 10000 for lists and sorted sets. String length is 1 to 524288 bytes (default 65536). An empty string at offset zero returns an empty value row. A range past the end returns no rows. Page size is 1 to 200 (default 20) where supported. Reverse defaults to false. Reverse lists give negative indices, starting at -1. Reverse sorted-set rank starts at zero for the highest score. Stream positions exclude their named ID. Stream rows contain at most 256 pairs. Hash fields takes 1 to 100 byte strings and excludes prefix, pagesize and position.

Result B is text for valid UTF-8 and padded base64 for all other bytes. String ranges can split a character. Scores are validated server text, including infinities. Large integer row metadata beyond safe JSON integer precision uses exact decimal strings. Example rows are `{"rank":0,"member":"0007","score":"1.25"}` and `{"id":"2-0","fields":[{"field":"n","value":"01"},{"field":"n","value":{"base64":"/wA="}}]}`. Redis read accepts `--max-text` from 100 to 1000000, off by default. It shortens text leaves by UTF-16 code units, preserving whole surrogate pairs, and binary leaves by byte length without a prefix. The wrappers are `{"db_work_shortened":{"prefix":"...","length":L}}` and `{"db_work_shortened":{"type":"binary","length":L}}`. Structural fields, positions, stream IDs and scores stay intact. Only shortened values in emitted rows contribute to `meta.shortened_values`.

### Paging

SCAN, HSCAN and SSCAN use `COUNT 100`, with at most 4096 logical items per reply. A literal prefix escapes backslash, asterisk, question mark and brackets before appending a wildcard. Empty or absent prefix omits MATCH. List includes the SCAN TYPE filter only when the request specifies a type. One CLI call collects candidates until the page size, cursor zero, 50 steps or 5 seconds of the 10-second budget. Initial position is `{"cursor":"0","skip":0}`. A first batch shorter than the supplied skip fails with `INVALID_INPUT` and “The scan changed. Start again from cursor 0.”

If there are unread items in the last emitted row's batch, the continuation replays that batch's input cursor and skips through that row. If a later batch holds candidates omitted at the output cap, resume from the emitted row's returned cursor with skip zero. If every candidate fits and its batch is exhausted, continue from the final server cursor, including through any trailing empty batches. A final cursor of zero with no unread items is complete. An empty page can still have a position. Replaying a scan against changing data can duplicate or omit items.

Paged list and read results have `meta.page_no:null`, an effective `meta.pagesize` (1 for strings), and `meta.next_position` as a position or null. Set both `has_more` and `truncated` whenever further data is possible. Paged output uses the last emitted row or exact range length for continuation. Lookahead is one element or byte. Reasons include `row_budget`, `scan_cursor`, `byte_range` and `index_limit`. Byte and metadata limits take precedence. Continue with “Keep the request and replace position with meta.next_position.” The hard list and sorted-set seek limit uses “The index limit is 10000.” A string reaching its hard address limit stops with no position and “The byte offset limit is 536870911.” A first row that does not fit yields `oversized_document`, `has_more:true` and “Retry the same position with a shorter range, a narrower prefix or --max-text where supported.” Paged commands return a null position in that case. A hash read with explicit fields uses no position and gives “Request fewer fields or use --max-text where supported.” when only part of its rows fit. Redis list sizes the encoded envelope directly in both modes. Detailed list reserves the largest possible metadata before looking up each candidate, with an exception for the first key when only its actual metadata can determine whether it fits. The existing metadata fallback applies. The final envelope, including all metadata, fits in 1048576 bytes. Wire limit errors fail the command before paging.

### Connection and wire contract

- One directly addressed RESP2 endpoint, Redis 6.0+ or Valkey 7.2+, with built-in command semantics. A directly addressed standalone replica may return stale data. No routing, redirects, Sentinel, Cluster, Unix sockets, client certificates, RESP3, module readers, specialized encodings, pipelines, pool or arbitrary commands.
- Connect with AUTH only if credentials exist. Try INFO SERVER. Accept unknown product, version or mode when fields are missing or unparseable, or INFO returns a Redis error. Valkey identifies itself as `server_name:valkey`, with version from `valkey_version`. Redis uses `redis_version`. Mode is from `server_mode` or `redis_mode`. Known versions below the minimum and known cluster or sentinel mode fail before a key read. Unknown mode adds “Could not confirm a standalone server because this account may not run INFO. On a Redis Cluster node, key lists and counts cover that node only.” to list and bare count. MOVED, ASK, CLUSTERDOWN and SELECT refused for cluster mode fail without dialing another endpoint.
- Issue SELECT only for a nonzero effective database index. Try CLIENT NO-TOUCH ON on every version. A Redis error reply to NO-TOUCH leaves `no_touch:false` with a warning in doctor and its saved check. A protocol, network or deadline failure still fails the call. Ordinary reads can affect server metrics, logs, lazy expiration and eviction metadata. ACLs generally apply across logical databases. SCAN and DBSIZE can disclose names and counts across the selected database.
- The private wire guard allows only AUTH (one or two arguments), INFO SERVER, SELECT, CLIENT NO-TOUCH ON, the doctor operations below, DBSIZE, TYPE, PTTL, the size commands above, SCAN, HSCAN, SSCAN, GETRANGE, LRANGE, ZRANGE and ZREVRANGE with WITHSCORES, XRANGE, XREVRANGE, and HMGET. Requests use arrays of bulk strings. Only fixed operation templates reach the wire. Byte ranges include up to 524289 bytes with lookahead. Element ranges include up to 201 rows with lookahead. Reverse list uses negative range bounds. Stream continuation positions are exclusive. The client converts them to inclusive wire bounds.
- One 10 s deadline covers the operation. Connect and each round trip have up to 3 s within it. A detailed list page pipelines TYPE and PTTL together, then the size commands, then PTTL again where a size is zero. A single reply is limited to 4 MiB, a bulk value to 2 MiB, a header/simple/error line to 4096 bytes including CRLF, a reply to depth 8 and 16384 nodes, and an array to 8192 entries. Total reply bytes are limited to 8 MiB. Validate lengths before allocation and enforce the reply shape for each command. No reconnect, retry or plaintext fallback.

### Doctor and saved checks

Doctor makes no key reads. Its row has `{product,version,mode,database,identity,acl_assessment,nopass,no_touch,databases}` in that order. Product is Redis, Valkey or null. Version is a numeric triple as text or null. Mode is standalone or null. Database is the effective index as a string. Optional INFO KEYSPACE returns `databases` as an array of `{index,keys}` sorted by numeric index with only positive key counts. If unavailable, the field is null and the warning is “The list of database indexes with keys is not available for this account.” Identity is null or ASCII `[A-Za-z0-9_.@-]{1,128}`. Nopass is true, false or null if flags are unavailable. No-touch is boolean.

Optional WHOAMI supplies the exact self identity for optional ACL GETUSER and DRYRUN. A refused WHOAMI skips both. GETUSER reads flags, command rules and selectors, and discards hashes, key patterns and channel patterns. DRYRUN on Redis 7.0+ and Valkey simulates three fixed operations. Those operations are SET `__db_work_acl_probe__` `0`, DEL `__db_work_acl_probe__` and FLUSHDB. A successful simulation is evidence. An unavailable simulation or denial of the simulated operation is inconclusive. The simulated operations themselves are never sent as commands.

A later NOAUTH or WRONGPASS fails access. Network and protocol failures still fail the check.

The ACL assessment is `write_or_admin` for positive evidence from visible rules or an allowed simulation. Positive rules include allcommands and grants of the all, write, admin, dangerous, keyspace or scripting categories or known write and admin commands, subject to later negative tokens in the same rule string. It is `limited_rules` when all available root and selector rule strings start with `-@all` and contain only reviewed grants, including `+@read`. The display text is “Only reviewed commands found in the reported rules.” A full ACL evaluation is outside the scope of this check. Otherwise the assessment is `unknown`. Missing permission to inspect ACLs is expected for an ordinary reader.

| Condition | Warning in display order |
|---|---|
| Identity cannot be displayed | The account name is unavailable for display. |
| Default account with nopass | The default Redis account accepts connections without a password. Use a dedicated account with a password. |
| Other account with nopass | This Redis account accepts any password. Use a dedicated account with a password. |
| Positive write or admin evidence | Privileged account detected. Redis ACLs allow a write or administrative command. Use a dedicated read account. |
| Inconclusive ACL assessment | Redis write permissions could not be determined. Check this account's ACL rules with the database owner. |
| No eviction metadata protection | Reads may update Redis eviction metadata because CLIENT NO-TOUCH is unavailable to this connection. |
| Keyspace information unavailable | The list of database indexes with keys is not available for this account. |

The existing elevated-notes warning follows if applicable. Saved checks retain safe `server`, `identity`, `roles:[]`, `read_only:null`, `acl_assessment`, `nopass`, `no_touch`, `databases`, `privileged` and warnings. `privileged` comes from positive evidence or elevated notes. Redis with warnings shows “Connected with warnings”. Dashboard labels include “Database index”, “ACL check” and “Eviction metadata protection”. An unknown ACL assessment shows “Could not determine write permissions”. A missing old field can show “Unavailable”. The Connections engine filter includes Redis and the Activity command filter includes read. Redis uses a database index chip in the connection form and shows “Indexes with keys” in connection details.

### Redis config and service rules

Example file config:

```json
{
  "version": 1,
  "connections": {"cache": {"engine": "redis", "uri_env": "CACHE_URI"}},
  "targets": {"cache:beta": {"connection": "cache", "database": "3", "environment": "beta", "shared_with": []}}
}
```

The Redis target uses the database index from the URI path, such as `/3`, or 0 when the URI has no index. An optional `database` string in the target sets the index. If both the target and the URI specify an index, they must agree. A specified index matches `0|[1-9][0-9]*` and is at most 2147483647. Connection commands return `CONFIG_ERROR` if the configured and URI indexes disagree. The CLI and dashboard listings show a null index and report the conflict for that alias. With no configured index and no URI available, the listed index is null. Use `--db N` with Redis `list`, `inspect`, `count` or `read` to choose a different index for one call. Keep the flag when paging. The account needs `+select` for indexes other than 0. Invalid flag values and use with other engines return `INVALID_INPUT`. Redis continuation and truncation hints include the supplied override.

The URI uses literal `redis://` or `rediss://`, one ASCII DNS name, IPv4 address or bracketed IPv6 address without a zone, and an optional port from 1 to 65535 (default 6379). Empty path and `/` are allowed. A path with an index follows the same decimal rule as the target, even when the call supplies `--db`. URI limit is 16 KiB. Queries, fragments, raw controls, spaces, backslashes and semicolons are forbidden. Userinfo can be absent, `user`, `:password` or `user:password`. A username alone sends no AUTH. When the colon is present, the password must be nonempty. Credentials decode percent escapes once, accept literal plus, and require escaping other reserved characters. Decoded username and password limits are 512 and 8192 bytes. TLS requires version 1.2 or newer, validates the original host or IP, and uses system trust roots, including `SSL_CERT_FILE` on Linux.

Redis entries keep the existing stored target format with optional `database`. Export version 1 uses `{alias,engine,database?,environment,uri|uri_env,disabled?}` for Redis. Copy URI and export return the supplied URI verbatim when resolved. Export includes a Redis target index when explicitly configured. Import validates the URI and target index without dialing. Local import preview compares host, user, scheme/TLS, DB and credential changes as labels. Remote preview does not compare with the stored URI. Failed edits keep the saved target. The default setup template remains MongoDB and PostgreSQL.

Remote `/api/run` permits only `["doctor",alias]` without flags, stdin or caller environment. Remote saves, draft tests, import previews and imports with new credentials require a permitted literal URI. They cannot select an env key or override the service environment. Testing an already configured alias can resolve its credentials on the service computer. Remote Redis URI policy violations, including a Redis scheme supplied under another engine, give “This Redis URI is not allowed from another computer.” Save and draft test return HTTP 403 with `FORBIDDEN`. Import preview and import report the failure per entry. A remote preview for an existing alias with a permissible URI reports “URI not compared from another computer”. Local-only keys, export and Copy URI routes stay local-only. History adds the Redis database index used and keeps keys, values, positions, ACL data and diagnostic detail out of history.

### Redis errors

Redis transport and server errors discard raw response text and use `error_class:"Error"` with no derived driver token. The internal reasons below are fixed classifications.

| Code and reason | Public message or rule |
|---|---|
| CONFIG_ERROR | Invalid file config or missing credential. Keep the existing fixed validation. |
| INVALID_INPUT | Invalid request or engine-specific form. Dashboard-supplied bad index or URI also uses this code except for remote URI policy. |
| CONNECTION_CONFIG / uri | Invalid private Redis connection URI. |
| CONNECTION_CONFIG / tls | Cannot verify or establish Redis TLS. Check the host and trusted certificates. |
| ACCESS_DENIED / select_access | This Redis account needs +select to read other database indexes. |
| ACCESS_DENIED / access | Access denied. Verify private credentials and the selected database permissions. |
| CONNECTION_FAILED / connect | Cannot reach database. Verify network access and private connection configuration. |
| CONNECTION_FAILED / cancelled | Redis operation was cancelled. |
| TIMEOUT / timeout | Connection or query deadline exceeded. Check connectivity or narrow the query. |
| DATABASE_UNAVAILABLE / database | The configured Redis database index is unavailable. |
| SERVER_COMPATIBILITY / version | This Redis server version is not supported. Found Redis X.Y.Z; db-work supports Redis 6.0 or newer and Valkey 7.2 or newer. (Without a known version, the "Found" part is left out.) |
| SERVER_COMPATIBILITY / topology | Only a standalone Redis endpoint is supported. |
| SERVER_COMPATIBILITY / acl | This server must support Redis ACL identities. |
| SERVER_COMPATIBILITY / feature | This Redis feature is not supported. |
| OBJECT_NOT_FOUND / missing | Redis key was not found in the selected database. |
| DATABASE_ERROR / wrongtype or server | Database operation failed. Check access, query syntax and supported server features. Raw errors are intentionally suppressed. |
| DATABASE_ERROR / protocol | Redis returned an invalid reply. |
| DATABASE_ERROR / limit | Redis reply exceeds a read limit. Request fewer elements, a shorter range or a narrower prefix. |

Only a caller-selected read type mismatch adds local `error.detail` with `{"message":"The key has a different type than the requested read."}`. Background metadata races and unrecognized server errors have no detail. Error detail never appears in history, saved checks or remote responses.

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

13. Redis/Valkey engine and Redis-only command forms. The v3-only `redis` guide topic, changed guide and command help, and Redis compatibility cases use `differs:13`. Redis list accepts an optional boolean `details` in its scan file. With `details:true`, only returned rows get the inspect fields `type`, `ttl_ms`, `size` and `unit`. A key observed missing during lookup has `type:"none"`, `ttl_ms:-2` and null size and unit. Denial of a required metadata command fails the page with the inspect error. An empty scan page with a continuation position includes a warning to continue within the caller's call budget. The shared-home rule above applies when either storage path contains Redis entries.

Wording: the remote access text describes access from other computers, and the docs and examples are neutral.
