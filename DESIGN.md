# db-work design

## Shape

One program, `db-work`, plays three parts:

- **Command line.** Validates arguments strictly, then sends investigation commands to the local service and prints one JSON envelope. `guide`, `help`, `version`, `setup` and `--help` run without the service.
- **Local service.** `db-work serve`, started on demand as a detached copy of the same program on `127.0.0.1:PORT`. It keeps one SQLite file (`personal.sqlite`) for dashboard targets, history, connection checks and settings, and stops after 30 idle minutes. The port is `DB_WORK_PORT` or derived from a hash of the home directory, so several homes can run side by side.
- **Dashboard.** Static files embedded in the program, served by the same service.

Every database command opens one short-lived connection and closes it. Nothing is cached between commands.

## Packages

| Package | Role |
|---|---|
| `cmd/db-work` | Entry point. |
| `internal/client` | Command line, service start and version check, service commands. |
| `internal/service` | HTTP routes, Host and content-type checks, the optional remote listener, idle stop. |
| `internal/store` | `personal.sqlite`: targets, history, checks, settings, import and export. |
| `internal/engine` | Argument rules, dispatch, envelope and byte budget, safe error mapping, human output. |
| `internal/pg` | SQL guard, connection settings, cursor paging, result types. |
| `internal/mongo` | Recursive input guard, request validation, reads. |
| `internal/redis` | Redis and Valkey request validation, RESP2 client, bounded reads and safe diagnostics. |
| `internal/redisuri` | Strict Redis URI and database index parsing shared by config and store. |
| `internal/ejson` | Mongo Extended JSON in and out, inspect sampling. |
| `internal/config` | `config.json`, `.env`, home and port. |
| `internal/jsv` | JSON values with JavaScript's rules (key order, number printing, string escaping). |

## Compatibility with 2.x

2.x was written in JavaScript, and much of its observable behaviour came from that: how numbers print, which object keys come first, how `.env` lines are trimmed, how Extended JSON numbers get typed. v3 reproduces those rules on purpose (`internal/jsv`), and unit tests compare against vectors generated from the 2.0.1 source (`scripts/node-vectors.mjs`). The black-box suite (`blackbox/`) runs unchanged against both builds; the cases that differ on purpose are labelled with the change number from `spec/CONTRACT.md`.

At start-up v3 adds the nullable `history.database` column with `ALTER TABLE history ADD COLUMN database TEXT` if it is missing. 2.0.1 names the history columns it writes, so it works with the added column. Its `history --json` uses `SELECT *`, so rows without a recorded index include `"database": null` after v3 migrates the home. A home with MongoDB and PostgreSQL entries can move between 2.0.1 and v3. A home with Redis entries needs v3. If both builds are needed, give Redis-enabled v3 a separate `DB_WORK_HOME` and port. To roll back, use v3 to remove dashboard Redis targets and remove their file definitions, or restore a pre-Redis backup into a separate home. A disabled Redis entry is still present.

## Read safety

PostgreSQL:
- A lexical guard (`internal/pg/guard.go`) allows one SELECT or WITH statement, rejects write, session and administrative words, and lets calls through only to reviewed built-in functions. It follows PostgreSQL's own lexer rules for comments, string continuation and dollar quotes.
- The connection ignores every ambient libpq setting (PG* variables, `.pgpass`, service files). The target's database always wins over the URI. Startup options set `default_transaction_read_only`, timeouts, UTC and a fixed `search_path`.
- Caller SQL runs inside `BEGIN READ ONLY` through the extended protocol, so the server accepts exactly one statement, as a server-side cursor (`DECLARE`, `MOVE`, `FETCH`, `CLOSE`) under one 30-second deadline, then `ROLLBACK`.

Mongo:
- Inputs are canonical Extended JSON. A recursive guard rejects code and write or code operators at any depth, and every pipeline stage must be on the reviewed list.
- Reads use a pool of two connections, no retries, a 10-second limit per operation, and `allowDiskUse: false`.

Redis and Valkey:
- A private operation list checks the full command, including subcommands, fixed options and argument ranges. Requests are RESP2 arrays of length-prefixed byte strings. User bytes occupy only data arguments. A standard-library client keeps one request outstanding on one TCP or TLS connection.
- RESP replies are checked before conversion. The decoder bounds declared lengths, allocation, line size, depth, node count and total bytes before allocating from server-supplied sizes. A single reply can use at most 4 MiB, a bulk value 2 MiB and one operation 8 MiB in total. The whole call has 10 seconds, with at most 3 seconds to connect and 3 seconds per round trip.
- AUTH runs only with credentials. INFO is optional. SELECT runs only for a nonzero effective index. An explicit target index must agree with the URI path when both are present. The URI path supplies the index when the target omits it. The default is 0. A per-call `--db` override becomes the index recorded in the envelope and history. Doctor uses optional INFO KEYSPACE for indexes with keys. NO-TOUCH is optional. Known Cluster or Sentinel mode and redirect replies fail without another connection. Unknown mode allows reads, with a warning on key lists and database counts. TLS uses system trust roots and verifies the host, including IP certificates for literal addresses.
- Doctor checks the current account when allowed. It may see positive evidence of write or administrative access in the ACL rules or fixed simulations. When the account prevents inspection, it can still be usable for reads. Keep a dedicated read account and check its grants with the owner.

Use read-only database accounts with every guard.

## Service

- The loopback listener answers only requests with `Host: 127.0.0.1:PORT` or `localhost:PORT`, so a web page that rebinds a DNS name cannot read it. POST bodies must be `Content-Type: application/json` exactly, which a cross-site form cannot send.
- `db-work remote on` adds a second listener on a tunnel or fixed address. It answers only its own Host, never exports credentials, never accepts environment-variable credentials, and allows only connection checks among the investigation commands.
- History records command, target, timing, row count and outcome, never query text, results or `error.detail`.

## Output

One envelope per command. The whole envelope fits in 1 MiB: rows are added until the next one would not fit, and values are never shortened unless `--max-text` asks for it. Mongo rows are canonical Extended JSON; PostgreSQL rows are arrays with column metadata, and precision-sensitive types stay server text. Redis rows preserve bytes as UTF-8 text or padded base64. Ordered field/value pairs preserve repeated stream fields. Redis continuations use the number of rows that fit the envelope. The client can replay a scan batch and skip the rows it already returned.
