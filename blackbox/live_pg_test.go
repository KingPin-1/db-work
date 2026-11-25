//go:build blackbox

package blackbox

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// golden compares got with a file captured from the 2.0.1 build (DB_WORK_GOLDEN=write with the Node binary).
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(repoRoot, "blackbox", "testdata", "golden", name+".json")
	if os.Getenv("DB_WORK_GOLDEN") == "write" {
		if isV3 {
			t.Fatal("golden files are captured from the 2.0.1 build only")
		}
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden %s: run the suite once with DB_WORK_GOLDEN=write against 2.0.1", name)
	}
	if got != strings.TrimSuffix(string(want), "\n") {
		t.Fatalf("golden %s differs\n got: %s\nwant: %s", name, got, want)
	}
}

var oidPattern = regexp.MustCompile(`"(table_oid|data_type_oid)":(\d{5,})`)

// stableOIDs blanks object IDs the fixture's DDL assigns, so golden files survive fixture edits.
func stableOIDs(s string) string { return oidPattern.ReplaceAllString(s, `"$1":"user"`) }

func metaField(r *result, name string) string {
	var meta map[string]json.RawMessage
	json.Unmarshal(r.raw["meta"], &meta)
	return string(meta[name])
}

func pgHome(t *testing.T, extra ...string) *home {
	pgURI, _ := requireFixtures(t)
	h := newHome(t, withEnv(append([]string{"BB_PG=" + pgURI}, extra...)...))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")
	return h
}

func sql(h *home, query string, args ...string) *result {
	return h.runWith(runOpts{stdin: query}, append([]string{"sql", "pg", "--file", "-"}, args...)...)
}

func TestPGDoctorListInspect(t *testing.T) {
	t.Parallel()
	h := pgHome(t)
	d := h.run("doctor", "pg").mustOK()
	row := d.row(0)
	want := map[string]any{"database": "postgres", "identity": "reader", "transaction_read_only": "on", "default_transaction_read_only": "on", "statement_timeout": "30s", "lock_timeout": "3s", "timezone": "UTC", "search_path": "pg_catalog,public", "superuser": false, "bypass_rls": false}
	for k, v := range want {
		if row[k] != v {
			t.Errorf("doctor %s = %v, want %v", k, row[k], v)
		}
	}
	keys := regexp.MustCompile(`"([a-z_]+)":`).FindAllStringSubmatch(d.rawField("rows"), 12)
	var order []string
	for _, k := range keys {
		order = append(order, k[1])
	}
	if strings.Join(order, ",") != "database,identity,version,transaction_read_only,default_transaction_read_only,statement_timeout,lock_timeout,timezone,search_path,superuser,bypass_rls,roles" {
		t.Errorf("doctor key order: %v", order)
	}
	if !strings.HasSuffix(d.rawField("rows"), `"roles":[{"rolname":"reader","rolsuper":false,"rolcreaterole":false,"rolcreatedb":false,"rolreplication":false,"rolbypassrls":false}]}]`) {
		t.Errorf("doctor roles: %s", d.rawField("rows"))
	}
	if d.rawField("warnings") != `["Role names do not prove all effective permissions. Object permissions can differ."]` || metaField(d, "query_timeout_ms") != "30000" {
		t.Errorf("doctor warnings/meta: %s", d.stdout)
	}
	golden(t, "pg_list", h.run("list", "pg").mustOK().rawField("rows"))
	all := h.run("list", "pg", "--all").mustOK()
	if all.meta()["truncation_reason"] != "row_budget" || num(all.env["count"]) != 200 || !strings.Contains(all.rawField("next"), "Metadata list capped") {
		t.Errorf("list --all cap: count %v meta %s next %s", all.env["count"], all.rawField("meta"), all.rawField("next"))
	}
	oid := regexp.MustCompile(`"oid":\d+`)
	golden(t, "pg_inspect_event_notes", oid.ReplaceAllString(h.run("inspect", "pg", "public.event_notes").mustOK().rawField("rows"), `"oid":0`))
	cols := writeFile(t, h.dir, "cols.json", `{"columns":["message","id"]}`)
	s := h.run("inspect", "pg", "public.events", "--file", cols, "--sample", "1").mustOK()
	golden(t, "pg_inspect_sample", stableOIDs(oid.ReplaceAllString(s.rawField("rows"), `"oid":0`)))
	h.run("inspect", "pg", `"MixedCase"`).mustOK()
	h.run("inspect", "pg", "public.nope").wantErr("OBJECT_NOT_FOUND", "Table/view not found. Use schema.table, quoting mixed-case names.")
	bad := writeFile(t, h.dir, "bad.json", `{"columns":["nope"]}`)
	h.run("inspect", "pg", "public.events", "--file", bad).wantErr("INVALID_INPUT", "Inspect requires 1–20 exact column names from table metadata.")
}

func TestPGTypesAndParams(t *testing.T) {
	t.Parallel()
	h := pgHome(t)
	r := sql(h, "SELECT * FROM public.types ORDER BY id").mustOK()
	golden(t, "pg_types", r.rawField("rows")+"\n"+stableOIDs(metaField(r, "columns")))
	params := writeFile(t, h.dir, "params.json", `[null, true, false, 0, -0, 1.5, 12345.678, 0.1, "text", "", [1, [2, null], "a\"b\\c", true], {"b": 1, "a": [true, null], "2": "x", "1": {"z": -0}}, [], [{"k": 1}], 123456789012, 1e-7, 5e-324]`)
	var cols []string
	for i := 1; i <= 17; i++ {
		cols = append(cols, "$"+itoa(i)+"::text")
	}
	p := sql(h, "SELECT "+strings.Join(cols, ", "), "--params-file", params).mustOK()
	golden(t, "pg_params", p.rawField("rows"))
	plain := writeFile(t, h.dir, "plain.json", `["x", 1]`)
	untyped := sql(h, "SELECT $1, $2", "--params-file", plain).mustOK()
	golden(t, "pg_params_untyped", untyped.rawField("rows")+"\n"+metaField(untyped, "columns"))
	h.runWith(runOpts{stdin: "SELECT 1"}, "explain", "pg", "--file", "-").mustOK()
	ex := h.runWith(runOpts{stdin: "SELECT id FROM public.events WHERE id = $1;"}, "explain", "pg", "--file", "-", "--params-file", writeFile(t, h.dir, "one.json", "[1]")).mustOK()
	plan, _ := ex.row0String()
	if !strings.Contains(plan, `"Plan"`) || ex.rawField("warnings") != `["Planner estimates only; ANALYZE is never enabled."]` {
		t.Fatalf("explain: %s", ex.stdout)
	}
}

func (r *result) row0String() (string, bool) {
	rows := r.rows()
	if len(rows) == 0 {
		return "", false
	}
	s, ok := rows[0].(string)
	return s, ok
}

func TestPGPagingAndBudget(t *testing.T) {
	t.Parallel()
	h := pgHome(t)
	q := "SELECT id, title FROM public.paging ORDER BY id"
	r := sql(h, q, "--pagesize", "50", "--page_no", "3").mustOK()
	rows := r.rows()
	if len(rows) != 50 || num(rows[0].([]any)[0]) != 101 || r.meta()["has_more"] != true || r.meta()["truncation_reason"] != "row_budget" || num(r.meta()["pagesize"]) != 50 || num(r.meta()["page_no"]) != 3 {
		t.Fatalf("page 3: %s", r.rawField("meta"))
	}
	if r.rawField("next") != `["Narrow projection for oversized values, or use pagesize/page_no for a bounded next page."]` {
		t.Fatalf("paging next: %s", r.rawField("next"))
	}
	if r.rawField("warnings") != `["SQL rows are arrays; use column metadata to distinguish duplicate names. Stable paging requires explicit ORDER BY. Calls do not share a snapshot."]` {
		t.Fatalf("sql warnings: %s", r.rawField("warnings"))
	}
	last := sql(h, q, "--pagesize", "50", "--page_no", "10").mustOK()
	if len(last.rows()) != 50 || last.meta()["has_more"] != false || last.meta()["truncated"] != false || last.rawField("next") != "[]" {
		t.Fatalf("last page: %s", last.rawField("meta"))
	}
	if past := sql(h, q, "--pagesize", "50", "--page_no", "11").mustOK(); len(past.rows()) != 0 {
		t.Fatal("past the end should be empty")
	}
	def := sql(h, q).mustOK()
	if len(def.rows()) != 20 || num(def.meta()["pagesize"]) != 20 || num(def.meta()["page_no"]) != 1 {
		t.Fatalf("default paging: %s", def.rawField("meta"))
	}
	budget := sql(h, "SELECT id, body FROM public.big WHERE id < 100 ORDER BY id", "--pagesize", "10").mustOK()
	if len(budget.rows()) != 3 || budget.meta()["truncation_reason"] != "byte_budget" || budget.meta()["has_more"] != true {
		t.Fatalf("byte budget: %s", budget.rawField("meta"))
	}
	if b := num(budget.meta()["serialized_row_bytes"]); b < 900000 || len(budget.stdout) > 1024*1024 {
		t.Fatalf("byte budget sizes: rows %v envelope %d", b, len(budget.stdout))
	}
	over := sql(h, "SELECT body FROM public.big WHERE id = 100").mustOK()
	if len(over.rows()) != 0 || over.meta()["truncation_reason"] != "oversized_document" || num(over.meta()["serialized_row_bytes"]) != 2 {
		t.Fatalf("oversized: %s", over.rawField("meta"))
	}
	human := h.runWith(runOpts{human: true, stdin: "SELECT body FROM public.big WHERE id = 100"}, "sql", "pg", "--file", "-")
	if human.code != 0 || human.stdout != "sql: 0 row(s) — pg / postgres\n" || !strings.Contains(human.stderr, "Results omitted: oversized_document. Narrow the projection or request the next page.\n") {
		t.Fatalf("human oversized: %q %q", human.stdout, human.stderr)
	}
	ctrl := h.runWith(runOpts{human: true, stdin: "SELECT c_text FROM public.types WHERE id = 3"}, "sql", "pg", "--file", "-")
	if !strings.Contains(ctrl.stdout, `\u0001`) || strings.ContainsRune(ctrl.stdout, 0x1b) {
		t.Fatalf("human output must escape control characters: %q", ctrl.stdout)
	}
}

func TestPGErrors(t *testing.T) {
	t.Parallel()
	pgURI, _ := requireFixtures(t)
	u, _ := url.Parse(pgURI)
	wrong := *u
	wrong.User = url.UserPassword("reader", "wrong")
	otherDB := *u
	otherDB.Path = "/other"
	nodb := *u
	h := newHome(t, withEnv("BB_PG="+pgURI, "BB_WRONG="+wrong.String(), "BB_OTHER="+otherDB.String(), "BB_PREFER="+pgURI+"?sslmode=prefer", "BB_REQUIRE="+pgURI+"?sslmode=require", "BB_DISABLE="+pgURI+"?sslmode=disable&application_name=x&options=-c%20default_transaction_read_only%3Doff", "BB_NODB="+nodb.String()))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")
	h.addTarget("wrong", "postgres", "postgres", "BB_WRONG")
	h.addTarget("other", "postgres", "postgres", "BB_OTHER")
	h.addTarget("prefer", "postgres", "postgres", "BB_PREFER")
	h.addTarget("disable", "postgres", "postgres", "BB_DISABLE")
	h.addTarget("nodb", "postgres", "nosuchdb", "BB_NODB")
	denied := sql(h, "SELECT id FROM public.restricted").wantErr("ACCESS_DENIED", "Access denied. Verify private credentials and the selected database permissions.")
	if denied.rawField("error") != `{"code":"ACCESS_DENIED","message":"Access denied. Verify private credentials and the selected database permissions.","driver_code":"42501"}` {
		t.Fatalf("ACCESS_DENIED envelope: %s", denied.rawField("error"))
	}
	if denied.rawField("target") != `{"alias":"pg","engine":"postgres","database":"postgres","environment":"local","shared_with":[]}` {
		t.Fatalf("error target: %s", denied.rawField("target"))
	}
	h.run("doctor", "wrong").wantErr("ACCESS_DENIED")
	if d := h.run("doctor", "other").mustOK(); d.row(0)["database"] != "postgres" {
		t.Fatal("the target database must win over the URI path")
	}
	h.run("doctor", "prefer").wantErr("CONFIG_ERROR", "Unsupported PostgreSQL URI sslmode; configure ssl explicitly.")
	d := h.run("doctor", "disable").mustOK().row(0)
	if d["default_transaction_read_only"] != "on" {
		t.Fatal("URI options must not change session settings")
	}
	nd := h.run("doctor", "nodb").wantErr("DATABASE_UNAVAILABLE", "The configured database is unavailable; verify its exact name and access.")
	if nd.rawField("error") != `{"code":"DATABASE_UNAVAILABLE","message":"The configured database is unavailable; verify its exact name and access.","driver_code":"3D000"}` {
		t.Fatalf("3D000 envelope: %s", nd.rawField("error"))
	}
	syntax := sql(h, "SELECT nosuchcol FROM public.events").wantErr("DATABASE_ERROR")
	detail, hasDetail := errOf(syntax.env)["detail"].(map[string]any)
	if hasDetail != isV3 {
		t.Fatalf("differs:5 error.detail presence: %s", syntax.rawField("error"))
	}
	if isV3 {
		if !strings.Contains(detail["message"].(string), "nosuchcol") || num(detail["position"]) != 8 {
			t.Fatalf("differs:5 detail: %v", detail)
		}
		if strings.Contains(h.get("/api/history").text, "nosuchcol") {
			t.Fatal("detail must not be stored in history")
		}
	}
	if divide := sql(h, "SELECT 1/0"); isV3 && errOf(divide.env)["detail"] == nil {
		t.Fatalf("differs:5 class 22 detail: %s", divide.stdout)
	}
	if denied := errOf(sql(h, "SELECT id FROM public.restricted").env); denied["detail"] != nil {
		t.Fatal("ACCESS_DENIED never carries detail")
	}
	long := sql(h, "SELECT repeat('é', 500), 'short'", "--max-text", "100")
	if !isV3 {
		long.wantErr("USAGE", "Unsupported or repeated command flag. Use --help.")
	} else {
		long.mustOK()
		if long.rawField("rows") != `[[{"db_work_shortened":{"prefix":"`+strings.Repeat("é", 100)+`","length":500}},"short"]]` || metaField(long, "shortened_values") != "1" {
			t.Fatalf("differs:6 max-text: %s", long.stdout)
		}
		sql(h, "SELECT 1", "--max-text", "99").wantErr("INVALID_INPUT")
	}
}

func TestPGConfigForms(t *testing.T) {
	t.Parallel()
	pgURI, _ := requireFixtures(t)
	u, _ := url.Parse(pgURI)
	pw, _ := u.User.Password()
	cfg := `{"version":1,"connections":{
	  "hostform":{"engine":"postgres","host":"` + u.Hostname() + `","port":` + u.Port() + `,"user_env":"BB_USER","password_env":"BB_PASS"},
	  "sslon":{"engine":"postgres","uri_env":"BB_PG","ssl":true},
	  "ssloff":{"engine":"postgres","uri_env":"BB_REQUIRE","ssl":false}},
	 "targets":{
	  "hostform":{"connection":"hostform","database":"postgres","environment":"local","shared_with":[]},
	  "sslon":{"connection":"sslon","database":"postgres","environment":"local","shared_with":[]},
	  "ssloff":{"connection":"ssloff","database":"postgres","environment":"local","shared_with":[]}}}`
	// Ambient libpq settings that must never apply.
	bogus := []string{"PGPASSWORD=wrong", "PGHOST=nonexistent.invalid", "PGPORT=1", "PGSSLMODE=require", "PGPASSFILE=/nonexistent", "PGSERVICE=nosuchservice", "PGSERVICEFILE=/nonexistent", "PGDATABASE=other", "PGUSER=nobody", "PGOPTIONS=-c default_transaction_read_only=off", "PGAPPNAME=x", "PGCONNECT_TIMEOUT=1", "PGSSLROOTCERT=/nonexistent", "PGTARGETSESSIONATTRS=primary"}
	h := newHome(t, withEnv(append([]string{"BB_PG=" + pgURI, "BB_REQUIRE=" + pgURI + "?sslmode=require", "BB_USER=reader", "BB_PASS=" + pw}, bogus...)...))
	writeFile(t, h.dir, "config.json", cfg)
	d := h.run("doctor", "hostform").mustOK().row(0)
	if d["identity"] != "reader" || d["database"] != "postgres" || d["default_transaction_read_only"] != "on" {
		t.Fatalf("host form doctor: %v", d)
	}
	if r := h.run("doctor", "sslon"); r.ok() {
		t.Fatal("ssl:true must require TLS, and the fixture has none")
	}
	h.run("doctor", "ssloff").mustOK()
}

// TestPGLockTimeout holds a table lock from another session so the read hits lock_timeout.
func TestPGLockTimeout(t *testing.T) {
	t.Parallel()
	h := pgHome(t)
	container := os.Getenv("FIXTURE_PG_CONTAINER")
	lock := exec.Command("docker", "exec", "-i", container, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1")
	lock.Stdin = strings.NewReader("BEGIN; LOCK public.locked IN ACCESS EXCLUSIVE MODE; SELECT pg_sleep(20); ROLLBACK;\n")
	if err := lock.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { lock.Process.Kill(); lock.Wait() }()
	held := false
	for range 50 {
		out := dockerExec(t, container, "", "psql", "-U", "postgres", "-Atc", "SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE c.relname = 'locked' AND l.mode = 'AccessExclusiveLock' AND l.granted")
		if strings.TrimSpace(out) == "1" {
			held = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !held {
		t.Fatal("lock not taken")
	}
	r := sql(h, "SELECT id FROM public.locked").wantErr("TIMEOUT", "Connection or query deadline exceeded. Check connectivity or narrow the query.")
	if r.rawField("error") != `{"code":"TIMEOUT","message":"Connection or query deadline exceeded. Check connectivity or narrow the query.","driver_code":"55P03"}` {
		t.Fatalf("lock timeout envelope: %s", r.rawField("error"))
	}
}
