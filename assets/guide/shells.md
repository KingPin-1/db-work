# Shell-safe input

Use files in every shell; this avoids dollar expansion, quote damage and lost JSON types. Files may contain a UTF-8 BOM. --file - reads stdin; only one input may use stdin per command. Never place passwords or URIs in arguments/history.

PowerShell:
```powershell
db-work find 'example:mongo' 'events' --file .\query.json --json
db-work sql 'example:postgres' --file .\query.sql --params-file .\params.json --pagesize 20 --page_no 1 --json
$env:DB_WORK_HOME = 'C:\private\db-work'
```

Bash:
```bash
db-work find 'example:mongo' 'events' --file ./query.json --json
db-work sql 'example:postgres' --file ./query.sql --params-file ./params.json --json
DB_WORK_HOME="$HOME/.db-work-isolated" db-work targets --json
```

cmd.exe:
```bat
db-work find "example:mongo" "events" --file query.json --json
db-work sql "example:postgres" --file query.sql --params-file params.json --json
set "DB_WORK_HOME=C:\private\db-work"
```

For Redis or Valkey, save `{"key":"session:1234","type":"string","length":1024}` in `read.json` and run `db-work read cache:beta --file read.json --json` in any shell. Use a key file for inspect and count when a key is binary, empty, shell-sensitive or starts with a dash.

Create JSON/SQL in an editor rather than shell interpolation. In PowerShell single-quoted here-strings preserve literal $operators/$1 if file creation is needed. JSON params must be an array; encode precision-sensitive numeric values as strings and cast explicitly in SQL.
