//go:build blackbox

package blackbox

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	dbwork "github.com/KingPin-1/db-work"
)

const helpTail = "\nAll commands support --help and --json. Input files may be - for stdin (only one stdin file per invocation). Run db-work guide for the workflow."

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	cases := []struct {
		args          []string
		code, message string
	}{
		{[]string{"foo"}, "USAGE", "Unknown command. Run db-work guide."},
		{[]string{"sql"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"doctor"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"version", "x"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"explain", "a", "b", "c"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"targets", "-x"}, "USAGE", "Unsupported short option. Use --help."},
		{[]string{"targets", "--bogus"}, "USAGE", "Unsupported or repeated command flag. Use --help."},
		{[]string{"list", "a", "--all", "--all"}, "USAGE", "Unsupported or repeated command flag. Use --help."},
		{[]string{"count", "a", "b", "--params-file", "x"}, "USAGE", "Unsupported or repeated command flag. Use --help."},
		{[]string{"sql", "a", "--file"}, "USAGE", "Flag requires a value."},
		{[]string{"sql", "a", "--pagesize", "--page_no", "1"}, "USAGE", "Flag requires a value."},
		{[]string{"guide", "nope"}, "USAGE", expect( // differs:13
			"Unknown guide topic. Use setup, mongo, postgres, output, safety, recipes, shells, starter or agents.",
			"Unknown guide topic. Use setup, mongo, postgres, redis, output, safety, recipes, shells, starter or agents.")},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.args, "_"), func(t *testing.T) {
			h.run(c.args...).wantErr(c.code, c.message)
		})
	}
}

func TestErrorEnvelopeShape(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	client := `{"ok":false,"command":"foo","target":null,"count":0,"rows":[],"meta":{"duration_ms":0,"pagesize":null,"page_no":null,"has_more":false,"truncated":false,"truncation_reason":null,"query_timeout_ms":null,"serialized_row_bytes":2},"warnings":[],"next":[],"error":{"code":"USAGE","message":"Unknown command. Run db-work guide.","driver_code":"USAGE","error_class":"Error"}}`
	if got := h.run("foo").normalized(); got != client {
		t.Fatalf("client error envelope\n got %s\nwant %s", got, client)
	}
	inner := `{"ok":false,"command":null,"target":null,"count":0,"rows":[],"meta":{"duration_ms":0,"pagesize":null,"page_no":null,"has_more":false,"truncated":false,"truncation_reason":null,"query_timeout_ms":null},"warnings":[],"next":["Run db-work guide or the command with --help."],"error":{"code":"USAGE","message":"Unknown command. Run db-work guide.","driver_code":"USAGE","error_class":"Error"}}`
	if got := h.run("foo", "--help").normalized(); got != inner {
		t.Fatalf("command error envelope\n got %s\nwant %s", got, inner)
	}
	r := h.run("guide", "nope")
	if r.rawField("command") != `"guide"` || r.rawField("next") != `["Run db-work guide or the command with --help."]` {
		t.Fatalf("guide error envelope: %s", r.stdout)
	}
}

func TestHelp(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	investigation := map[string]string{
		"guide":     expect("guide [setup|mongo|postgres|output|safety|recipes|shells|starter|agents]", "guide [setup|mongo|postgres|redis|output|safety|recipes|shells|starter|agents]"),
		"help":      "help [TOPIC]",
		"version":   "version",
		"setup":     "setup [--template PATH]",
		"targets":   "targets [--json]",
		"doctor":    "doctor TARGET [--json]",
		"list":      "list TARGET [--all] [--json]",
		"inspect":   "inspect TARGET OBJECT [--sample 2] [--file filter-or-projection.json] [--json]",
		"find":      expect("find TARGET COLLECTION --file query.json [--json]", "find TARGET COLLECTION --file query.json [--max-text N] [--json]"),
		"aggregate": expect("aggregate TARGET COLLECTION --file pipeline.json [--json]", "aggregate TARGET COLLECTION --file pipeline.json [--max-text N] [--json]"),
		"count":     "count TARGET COLLECTION --file filter.json [--json]",
		"sql":       expect("sql TARGET --file query.sql [--params-file params.json] [--pagesize 20] [--page_no 1] [--json]", "sql TARGET --file query.sql [--params-file params.json] [--pagesize 20] [--page_no 1] [--max-text N] [--json]"),
		"explain":   "explain TARGET [COLLECTION] --file FILE [--params-file FILE] [--json]",
	}
	// differs:13
	if isV3 {
		investigation["list"] += "\ndb-work list TARGET [--file scan.json] [--db N] [--json]"
		investigation["inspect"] += "\ndb-work inspect TARGET KEY [--db N] [--json]\ndb-work inspect TARGET --file key.json [--db N] [--json]"
		investigation["count"] += "\ndb-work count TARGET [KEY] [--db N] [--json]\ndb-work count TARGET --file key.json [--db N] [--json]"
		investigation["read"] = "read TARGET --file read.json [--db N] [--max-text N] [--json]"
	}
	for cmd, usage := range investigation {
		r := h.run(cmd, "--help").mustOK()
		if got := r.row(0)["help"]; got != "db-work "+usage+helpTail {
			t.Errorf("%s --help: %q", cmd, got)
		}
	}
	service := map[string]string{
		"status":  "status [--json]",
		"open":    "open [--json]",
		"stop":    "stop [--json]",
		"history": "history [--json]",
		"target":  "target add|edit --file PATH [--json]",
		"export":  "export --file PATH [--json]   (writes connection URIs in plain text)",
		"import":  "import --file PATH [--replace] [--json]",
		// Wording only: v3 no longer names a VPN in user-facing text.
		"remote": expect("remote on [--address IP] | off | status [--json]   (dashboard access over the VPN)", "remote on [--address IP] | off | status [--json]   (dashboard access from other computers)"),
		"serve":  "serve",
	}
	for cmd, usage := range service {
		r := h.run(cmd, "--help").mustOK()
		if got := r.row(0)["help"]; got != "db-work "+usage {
			t.Errorf("%s --help: %q", cmd, got)
		}
		if r.rawField("meta") != `{"duration_ms":0,"pagesize":null,"page_no":null,"has_more":false,"truncated":false,"truncation_reason":null,"query_timeout_ms":null,"serialized_row_bytes":`+itoa(len(mustJSON(r.rows())))+`}` {
			t.Errorf("%s --help meta: %s", cmd, r.rawField("meta"))
		}
	}
	r := h.runWith(runOpts{human: true}, "sql", "--help")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "sql: 1 row(s)\n[\n  {\n    \"help\": \"db-work sql TARGET") {
		t.Fatalf("human help: %q", r.stdout)
	}
	if h.run("--help").mustOK().rawField("command") != `"guide"` {
		t.Fatal("--help alone should be guide --help")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestVersionAndGuide(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	r := h.runWith(runOpts{human: true}, "version")
	if r.code != 0 || r.stdout != binVer+"\n" {
		t.Fatalf("version: %q", r.stdout)
	}
	if isV3 && binVer != dbwork.Version() {
		t.Fatalf("v3 version is %q", binVer)
	}
	if got := h.run("--version").mustOK().row(0)["version"]; got != binVer {
		t.Fatalf("--version: %v", got)
	}
	topics := []string{"", "setup", "mongo", "postgres", "output", "safety", "recipes", "shells", "starter", "agents"}
	if isV3 { // differs:13
		topics = append(topics, "redis")
	}
	for _, topic := range topics {
		args := []string{"guide"}
		if topic != "" {
			args = append(args, topic)
		}
		g, _ := h.run(args...).mustOK().row(0)["guide"].(string)
		if len(g) < 100 {
			t.Errorf("guide %s too short", topic)
		}
		hr := h.runWith(runOpts{human: true}, args...)
		if hr.code != 0 || hr.stdout != g+"\n" {
			t.Errorf("human guide %s differs from JSON text", topic)
		}
	}
	if g, _ := h.run("help", "safety").mustOK().row(0)["guide"].(string); !strings.Contains(g, "safeguards") {
		t.Error("help TOPIC should print the guide topic")
	}
	if g, _ := h.run("guide", "agents").mustOK().row(0)["guide"].(string); !strings.Contains(g, "```markdown") {
		t.Error("guide agents needs the markdown block")
	}
	hr := h.runWith(runOpts{human: true})
	if hr.code != 0 || !strings.HasPrefix(hr.stdout, "# db-work") {
		t.Errorf("db-work alone should print the guide: %q", hr.stdout[:min(40, len(hr.stdout))])
	}
}

func TestHumanOutput(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	r := h.runWith(runOpts{human: true}, "foo")
	if r.code != 1 || r.stdout != "" || r.stderr != "USAGE: Unknown command. Run db-work guide.\n" {
		t.Fatalf("human error: code %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
	r = h.runWith(runOpts{human: true}, "targets")
	if r.code != 0 || r.stdout != "targets: 0 row(s)\n" {
		t.Fatalf("human targets: %q %q", r.stdout, r.stderr)
	}
}

func TestSetup(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	r := h.run("setup").mustOK()
	row := r.row(0)
	if row["home"] != h.dir || mustJSON(row["files"]) != `[".env","config.json"]` && mustJSON(row["files"]) != `["config.json",".env"]` {
		t.Fatalf("setup row: %s", r.stdout)
	}
	if r.rawField("next") != `["Edit the nonsecret target map and fill private .env values. Run db-work targets."]` {
		t.Fatalf("setup next: %s", r.rawField("next"))
	}
	env, _ := os.ReadFile(filepath.Join(h.dir, ".env"))
	if string(env) != "# Private credentials; never share this file. Values are literal.\nDB_WORK_MONGO_URI=\nDB_WORK_PG_USER=\nDB_WORK_PG_PASSWORD=\n" {
		t.Fatalf(".env: %q", env)
	}
	for _, name := range []string{"config.json", ".env"} {
		st, err := os.Stat(filepath.Join(h.dir, name))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode: %v %v", name, st.Mode(), err)
		}
	}
	h.run("setup").wantErr("CONFIG_EXISTS", "Setup refuses existing config.json or .env.")
	tr := h.run("targets").mustOK()
	if tr.rawField("rows") != `[{"alias":"example:mongo","engine":"mongo","database":"example","environment":"local","shared_with":[],"notes":"Replace with an exact authorized database name."},{"alias":"example:postgres","engine":"postgres","database":"example","environment":"local","shared_with":[]}]` {
		t.Fatalf("targets after setup: %s", tr.rawField("rows"))
	}

	other := newHome(t)
	writeFile(t, other.dir, "bad.json", `{"version":1,"bogus":1}`)
	other.run("setup", "--template", filepath.Join(other.dir, "bad.json")).wantErr("INVALID_INPUT", "config has unsupported keys. Allowed: version, connections, targets.")
	other.run("setup", "--template", filepath.Join(other.dir, "missing.json")).wantErr("CONFIG_ERROR", "Cannot read valid setup template.")
	writeFile(t, other.dir, "v2.json", `{"version":2,"connections":{},"targets":{}}`)
	other.run("setup", "--template", filepath.Join(other.dir, "v2.json")).wantErr("CONFIG_ERROR", "Config requires version 1, connections and targets.")
}

func TestConfigRules(t *testing.T) {
	t.Parallel()
	cfg := func(environment string) string {
		return `{"version":1,"connections":{"pg":{"engine":"postgres","uri_env":"BB_PG"}},"targets":{"t1":{"connection":"pg","database":"db1","environment":"` + environment + `","shared_with":["x"],"notes":"root access"},"2":{"connection":"pg","database":"db2","environment":"beta","shared_with":[]}}}`
	}
	h := newHome(t)
	writeFile(t, h.dir, "config.json", cfg("preprod"))
	r := h.run("targets").mustOK()
	// JavaScript object order puts integer-like aliases first.
	if r.rawField("rows") != `[{"alias":"2","engine":"postgres","database":"db2","environment":"beta","shared_with":[]},{"alias":"t1","engine":"postgres","database":"db1","environment":"production","shared_with":["x"],"notes":"root access"}]` {
		t.Fatalf("targets: %s", r.rawField("rows"))
	}
	writeFile(t, h.dir, ".env", "\uFEFF# comment\n\n  export BB_PG = '"+deadPG+"'  \r\nOTHER=\"x\"\n")
	h.run("doctor", "t1").wantErr("CONNECTION_FAILED")
	h.runWith(runOpts{env: []string{"BB_PG="}}, "doctor", "t1").wantErr("CONFIG_ERROR", "A required private environment value is missing. Fill the configured environment keys.")
	h.runWith(runOpts{env: []string{"BB_PG=mysql://x"}}, "doctor", "t1").wantErr("CONFIG_ERROR", "Invalid private PostgreSQL URI.")

	for name, body := range map[string]string{
		"lone_cr":    "BB_PG=" + deadPG + "\rX=1\n",
		"bad_key":    "1BAD=x\n",
		"no_equals":  "JUSTTEXT\n",
		"inline_cmt": "BB_PG=x # comment\nexport =1\nexport\tX\n",
	} {
		t.Run(name, func(t *testing.T) {
			writeFile(t, h.dir, ".env", body)
			h.run("targets").wantErr("CONFIG_ERROR", "Invalid line in private .env file.")
		})
	}
	writeFile(t, h.dir, ".env", "BB_PG='unclosed\n")
	h.run("targets").wantErr("CONFIG_ERROR", "Unclosed quote in private .env.")
	writeFile(t, h.dir, ".env", "export=1\nexport  =2\n")
	h.run("targets").mustOK()

	// UTF-16 files written by Windows PowerShell 5.1.
	writeFile(t, h.dir, ".env", string(utf16le("\uFEFFBB_PG="+deadPG+"\r\n")))
	writeFile(t, h.dir, "config.json", string(utf16le("\uFEFF"+cfg("local"))))
	h.run("doctor", "t1").wantErr("CONNECTION_FAILED")

	for name, body := range map[string]string{
		"not_json":   `{`,
		"bad_engine": `{"version":1,"connections":{"x":{"engine":"unknown","uri_env":"A"}},"targets":{}}`,
		"bad_env":    `{"version":1,"connections":{"x":{"engine":"mongo","uri_env":"A"}},"targets":{"t":{"connection":"x","database":"d","environment":"staging","shared_with":[]}}}`,
		"mongo_host": `{"version":1,"connections":{"x":{"engine":"mongo","uri_env":"A","host":"h"}},"targets":{}}`,
		"bad_port":   `{"version":1,"connections":{"x":{"engine":"postgres","host":"h","port":70000,"user_env":"U","password_env":"P"}},"targets":{}}`,
		"bad_ref":    `{"version":1,"connections":{},"targets":{"t":{"connection":"nope","database":"d","environment":"local","shared_with":[]}}}`,
		"extra_key":  `{"version":1,"connections":{},"targets":{"t":{"connection":"x","database":"d","environment":"local","shared_with":[],"owner":"me"}}}`,
		"bad_host":   `{"version":1,"connections":{"x":{"engine":"postgres","host":"a b","user_env":"U","password_env":"P"}},"targets":{}}`,
	} {
		want := map[string][2]string{
			"not_json":   {"CONFIG_ERROR", "Cannot load private config. Run db-work setup and edit config.json/.env in DB_WORK_HOME or ~/.db-work."},
			"bad_engine": {"CONFIG_ERROR", "Unknown connection engine."},
			"bad_env":    {"CONFIG_ERROR", "Invalid target environment. Use production, beta or local."},
			"mongo_host": {"CONFIG_ERROR", "Mongo connections require only engine and uri_env."},
			"bad_port":   {"CONFIG_ERROR", "Invalid port."},
			"bad_ref":    {"CONFIG_ERROR", "Target references an unknown connection."},
			"extra_key":  {"INVALID_INPUT", "target has unsupported keys. Allowed: connection, database, environment, shared_with, notes."},
			"bad_host":   {"CONFIG_ERROR", "Invalid Postgres host."},
		}[name]
		t.Run(name, func(t *testing.T) {
			writeFile(t, h.dir, ".env", "")
			writeFile(t, h.dir, "config.json", body)
			h.run("targets").wantErr(want[0], want[1])
		})
	}
}

func TestConfigRedisDifference13(t *testing.T) {
	t.Parallel()
	t.Run("differs:13", func(t *testing.T) {
		h := newHome(t)
		writeFile(t, h.dir, "config.json", `{"version":1,"connections":{"cache":{"engine":"redis","uri_env":"BB_CACHE"}},"targets":{"cache:beta":{"connection":"cache","database":"3","environment":"beta","shared_with":[]}}}`)
		r := h.run("targets")
		if !isV3 {
			r.wantErr("CONFIG_ERROR", "Unknown connection engine.")
			return
		}
		if r.mustOK().rawField("rows") != `[{"alias":"cache:beta","engine":"redis","database":"3","environment":"beta","shared_with":[]}]` {
			t.Fatalf("Redis target registration: %s", r.stdout)
		}
	})
}

func utf16le(s string) []byte {
	var out []byte
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			hi, lo := 0xd800+(r>>10), 0xdc00+(r&0x3ff)
			out = append(out, byte(hi), byte(hi>>8), byte(lo), byte(lo>>8))
			continue
		}
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func TestInputs(t *testing.T) {
	t.Parallel()
	h := newHome(t, withEnv("BB_PG="+deadPG, "BB_MONGO="+deadMongo))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")
	h.addTarget("mg", "mongo", "logs", "BB_MONGO")
	file := func(name, body string) string { return writeFile(t, h.dir, name, body) }
	cases := []struct {
		name          string
		args          []string
		stdin         string
		code, message string
	}{
		{"two_stdin", []string{"sql", "pg", "--file", "-", "--params-file", "-"}, "", "INVALID_INPUT", "Only one input may consume stdin."},
		{"missing_file", []string{"sql", "pg", "--file", filepath.Join(h.dir, "nope.sql")}, "", "INPUT_FILE", "Cannot read input file. Check the path and permissions."},
		{"big_file", []string{"sql", "pg", "--file", file("big.sql", "SELECT 1 --"+strings.Repeat("x", 4*1024*1024))}, "", "INVALID_INPUT", "Input exceeds 4 MiB."},
		{"big_stdin", []string{"sql", "pg", "--file", "-"}, "SELECT 1 --" + strings.Repeat("x", 4*1024*1024), "INVALID_INPUT", "Input exceeds 4 MiB."},
		{"no_file", []string{"find", "mg", "c"}, "", "INVALID_INPUT", "This command requires --file."},
		{"unsafe_int", []string{"find", "mg", "c", "--file", "-"}, `{"filter":{"n":9007199254740993}}`, "INVALID_INPUT", "Unsafe JSON integer literal. Use $numberLong in Mongo EJSON or a string parameter in PostgreSQL."},
		{"unsafe_exp", []string{"count", "mg", "c", "--file", "-"}, `{"n":1.5e300}`, "INVALID_INPUT", "Unsafe JSON integer literal. Use $numberLong in Mongo EJSON or a string parameter in PostgreSQL."},
		{"nonfinite", []string{"count", "mg", "c", "--file", "-"}, `{"n":1e400}`, "INVALID_INPUT", "Nonfinite numeric literal; use explicit Extended JSON for Mongo values."},
		{"string_digits_ok_bad_json", []string{"count", "mg", "c", "--file", "-"}, `{"n":"9007199254740993",}`, "INVALID_INPUT", "Invalid JSON/Extended JSON input."},
		{"bad_ejson", []string{"count", "mg", "c", "--file", "-"}, `{"d":{"$date":5}}`, "INVALID_INPUT", "Invalid JSON/Extended JSON input."},
		{"bad_oid", []string{"count", "mg", "c", "--file", "-"}, `{"_id":{"$oid":"xyz"}}`, "INVALID_INPUT", "Invalid JSON/Extended JSON input."},
		{"count_array", []string{"count", "mg", "c", "--file", "-"}, `[]`, "INVALID_INPUT", "Mongo filter must be a plain EJSON document."},
		{"sql_on_mongo", []string{"sql", "mg", "--file", "-"}, "SELECT 1", "INVALID_INPUT", "SQL and params files require a PostgreSQL target."},
		{"params_on_mongo", []string{"explain", "mg", "c", "--file", "-", "--params-file", file("p.json", "[]")}, "{}", "INVALID_INPUT", "SQL and params files require a PostgreSQL target."},
		{"find_on_pg", []string{"find", "pg", "c", "--file", "-"}, "{}", "INVALID_INPUT", "This command requires a Mongo target."},
		{"explain_mongo_no_coll", []string{"explain", "mg", "--file", "-"}, "{}", "INVALID_INPUT", "Mongo explain requires a collection."},
		{"explain_pg_coll", []string{"explain", "pg", "c", "--file", "-"}, "SELECT 1", "INVALID_INPUT", "PostgreSQL explain does not accept a collection."},
		{"params_not_array", []string{"sql", "pg", "--file", "-", "--params-file", file("obj.json", `{"a":1}`)}, "SELECT 1", "INVALID_INPUT", "Params file must be a JSON array."},
		{"pagesize_zero", []string{"sql", "pg", "--file", "-", "--pagesize", "0"}, "SELECT 1", "INVALID_INPUT", "pagesize must be an integer from 1 to 200."},
		{"pagesize_text", []string{"sql", "pg", "--file", "-", "--pagesize", "abc"}, "SELECT 1", "INVALID_INPUT", "pagesize must be an integer from 1 to 200."},
		{"page_skip", []string{"sql", "pg", "--file", "-", "--page_no", "502"}, "SELECT 1", "INVALID_INPUT", "page_no must be positive and skip at most 10000 records."},
		{"sample_high", []string{"inspect", "pg", "public.events", "--sample", "21"}, "", "INVALID_INPUT", "sample must be from 1 to 20."},
		{"find_keys", []string{"find", "mg", "c", "--file", "-"}, `{"filter":{},"limit":5}`, "INVALID_INPUT", "request has unsupported keys. Allowed: filter, projection, sort, pagesize, page_no."},
		{"agg_keys", []string{"aggregate", "mg", "c", "--file", "-"}, `{"pipeline":[],"filter":{}}`, "INVALID_INPUT", "request has unsupported keys. Allowed: pipeline, pagesize, page_no."},
		{"find_filter_array", []string{"find", "mg", "c", "--file", "-"}, `{"filter":[]}`, "INVALID_INPUT", "filter must be an object."},
		{"sort_dir", []string{"find", "mg", "c", "--file", "-"}, `{"sort":{"a":2}}`, "INVALID_INPUT", "Sort directions must be 1 or -1."},
		{"sort_meta", []string{"find", "mg", "c", "--file", "-"}, `{"sort":{"a":{"$meta":"indexKey"}}}`, "INVALID_INPUT", "Only textScore sort metadata is supported."},
		{"mongo_pagesize", []string{"find", "mg", "c", "--file", "-"}, `{"pagesize":201}`, "INVALID_INPUT", "pagesize must be an integer from 1 to 200."},
		{"mongo_page_no", []string{"find", "mg", "c", "--file", "-"}, `{"pagesize":200,"page_no":52}`, "INVALID_INPUT", "page_no must be positive and skip at most 10000 records."},
		{"empty_sql", []string{"sql", "pg", "--file", "-"}, " \n\t", "INVALID_INPUT", "SQL file is empty."},
		{"inspect_columns", []string{"inspect", "pg", "public.events", "--file", file("cols.json", `{"cols":["id"]}`)}, "", "INVALID_INPUT", "PostgreSQL inspect projection has unsupported keys. Allowed: columns."},
		{"unknown_target", []string{"doctor", "nope"}, "", "UNKNOWN_TARGET", "Unknown target alias. Run db-work targets."},
	}
	parallelEach(t, cases, func(c struct {
		name          string
		args          []string
		stdin         string
		code, message string
	}) string {
		return c.name
	}, func(t *testing.T, c struct {
		name          string
		args          []string
		stdin         string
		code, message string
	}) {
		r := h.runWith(runOpts{stdin: c.stdin}, c.args...)
		if c.name == "inspect_columns" {
			// The projection is checked after connecting, so a dead target reports the connection first.
			r.wantErr("CONNECTION_FAILED")
			return
		}
		r.wantErr(c.code, c.message)
	})
	bom := file("bom.sql", "\uFEFFSELECT 1")
	h.run("sql", "pg", "--file", bom).wantErr("CONNECTION_FAILED")
	h.run("sql", "pg", "--file", file("u16.sql", string(utf16le("\uFEFFSELECT 1")))).wantErr("CONNECTION_FAILED")
	rel := h.runWith(runOpts{}, "sql", "pg", "--file", "bom.sql")
	rel.wantErr("CONNECTION_FAILED")
}

func TestPGCallerInputFiles(t *testing.T) {
	if !isV3 {
		t.Skip("caller-side process substitution requires v3")
	}
	t.Parallel()
	h := pgHome(t)
	writeFile(t, h.dir, "params.json", "\ufeff[42]")
	query := `SELECT $1::int AS answer`
	got := h.runWith(runOpts{bin: "bash"}, "-c",
		`exec "$1" sql pg --file <(printf '%s' "$2") --params-file params.json --json`,
		"db-work-test", h.bin, query).mustOK()
	if got.rawField("rows") != `[[42]]` {
		t.Fatalf("unexpected SQL rows: %s", got.rawField("rows"))
	}

	if oldBin := os.Getenv("DB_WORK_OLD_SERVICE_BIN"); oldBin != "" {
		pgURI, _ := requireFixtures(t)
		old := newHome(t, withBin(oldBin), withEnv("BB_PG="+pgURI))
		old.addTarget("pg", "postgres", "postgres", "BB_PG")
		writeFile(t, old.dir, "query.sql", "SELECT 42")
		r := old.runWith(runOpts{bin: h.bin}, "sql", "pg", "--file", "query.sql").mustOK()
		if r.rawField("rows") != `[[42]]` {
			t.Fatalf("unexpected old service SQL rows: %s", r.rawField("rows"))
		}
	}
}

func TestCallerInputPathOrder(t *testing.T) {
	if !isV3 {
		t.Skip("caller-side special-file reads require v3")
	}
	t.Parallel()
	h := newHome(t, withEnv("BB_PG="+deadPG))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")

	t.Run("maximum stdin and regular params", func(t *testing.T) {
		writeFile(t, h.dir, "params.json", "[]"+strings.Repeat(" ", (4<<20)-2))
		h.runWith(runOpts{stdin: strings.Repeat("\x00", 4<<20)}, "sql", "missing", "--file", "-", "--params-file", "params.json").
			wantErr("UNKNOWN_TARGET")
	})

	t.Run("mixed input above the general local body limit", func(t *testing.T) {
		h.runWith(runOpts{bin: "bash", stdin: strings.Repeat("\x00", 4<<20)}, "-c", `
			exec "$1" sql missing --file - --params-file <(cat params.json) --json
		`, "db-work-test", h.bin).wantErr("UNKNOWN_TARGET")
	})

	t.Run("maximum FIFOs in flag order", func(t *testing.T) {
		query := "SELECT 1"
		writeFile(t, h.dir, "query.sql", query+strings.Repeat(" ", (4<<20)-len(query)))
		writeFile(t, h.dir, "params.json", "[]"+strings.Repeat(" ", (4<<20)-2))
		h.runWith(runOpts{bin: "bash", timeout: 20 * time.Second}, "-c", `
			mkfifo params.fifo query.fifo || exit
			timeout 10 bash -c 'cat params.json >params.fifo && cat query.sql >query.fifo' >/dev/null 2>&1 &
			exec "$1" sql pg --params-file params.fifo --file query.fifo --json
		`, "db-work-test", h.bin).wantErr("CONNECTION_FAILED")
	})

	t.Run("stdin exceeds limit before service startup", func(t *testing.T) {
		fresh := newHome(t)
		fresh.runWith(runOpts{stdin: strings.Repeat(" ", (4<<20)+1)}, "sql", "pg", "--file", "-").
			wantErr("INVALID_INPUT", "Input exceeds 4 MiB.")
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(fresh.port)), time.Second)
		if err == nil {
			conn.Close()
			t.Fatal("oversized stdin started the service")
		}
	})

	t.Run("symlink parent", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(h.dir, "actual", "child"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("actual/child", filepath.Join(h.dir, "link")); err != nil {
			t.Fatal(err)
		}
		writeFile(t, h.dir, "query.sql", "SELECT 1")
		writeFile(t, filepath.Join(h.dir, "actual"), "query.sql", "")
		h.run("sql", "pg", "--file", "link/../query.sql").wantErr("CONNECTION_FAILED")
	})
}
