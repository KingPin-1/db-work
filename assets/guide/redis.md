# Redis and Valkey reads

Use a directly addressed standalone Redis 6.0+ or Valkey 7.2+ server. Both products use engine `redis`. Start with `db-work targets --json`, pick the alias, then run `db-work doctor cache:beta --json`. See `db-work guide setup` for the URI, TLS and account setup. A Redis URI with a username and no password opens a connection without sending AUTH.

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

The Redis target uses the database index from the URI path, such as `/3`, or 0 when the URI has no index. An optional `database` string in the target sets the index. If both the target and the URI specify an index, they must agree. Use `--db N` with Redis `list`, `inspect`, `count` or `read` to choose a different index for one call. Keep the flag when paging. The account needs `+select` for indexes other than 0. Use a decimal index from 0 to 2147483647 without leading zeroes. The result target and activity history show the index used.

In `targets --json`, a Redis row has `"database": null` when the index is unknown because the private URI is unavailable and no index is configured. If the configured index and URI index differ, the row also has `"database": null` and the envelope warns with the alias and both indexes.

When editing a Redis connection in the dashboard, supply a URI with a path such as `/3` to set its index. A pathless URI or an environment variable keeps any explicit index already set on the target. Draft connection tests use the same rule.

Use `--file -` to read the request from stdin for `list`, `inspect`, `count` and `read`. In Bash or Zsh you can also use process substitution, for example `db-work list cache:beta --file <(printf '%s' '{"prefix":"session:","details":true}') --json`. A named pipe with no writer blocks the CLI before validation, even if validation would never use that input.

## Find a key and check its size

- `db-work list cache:beta --file scan.json --json` lists keys. All fields in a scan file are optional. For example, `{"prefix":"session:","type":"hash","pagesize":2}` finds hashes with that prefix. Prefixes are literal. db-work escapes glob characters such as `*`, `?`, brackets and backslash. An empty prefix matches all keys.
- Add `"details":true` to the scan file to include `type`, `ttl_ms`, `size` and `unit` in every returned row. For example, `{"prefix":"session:","pagesize":10,"details":true}` might return `{"key":"session:1234","type":"hash","ttl_ms":45000,"size":3,"unit":"fields"}`. Metadata uses the same fields and encodings as inspect. A key found by the scan that expires or is removed before it can be measured returns `"type":"none","ttl_ms":-2,"size":null,"unit":null`. If the account is denied a required metadata command, the page fails with the same error as inspect.
- `db-work inspect cache:beta session:1234 --json` returns metadata without reading values. In `{"type":"hash","ttl_ms":45000,"size":3,"unit":"fields"}`, the key has three fields and about 45 seconds left. A TTL of `-1` means the key has no expiry. A missing or expired key yields `OBJECT_NOT_FOUND`. An unfamiliar type is shown as `other` with null size and unit and the warning “This key type has no supported value reader.”
- `db-work count cache:beta --json` returns the selected database's key count in `meta.matched_count`, with `exact:true` and `unit:"keys"`. The server's count can include expired keys waiting for cleanup. Add an exact key to count bytes in a string, fields in a hash, elements in a list, members in a set or sorted set, or entries in a stream. Both forms return empty rows. A missing or expired key yields `OBJECT_NOT_FOUND`, as with inspect; for queue libraries such as Bull, a missing state key usually means that state is empty. Bare count covers the database, regardless of ACL key patterns.

For inspect and count, use a file with `{"key":"session:1234"}` instead of a key argument to keep the name out of shell history. The file form also accepts binary keys, empty keys and names starting with a dash. For example, `{"key":{"base64":"/wA="}}`. Use standard padded base64. Requests are plain JSON, with a 4 MiB file limit, a 1 MiB decoded key limit and a 128-byte decoded prefix limit.

## Read an exact key

Save one of these JSON objects in `read.json`, then run `db-work read cache:beta --file read.json --json`. Check the key's type first. Each read file requires `key` and `type`.

| Type | Example request | Example row |
|---|---|---|
| String | `{"key":"session:1234","type":"string","length":1024}` | `{"offset":0,"value":"active"}` |
| List | `{"key":"session:1234:events","type":"list","pagesize":5,"reverse":true}` | `{"index":-1,"value":"renewed"}` |
| Hash | `{"key":"session:1234:details","type":"hash","prefix":"device:"}` | `{"field":"device:kind","value":"phone"}` |
| Set | `{"key":"session:1234:tags","type":"set","pagesize":5}` | `{"member":"mobile"}` |
| Sorted set | `{"key":"session:1234:priority","type":"zset","pagesize":5,"reverse":true}` | `{"rank":0,"member":"0007","score":"1.25"}` |
| Stream | `{"key":"session:1234:activity","type":"stream","pagesize":5}` | `{"id":"2-0","fields":[{"field":"n","value":"01"},{"field":"n","value":{"base64":"/wA="}}]}` |

Hashes such as queue job records can hold large values. When you know the field names, read only those fields. To read specific hash fields, use `{"key":"session:1234:details","type":"hash","fields":["status","region"]}`. Give 1 to 100 fields. Rows follow the request order, and a missing field returns a row such as `{"field":"region","value":null}`. Omit `prefix`, `pagesize` and `position` with `fields`. If only some rows fit, db-work reports “Request fewer fields or use --max-text where supported.”

Text comes back as JSON strings. Bytes that are invalid UTF-8 come back as base64 objects. Strings like `"01"` stay strings. Sorted-set scores stay exact server text, including `inf` and `-inf`. Stream entries keep the order of field/value pairs and preserve repeated field names. String chunks are measured in bytes, default to 65536 bytes and can be 1 to 524288 bytes. A chunk that splits a UTF-8 character may be encoded as base64. Decode each chunk and join its bytes to rebuild the string.

## Continue a page

`pagesize` defaults to 20 and accepts 1 to 200 for key lists and paged collection reads. Use `length` for strings. Keep the rest of the request and copy `meta.next_position` into its `position` field. For example, if the first scan returns `{"cursor":"0","skip":2}`, the next scan file is:

```json
{"prefix":"session:","type":"hash","pagesize":2,"position":{"cursor":"0","skip":2}}
```

Positions for key lists, hash scans and set scans are `{"cursor":"C","skip":S}`: `cursor` is the server's scan cursor and `skip` counts entries of that scan batch that were already returned. Copy the whole object. A cursor of `"0"` with a skip can still point to unread keys in the last batch. An empty key-list page with a position warns that more of the database remains. Continue with `meta.next_position` if your call budget allows. An empty page can look like this, for example `{"rows":[],"meta":{"next_position":{"cursor":"128","skip":0},"has_more":true,"truncated":true,"truncation_reason":"scan_cursor"}}` (selected fields). `truncation_reason` tells you why a page ended: `row_budget` means the page is full and more rows remain, even for a small page such as `pagesize:1`; `scan_cursor` means db-work stopped scanning for this call and more of the database remains; `byte_range` means more of a string remains; `index_limit` means the read reached db-work's offset or index limit; `oversized_document` means even one row could not fit in the response. Start from cursor zero if db-work reports “The scan changed. Start again from cursor 0.” A scan can repeat or miss keys when the server or data changes. Metadata and values can also change between checks, including when a key expires.

String, list and sorted-set reads use a position such as `{"offset":5}`. For a reverse list, offset zero starts at the last element, index `-1`. Reverse sorted sets start at the highest score, rank zero. Streams use `{"after":"2-0"}` in forward order and `{"before":"2-0"}` with `"reverse":true`. These positions exclude the named entry. Keep the direction the same while paging.

The JSON envelope fits in 1 MiB and keeps whole rows. A position after a capped page starts after the rows you received. A null position with `has_more:true` means the current request cannot advance. With `oversized_document`, retry the same position with a shorter string range, a narrower prefix or `--max-text` where supported. On `read`, `--max-text` accepts 100 to 1000000. It shortens text by UTF-16 code units and binary by bytes, before the output cap. Shortening loses data. List and sorted-set seek offsets stop at 10000. Stream rows can have at most 256 field/value pairs.

## Permissions and limits

| Operation | Required Redis commands |
|---|---|
| List keys | `SCAN`. With `details:true`, also the commands needed for inspect. |
| Inspect a key | `TYPE`, `PTTL` and the size command for its type |
| Count the database | `DBSIZE` |
| Count a key | `TYPE` and the size command for its type. `PTTL` can be needed to check an empty result. |
| Read a key | `TYPE` and the value command for its type. `PTTL` can be needed to check an empty result. |

Size commands are `STRLEN`, `LLEN`, `HLEN`, `SCARD`, `ZCARD` and `XLEN`. The corresponding value commands are `GETRANGE`, `LRANGE`, `HSCAN` or `HMGET`, `SSCAN`, `ZRANGE` or `ZREVRANGE`, and `XRANGE` or `XREVRANGE`. A nonzero database index also needs `+select`. If you use narrower grants, give `SCAN` and `DBSIZE` only when access to database-wide key names and counts is acceptable. An ACL key pattern or a request prefix does not hide key names from someone who can run `SCAN`.

A plain read account can use database `"0"`. `doctor` may report `acl_assessment:"unknown"` because it cannot inspect the account rules. This is expected. “Only reviewed commands found in the reported rules.” describes `limited_rules`. Both results leave you responsible for checking permissions with the database owner. If the server refuses `CLIENT NO-TOUCH`, reads may change eviction metadata. `doctor` reports that in its warnings.

With `INFO KEYSPACE`, `doctor` reports `databases` as a list of indexes with keys and their key counts. If the account cannot run it, the field is null and db-work adds a warning. If `INFO` is unavailable, db-work can still read. Key lists and database counts warn when they cannot confirm standalone mode. Cluster and Sentinel are unsupported, and redirects fail. Common errors include `ACCESS_DENIED` for a required command, `DATABASE_UNAVAILABLE` for an unavailable database index, `SERVER_COMPATIBILITY` for unsupported topology or version, and `DATABASE_ERROR` when a requested value type differs or the server reply is invalid or too large.

Each operation has a 10-second deadline, with up to 3 seconds to connect and up to 3 seconds per command and reply within that deadline. List details groups metadata commands into up to three batches, each with a 3-second limit within the same deadline. A scan can take several steps in one call. It stops collecting at the page size, cursor zero, 50 steps or the 5-second scan cutoff. Each server reply can be at most 4 MiB, with a 2 MiB limit per bulk value and an 8 MiB limit across the operation. Large replies can fail before output shortening. Deadlines and output caps bound the client. The server can do work after the client stops waiting. Use dedicated read accounts and trusted endpoints. Redis list refuses `--all` and Redis inspect refuses `--sample`. Use `read` for values. Cluster, Sentinel, module commands and arbitrary commands are outside the supported scope.
