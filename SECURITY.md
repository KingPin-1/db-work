# Security

## Reporting a problem

Please report security problems privately, not in a public issue: use **Report a vulnerability** on the repository's Security tab (https://github.com/KingPin-1/db-work/security/advisories/new). Describe what you did, what happened and which version you ran (`db-work version`). There is no bug bounty and no guaranteed response time.

## Scope

In scope:
- A way to make a db-work command write to a database, run code on the database server, or reach a function or stage outside the reviewed lists, while the database account itself is read-only.
- A way to make a Redis builder send a write, an unreviewed command or subcommand, or follow a redirect to another endpoint.
- A malformed or oversized Redis reply that bypasses allocation, byte, element or time limits.
- A way for a web page in the user's browser to read or change db-work data through the local service.
- Credentials, private ACL data or query text appearing in output, errors, history or logs where the documentation says they do not.
- A way for a remote viewer (with `db-work remote on`) to export credentials, read environment-variable credentials or run queries.

Out of scope, because the design does not defend against them (see the README):
- Anything a program running as the same user can do, including reading `~/.db-work`.
- Anything possible with a database account that can write; use read-only roles.
- Managing connections from another computer while `db-work remote on` is set; that is the feature.
- The cost of legitimate reads. Deadlines and result caps bound client work. The server can keep working after the client stops waiting.
- Ordinary lazy expiry, server metrics and logs, and eviction metadata changes when Redis CLIENT NO-TOUCH is unavailable.

## Redis and Valkey connections

Use a dedicated read-only ACL account on a trusted standalone server. INFO and ACL checks can be unavailable to a reader. Doctor reports what it can observe. Its checks cover the current account and can leave write permissions unknown. A key pattern or target database index does not prevent database-wide key name or count disclosure through SCAN or DBSIZE.

The client checks each RESP2 command against a closed list. It rejects known Cluster or Sentinel mode and redirect replies. It caps lines, depth, array entries, total nodes and bytes before allocating from reply lengths. TLS verifies the host and certificate chain with the system trust store. The client discards raw server replies used for diagnostics, including ACL hashes, key patterns and server error text.

From another computer, the investigation route allows only a connection check without flags, stdin or caller environment. New credentials sent to the dashboard from another computer must use a permitted literal URI. Copy URI and Export are local only. Saved checks and activity omit keys, values, URI credentials and raw diagnostic text.
