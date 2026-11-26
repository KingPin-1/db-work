# Security

## Reporting a problem

Please report security problems privately, not in a public issue: use **Report a vulnerability** on the repository's Security tab (https://github.com/KingPin-1/db-work/security/advisories/new). Describe what you did, what happened and which version you ran (`db-work version`). There is no bug bounty and no guaranteed response time.

## Scope

In scope:
- A way to make a db-work command write to a database, run code on the database server, or reach a function or stage outside the reviewed lists, while the database account itself is read-only.
- A way for a web page in the user's browser to read or change db-work data through the local service.
- Credentials or query text appearing in output, errors, history or logs where the documentation says they do not.
- A way for a remote viewer (with `db-work remote on`) to export credentials, read environment-variable credentials or run queries.

Out of scope, because the design does not defend against them (see the README):
- Anything a program running as the same user can do, including reading `~/.db-work`.
- Anything possible with a database account that can write; use read-only roles.
- Managing connections from another computer while `db-work remote on` is set; that is the feature.
- Expensive read queries. Deadlines and result caps limit what comes back, not the work the server does.
