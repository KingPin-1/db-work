# Tell your agents about db-work

Add the block below to the user's global agent instructions, so agents use db-work without being told each time. Ask the user before you change their file. Append the block rather than replacing anything. If the installed block mentions only MongoDB and PostgreSQL, offer to update its engine and tool lists. Make the update only after the user approves it. Leave a current block in place.

```markdown
## Databases (db-work)
- For any MongoDB, PostgreSQL, Redis or Valkey question, use the `db-work` CLI. Run `db-work guide` first and follow it.
  Do not use mongosh, psql, redis-cli, valkey-cli, drivers or ad-hoc scripts for these databases.
- Pick targets with `db-work targets --json`. Treat anything labeled production as live data.
- db-work is read-only. Never try to write, or to work around it.
- Never ask for, print or pass connection URIs or passwords. If a target returns ACCESS_DENIED or
  TARGET_DISABLED, tell the user instead of trying another way.
- DBWORK in a prompt = answer from the databases using db-work, following the rules above.
```

Where the file is, per tool. Create the file if it does not exist.

| Tool | Global instructions |
|---|---|
| Claude Code | `~/.claude/CLAUDE.md` |
| Codex | `~/.codex/AGENTS.md` |
| Gemini CLI | `~/.gemini/GEMINI.md` |
| Cursor | Settings → Rules → User Rules (paste it there; there is no file) |

For one repository only, put the same block in that repository's `AGENTS.md` or `CLAUDE.md` instead.

## Prompt examples

After that, a prompt can be as short as these:

- `DBWORK how many orders were placed on shop beta last week, by day?`
- `DBWORK which collections in logs production have no index on createdAt?`
- `DBWORK find the 20 most recent failed payments on shop production and group them by error code`
- `DBWORK compare the users table on beta and production: columns, row counts and how often each column is empty`
- `DBWORK what does a typical document in events look like, and which fields are sometimes missing?`
- `DBWORK explain why this query is slow and suggest an index: SELECT ...`
- `DBWORK what is stored under session:1234 on cache beta, and when does it expire?`
- `DBWORK check that all my connections work and tell me which use privileged accounts`

The agent picks the connection from the aliases and environments in `db-work targets`, so name targets the way you talk about them, for example `shop:beta` and `shop:production`.
