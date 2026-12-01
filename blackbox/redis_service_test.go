//go:build blackbox

package blackbox

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func redisHTTPStatus(t *testing.T, r httpResult, status int) httpResult {
	t.Helper()
	if r.status != status {
		t.Fatalf("HTTP status %d, want %d", r.status, status)
	}
	return r
}

func redisNoLeak(t *testing.T, r httpResult, markers ...string) {
	t.Helper()
	for _, marker := range markers {
		if marker != "" && strings.Contains(r.text, marker) {
			t.Fatal("response disclosed a credential or request marker")
		}
	}
}

func redisDraft(alias, db, uri string) map[string]any {
	draft := map[string]any{"alias": alias, "engine": "redis", "database": db, "environment": "local"}
	if db == "" {
		delete(draft, "database")
	}
	if uri != "" {
		draft["uri"] = uri
	}
	return draft
}

func redisExport(entries ...map[string]any) map[string]any {
	return map[string]any{"db_work_export": 1, "targets": entries}
}

func TestRedisService(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	uri := os.Getenv("FIXTURE_REDIS_FULL_URI")
	adminURI := os.Getenv("FIXTURE_REDIS_ADMIN_URI")
	markers := []string{uri, adminURI, fmt.Sprintf("%x", sha256.Sum256([]byte("fixture"))), "fixture:db", "/wA=", "wrongtype-request.json"}
	h := newHome(t)
	h.run("status").mustOK()

	check := func(r httpResult, identity, assessment string, privileged bool) {
		t.Helper()
		wantProduct := "Redis "
		if strings.Contains(os.Getenv("FIXTURE_REDIS_IMAGE"), "valkey") {
			wantProduct = "Valkey "
		}
		server, _ := r.body["check"].(map[string]any)
		name, _ := server["server"].(string)
		_, hasReadOnly := server["read_only"]
		_, hasNopass := server["nopass"]
		if r.body["ok"] != true || !strings.HasPrefix(name, wantProduct) || server["identity"] != identity ||
			server["acl_assessment"] != assessment || server["privileged"] != privileged || mustJSON(server["roles"]) != "[]" ||
			!hasReadOnly || server["read_only"] != nil || !hasNopass || server["no_touch"] != (os.Getenv("FIXTURE_REDIS_NO_TOUCH") == "1") {
			t.Fatal("draft check summary has unexpected Redis fields")
		}
		redisNoLeak(t, r, markers...)
	}
	const testPath = "/api/targets/test"
	const targetsPath = "/api/targets"
	check(redisHTTPStatus(t, h.post(testPath, redisDraft("cache", "3", uri)), 200), "reader_full", "unknown", false)
	check(redisHTTPStatus(t, h.post(testPath, redisDraft("admin", "0", adminURI)), 200), "admin", "write_or_admin", true)
	if got := h.get(targetsPath).list; len(got) != 0 {
		t.Fatal("draft check saved a target")
	}
	redisHTTPStatus(t, h.post(targetsPath, redisDraft("cache", "0", uri)), 200)
	edit := redisDraft("cache", "3", "")
	edit["edit"] = true
	redisHTTPStatus(t, h.post(targetsPath, edit), 200)

	targets := redisHTTPStatus(t, h.get(targetsPath+"?alias=cache"), 200)
	redisNoLeak(t, targets, markers...)
	if len(targets.list) != 1 {
		t.Fatalf("target lookup returned %d entries", len(targets.list))
	}
	target := targets.list[0].(map[string]any)
	last, _ := target["last_check"].(map[string]any)
	if target["engine"] != "redis" || target["database"] != "3" || target["credential"] != "saved" ||
		target["credential_set"] != true || last["acl_assessment"] != "unknown" || last["identity"] != "reader_full" ||
		last["privileged"] != false || len(last["warnings"].([]any)) == 0 {
		t.Fatal("Redis target or last check was not saved")
	}
	redisHTTPStatus(t, h.post("/api/targets/disable", map[string]any{"alias": "cache", "disabled": true}), 200)
	h.run("doctor", "cache").wantErr("TARGET_DISABLED")
	redisHTTPStatus(t, h.post("/api/targets/disable", map[string]any{"alias": "cache", "disabled": false}), 200)
	run := func(args []string, stdin string) httpResult {
		return redisHTTPStatus(t, h.post("/api/run", map[string]any{"args": args, "stdin": stdin}), 200)
	}
	r := run([]string{"read", "cache", "--file", "-"}, `{"key":"fixture:db","type":"string"}`)
	if r.body["ok"] != true || mustJSON(r.body["rows"]) != `[{"offset":0,"value":"three"}]` {
		t.Fatal("local /api/run did not read the saved database")
	}
	h.addTarget("binary", "redis", "0", "BB_BINARY_REDIS")
	r = redisHTTPStatus(t, h.post("/api/run", map[string]any{
		"args":  []string{"read", "binary", "--file", "-"},
		"stdin": `{"key":{"base64":"/wA="},"type":"string"}`,
		"env":   map[string]string{"BB_BINARY_REDIS": uri},
	}), 200)
	if r.body["ok"] != true {
		t.Fatal("local /api/run did not read the binary key")
	}
	path := writeFile(t, h.dir, "wrongtype-request.json", `{"key":"fixture:db","type":"list"}`)
	r = run([]string{"read", "cache", "--file", path}, "")
	if errOf(r.body)["code"] != "DATABASE_ERROR" || mustJSON(errOf(r.body)["detail"]) != `{"message":"The key has a different type than the requested read."}` {
		t.Fatal("local wrong-type reply is missing fixed caller detail")
	}
	redisNoLeak(t, r, markers...)
	hist := redisHTTPStatus(t, h.get("/api/history?target=cache&command=read"), 200)
	redisNoLeak(t, hist, append(markers, "different type")...)
	if rows, _ := hist.body["rows"].([]any); len(rows) != 2 || rows[0].(map[string]any)["database"] != "3" || rows[1].(map[string]any)["database"] != "3" {
		t.Fatal("history did not record both Redis reads and their indexes")
	}
	redisNoLeak(t, h.get("/api/history?target=binary&command=read"), markers...)

	copyURI := redisHTTPStatus(t, h.post("/api/targets/uri", map[string]any{"alias": "cache"}), 200)
	if len(copyURI.body) != 2 || copyURI.body["alias"] != "cache" || copyURI.body["uri"] != uri {
		t.Fatal("Copy URI changed the saved URI")
	}
	export := redisHTTPStatus(t, h.post("/api/export", map[string]any{}), 200)
	file := export.body["file"].(map[string]any)
	if num(file["db_work_export"]) != 1 {
		t.Fatal("Redis export has unexpected version")
	}
	var entry map[string]any
	for _, v := range file["targets"].([]any) {
		if row := v.(map[string]any); row["alias"] == "cache" {
			entry = row
			break
		}
	}
	if entry["engine"] != "redis" || entry["uri"] != uri || entry["database"] != "3" {
		t.Fatal("Redis export did not preserve URI and database")
	}
	entry["alias"] = "imported"
	imported := map[string]any{"file": redisExport(entry)}
	preview := redisHTTPStatus(t, h.post("/api/import/preview", imported), 200)
	redisNoLeak(t, preview, markers...)
	if len(preview.list) != 1 || preview.list[0].(map[string]any)["kind"] != "new" {
		t.Fatal("Redis import preview did not recognize the export")
	}
	result := redisHTTPStatus(t, h.post("/api/import", imported), 200)
	redisNoLeak(t, result, markers...)
	results, _ := result.body["results"].([]any)
	if len(results) != 1 || results[0].(map[string]any)["result"] != "imported" {
		t.Fatal("Redis export did not import")
	}
	redisCount(h.run("count", "imported"), 1, "keys")

	html := redisHTTPStatus(t, h.get("/"), 200).text
	js := redisHTTPStatus(t, h.get("/app.js"), 200).text
	for _, s := range []string{`data-v="redis"`, `<option>redis</option>`, `<option>read</option>`} {
		if !strings.Contains(html, s) {
			t.Errorf("dashboard HTML missing %s", s)
		}
	}
	for _, s := range []string{"redis: { name: 'Redis', color: '#FF4438', path:", "ACL check", "Eviction metadata protection"} {
		if !strings.Contains(js, s) {
			t.Errorf("dashboard script missing %s", s)
		}
	}
}

func TestRedisServiceRemote(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	addr := interfaceAddress("docker0")
	if addr == "" {
		if os.Getenv("DB_WORK_REQUIRE_REDIS") == "1" {
			t.Fatal("docker0 IPv4 bridge required for the Redis remote listener test")
		}
		t.Skip("docker0 is not running")
	}
	uri := os.Getenv("FIXTURE_REDIS_FULL_URI")
	h := newHome(t, withEnv("BB_REDIS="+uri))
	h.run("remote", "on", "--address", addr).mustOK()
	redisHTTPStatus(t, h.post("/api/targets", redisDraft("cache", "3", uri)), 200)
	base := "http://" + addr + ":" + strconv.Itoa(h.port)
	post := func(path string, body any, status int) httpResult {
		t.Helper()
		return redisHTTPStatus(t, httpTo(t, "POST", base+path, "", "application/json", mustJSON(body)), status)
	}
	info := redisHTTPStatus(t, httpTo(t, "GET", base+"/api/info", "", "", ""), 200)
	if info.body["viewer"] != "remote" {
		t.Fatal("request did not reach the remote listener")
	}
	getKeys := httpTo(t, "GET", base+"/api/keys", "", "", "")
	redisHTTPStatus(t, getKeys, 403)
	for _, path := range []string{"/api/targets/uri", "/api/export"} {
		post(path, map[string]any{"alias": "cache"}, 403)
	}
	for _, body := range []map[string]any{
		{"args": []string{"read", "cache", "--file", "-"}},
		{"args": []string{"inspect", "cache", "fixture:db"}},
		{"args": []string{"list", "cache"}},
		{"args": []string{"count", "cache"}},
		{"args": []string{"doctor", "--help"}},
		{"args": []string{"doctor", "cache", "--json"}},
		{"args": []string{"doctor", "cache"}, "stdin": ""},
		{"args": []string{"doctor", "cache"}, "env": map[string]any{}},
	} {
		r := post("/api/run", body, 403)
		if errOf(r.body)["message"] != "Only connection tests are available from other computers." {
			t.Fatalf("remote run gave an unexpected policy message: %s", r.text)
		}
	}
	r := post("/api/run", map[string]any{"args": []string{"doctor", "cache"}}, 200)
	if r.body["ok"] != true || r.body["rows"].([]any)[0].(map[string]any)["database"] != "3" {
		t.Fatal("remote exact doctor failed")
	}
	redisNoLeak(t, r, uri, fmt.Sprintf("%x", sha256.Sum256([]byte("fixture"))))
	draft := redisDraft("cache", "3", "")
	draft["env"] = map[string]string{"BB_REDIS": "redis://127.0.0.1:1"}
	configured := redisDraft("configured", "3", "")
	configured["uri_env"] = "BB_REDIS"
	redisHTTPStatus(t, h.post("/api/targets", configured), 200)
	draft["alias"] = "configured"
	if post("/api/targets/test", draft, 200).body["ok"] != true {
		t.Fatal("remote draft did not use the configured service credential")
	}

	for _, path := range []string{"/api/targets", "/api/targets/test"} {
		post(path, configured, 403)
		r = post(path, redisDraft("wrong-engine", "0", deadPG), 400)
		if errOf(r.body)["message"] != "URI must match the selected engine." {
			t.Fatal("engine mismatch returned an unexpected policy message")
		}
	}
	const policy = "This Redis URI is not allowed from another computer."
	for _, engine := range []string{"redis", "postgres"} {
		bad := redisDraft("disallowed", "0", uri+"?redis-policy-marker=secret-marker")
		bad["engine"] = engine
		for _, path := range []string{"/api/targets", "/api/targets/test"} {
			r = post(path, bad, 403)
			redisNoLeak(t, r, uri, "redis-policy-marker", "secret-marker")
			if errOf(r.body)["code"] != "FORBIDDEN" || errOf(r.body)["message"] != policy {
				t.Fatalf("remote %s did not use the fixed Redis URI policy", path)
			}
		}
		file := map[string]any{"file": redisExport(bad)}
		preview := post("/api/import/preview", file, 200)
		redisNoLeak(t, preview, uri, "redis-policy-marker", "secret-marker")
		if len(preview.list) != 1 || preview.list[0].(map[string]any)["kind"] != "invalid" ||
			mustJSON(preview.list[0].(map[string]any)["changes"]) != mustJSON([]string{policy}) {
			t.Fatal("remote preview did not use the fixed Redis URI policy")
		}
		applied := post("/api/import", file, 200)
		redisNoLeak(t, applied, uri, "redis-policy-marker", "secret-marker")
		results, _ := applied.body["results"].([]any)
		if len(results) != 1 || results[0].(map[string]any)["result"] != "failed" || results[0].(map[string]any)["message"] != policy {
			t.Fatal("remote import did not use the fixed Redis URI policy")
		}
	}
	post("/api/targets", redisDraft("remote-added", "3", uri), 200)
	remoteDraft := redisDraft("cache", "3", uri)
	remoteDraft["env"] = map[string]string{"DB_WORK_DRAFT_URI": "redis://127.0.0.1:1"}
	if post("/api/targets/test", remoteDraft, 200).body["ok"] != true {
		t.Fatal("remote draft sent an environment override to the service")
	}
	r = post("/api/import/preview", map[string]any{"file": redisExport(redisDraft("cache", "3", uri))}, 200)
	redisNoLeak(t, r, uri)
	if len(r.list) != 1 || mustJSON(r.list[0].(map[string]any)["changes"]) != `["URI not compared from another computer"]` {
		t.Fatal("remote preview compared a stored credential")
	}
	rename := redisDraft("shop:local:cache", "", "")
	rename["edit"], rename["rename_from"] = true, "remote-added"
	rename["uri_env"] = "BB_REDIS"
	redisNoLeak(t, post("/api/targets", rename, 403), uri)
	delete(rename, "uri_env")
	redisNoLeak(t, post("/api/targets", rename, 200), uri)
	post("/api/targets/uri", map[string]any{"alias": "shop:local:cache"}, 403)
	h.run("remote", "off").mustOK()
}

func TestRedisServiceOptionalDatabase(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	uri := os.Getenv("FIXTURE_REDIS_FULL_URI")
	h := newHome(t, withEnv("BB_REDIS_PATH="+uri+"/3"))
	h.run("status").mustOK()
	for _, alias := range []string{"saved", "env"} {
		draft := redisDraft(alias, "", uri+"/3")
		if alias == "env" {
			delete(draft, "uri")
			draft["uri_env"] = "BB_REDIS_PATH"
		}
		redisHTTPStatus(t, h.post("/api/targets", draft), 200)
		edit := redisDraft(alias, "", "")
		edit["edit"] = true
		edit["environment"] = "beta"
		redisHTTPStatus(t, h.post("/api/targets", edit), 200)
		target := redisHTTPStatus(t, h.get("/api/targets?alias="+alias), 200).list[0].(map[string]any)
		check := target["last_check"].(map[string]any)
		if target["database"] != "3" || target["environment"] != "beta" || len(check["databases"].([]any)) != 2 {
			t.Fatalf("%s connection did not retain its index and keyspace check", alias)
		}
		redisCount(h.run("count", alias), 1, "keys")
		r := h.runWith(runOpts{stdin: `{"key":"fixture:db","type":"string"}`}, "read", alias, "--file", "-", "--db", "0")
		redisRows(r, `[{"offset":0,"value":"zero"}]`)
		hist := redisHTTPStatus(t, h.get("/api/history?target="+alias+"&command=read"), 200)
		if rows := hist.body["rows"].([]any); len(rows) != 1 || rows[0].(map[string]any)["database"] != "0" {
			t.Fatal("history did not retain the per-call database index")
		}
	}
}

func TestRedisServiceCredentialEditDatabase(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	uri := os.Getenv("FIXTURE_REDIS_FULL_URI")
	h := newHome(t, withEnv("BB_REDIS_EDIT="+uri))
	h.run("status").mustOK()
	redisHTTPStatus(t, h.post("/api/targets", redisDraft("cache", "3", uri)), 200)
	target := redisHTTPStatus(t, h.get("/api/targets?alias=cache"), 200).list[0].(map[string]any)
	if target["configured_database"] != "3" || target["database"] != "3" {
		t.Fatal("edit form did not receive the retained explicit database index")
	}
	for _, tc := range []struct {
		uri, env, index string
	}{
		{uri, "", "3"},
		{"", "BB_REDIS_EDIT", "3"},
		{"", "", "3"},
		{uri + "/0", "", "0"},
		{uri, "", "0"},
	} {
		edit := redisDraft("cache", "", tc.uri)
		edit["edit"] = true
		if tc.env != "" {
			edit["uri_env"] = tc.env
		}
		draft := redisHTTPStatus(t, h.post("/api/targets/test", edit), 200)
		if target, _ := draft.body["target"].(map[string]any); draft.body["ok"] != true || target["database"] != tc.index {
			t.Fatalf("draft check did not use database %s", tc.index)
		}
		redisHTTPStatus(t, h.post("/api/targets", edit), 200)
		r := h.run("count", "cache").mustOK()
		if r.env["target"].(map[string]any)["database"] != tc.index {
			t.Fatalf("saved target did not use database %s", tc.index)
		}
	}
}

func TestDashboardRename(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	uri := os.Getenv("FIXTURE_REDIS_FULL_URI")
	h := newHome(t)
	const fileConnection = `{"version":1,"connections":{"file":{"engine":"redis","uri_env":"BB_REDIS_FILE"}},"targets":{"file:local:cache":{"connection":"file","environment":"local","shared_with":[]}`
	writeFile(t, h.dir, "config.json", fileConnection+`,"all:beta:cache":{"connection":"file","environment":"beta","shared_with":["ops"],"notes":"Cache runbook"}}}`)
	h.run("status").mustOK()
	const path = "/api/targets"
	const oldAlias = "all:beta:cache"
	const newAlias = "shop:beta:cache"
	const otherAlias = "other:local:cache"
	const fileAlias = "file:local:cache"

	add := redisDraft(oldAlias, "3", uri)
	add["environment"], add["edit"] = "beta", true
	redisHTTPStatus(t, h.post(path, add), 200)
	redisHTTPStatus(t, h.post(path, redisDraft(otherAlias, "0", uri)), 200)
	redisHTTPStatus(t, h.post(path+"/disable", map[string]any{"alias": oldAlias, "disabled": true}), 200)
	view := func(alias string) httpResult {
		t.Helper()
		return redisHTTPStatus(t, h.get(path+"?alias="+alias), 200)
	}
	rename := func(from, to, newURI string, status int) httpResult {
		t.Helper()
		body := redisDraft(to, "", newURI)
		delete(body, "environment")
		if newURI == "" {
			delete(body, "engine")
		}
		body["edit"], body["rename_from"] = true, from
		r := redisHTTPStatus(t, h.post(path, body), status)
		redisNoLeak(t, r, uri, "bad-rename-password", ":fixture@")
		return r
	}
	const flagAlias = "-x"
	const flagError = "Target alias cannot start with a hyphen."
	if r := redisHTTPStatus(t, h.post(path, redisDraft(flagAlias, "0", uri)), 400); errOf(r.body)["message"] != flagError {
		t.Fatal("add did not reject a flag-like alias")
	}
	if r := rename(oldAlias, flagAlias, "", 400); errOf(r.body)["message"] != flagError {
		t.Fatal("rename did not reject a flag-like alias")
	}
	before := view(oldAlias)
	if len(before.list) != 1 {
		t.Fatal("source target missing")
	}
	old := before.list[0].(map[string]any)
	if old["last_check"] == nil {
		t.Fatal("source check missing")
	}
	historyBefore := redisHTTPStatus(t, h.get("/api/history?target="+oldAlias), 200)
	if len(historyBefore.body["rows"].([]any)) == 0 {
		t.Fatal("source history missing")
	}
	otherBefore, fileBefore := view(otherAlias), view(fileAlias)
	for _, alias := range []string{otherAlias, fileAlias} {
		if r := rename(oldAlias, alias, "", 400); errOf(r.body)["code"] != "INVALID_INPUT" {
			t.Fatal("rename to a taken alias did not report invalid input")
		}
	}
	if r := rename(fileAlias, newAlias, "", 400); errOf(r.body)["message"] != "Rename this connection in config.json." {
		t.Fatal("rename of a file target did not explain where to change it")
	}
	badURI := strings.Replace(uri, ":fixture@", ":bad-rename-password@", 1) + "/0"
	if r := rename(oldAlias, newAlias, badURI, 400); errOf(r.body)["code"] == nil {
		t.Fatal("failed credential check did not report an error")
	}
	if view(oldAlias).text != before.text || view(otherAlias).text != otherBefore.text ||
		view(fileAlias).text != fileBefore.text || len(view(newAlias).list) != 0 {
		t.Fatal("a failed rename changed target state")
	}

	r := rename(oldAlias, newAlias, "", 200)
	if r.text != `{"alias":"shop:beta:cache","database":"3","environment":"beta","engine":"redis"}` {
		t.Fatalf("unexpected save response fields: %v", r.body)
	}
	moved := view(newAlias)
	if len(moved.list) != 1 {
		t.Fatal("rename did not move the target")
	}
	remaining := view(oldAlias)
	if len(remaining.list) != 1 {
		t.Fatal("rename removed the underlying file target")
	}
	fileTarget := remaining.list[0].(map[string]any)
	if fileTarget["source"] != "config.json" || fileTarget["disabled"] != true || fileTarget["last_check"] != nil {
		t.Fatal("the underlying file target did not keep its disabled flag after rename")
	}
	old["alias"], old["project"] = newAlias, "shop"
	if mustJSON(moved.list[0]) != mustJSON(old) {
		t.Fatal("rename changed connection details or lost its disabled flag or check")
	}
	redisHTTPStatus(t, h.post(path+"/disable", map[string]any{"alias": newAlias, "disabled": false}), 200)
	h.run("count", newAlias).mustOK()
	found := false
	for _, value := range h.run("targets").mustOK().env["rows"].([]any) {
		row := value.(map[string]any)
		if row["alias"] == newAlias {
			found = true
			if row["notes"] != "Cache runbook" || mustJSON(row["shared_with"]) != `["ops"]` {
				t.Fatal("rename lost the saved notes or shared_with")
			}
		}
	}
	if !found {
		t.Fatal("renamed target is missing from the CLI")
	}

	changed := "shop:beta:renamed-again"
	newURI := os.Getenv("FIXTURE_REDIS_ADMIN_URI") + "/0"
	r = rename(newAlias, changed, newURI, 200)
	redisNoLeak(t, r, newURI)
	if r.body["database"] != "0" {
		t.Fatal("new URI index was not used by the rename")
	}
	checked := view(changed).list[0].(map[string]any)["last_check"].(map[string]any)
	if checked["outcome"] != "ok" || checked["identity"] != "admin" {
		t.Fatal("the last check did not use the new credentials")
	}
	saved := redisHTTPStatus(t, h.post(path+"/uri", map[string]any{"alias": changed}), 200)
	if saved.body["uri"] != newURI {
		t.Fatal("rename did not save the new credential")
	}
	if r := h.get("/api/history?target=" + oldAlias); r.text != historyBefore.text {
		t.Fatal("rename changed past activity for the old alias")
	}
}

func TestRedisTargetsSendsIndexMetadata(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	request := make(chan map[string]any, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			fmt.Fprintf(w, `{"app":"db-work","version":%q,"instance":"%x"}`, binVer, sha256.Sum256([]byte(dir)))
		case "/api/keys":
			fmt.Fprint(w, `["BB_VALID","BB_PATHLESS","BB_EMPTY","BB_INVALID","BB_UNSET"]`)
		case "/api/run":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			request <- body
			fmt.Fprint(w, `{"ok":true}`)
		default:
			http.NotFound(w, r)
		}
	})
	s := &httptest.Server{Listener: listenTestPort(t), Config: &http.Server{Handler: handler}}
	s.Start()
	defer s.Close()
	port, err := strconv.Atoi(strings.TrimPrefix(s.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatal(err)
	}
	h := &home{t: t, dir: dir, port: port, bin: binPath}
	h.runWith(runOpts{env: []string{
		"BB_VALID=rediss://private-user:private-pass@private-host/7",
		"BB_PATHLESS=redis://private-host", "BB_EMPTY=", "BB_INVALID=private-invalid",
	}}, "targets").mustOK()
	select {
	case body := <-request:
		const want = `{"args":["targets","--json"],"env":{},"redis_indexes":{"BB_EMPTY":null,"BB_INVALID":"invalid","BB_PATHLESS":"","BB_VALID":"7"}}`
		if mustJSON(body) != want {
			t.Fatal("targets sent more than the allowed index metadata")
		}
	default:
		t.Fatal("targets never reached /api/run")
	}
}

func TestRedisActivityDatabase(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	h := redisHome(t, "FULL_URI", "3")
	h.run("count", "cache").mustOK()
	stats := redisHTTPStatus(t, h.get("/api/stats?target=cache&command=count"), 200)
	rows := stats.body["recent"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["database"] != "3" {
		t.Fatal("Activity did not include the Redis database index")
	}
}

func TestRedisTargetsConfigErrorHistory(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	writeFile(t, h.dir, "config.json", `{"version":1,"connections":{"mongo":{"engine":"mongo","uri_env":"BB_MONGO"}},"targets":{"bad":{"connection":"mongo"}}}`)
	r := h.run("targets")
	r.wantErr("CONFIG_ERROR")
	if !strings.Contains(r.rawField("next"), "Run db-work guide or the command with --help.") {
		t.Fatalf("targets omitted the configuration help hint: %s", r.rawField("next"))
	}
	history := redisHTTPStatus(t, h.get("/api/history?command=targets"), 200)
	rows := history.body["rows"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["outcome"] != "CONFIG_ERROR" {
		t.Fatal("targets config error did not reach history")
	}
}

func TestRedisTargetsUnresolvedAndConflictingDatabase(t *testing.T) {
	t.Parallel()
	const uri = "rediss://private-user:private-pass@private-host/4"
	h := newHome(t, withEnv("BB_REDIS_CONFLICT="+uri))
	writeFile(t, h.dir, "config.json", `{"version":1,"connections":{"conflict":{"engine":"redis","uri_env":"BB_REDIS_CONFLICT"},"missing":{"engine":"redis","uri_env":"BB_REDIS_MISSING"}},"targets":{"conflict":{"connection":"conflict","database":"3","environment":"local","shared_with":[]},"missing":{"connection":"missing","environment":"local","shared_with":[]}}}`)
	h.run("status").mustOK()
	const message = "Redis target database index 3 differs from private URI index 4."
	targets := redisHTTPStatus(t, h.get("/api/targets"), 200)
	cli := h.run("targets").mustOK()
	for _, rows := range [][]any{targets.list, cli.rows()} {
		if len(rows) != 2 {
			t.Fatal("expected both Redis rows")
		}
		for _, value := range rows {
			row := value.(map[string]any)
			if index, ok := row["database"]; !ok || index != nil {
				t.Fatal("unresolved Redis index must be null")
			}
		}
	}
	if conflict := targets.list[0].(map[string]any); conflict["problem"] != message || conflict["credential_set"] != true {
		t.Fatal("dashboard did not report the configured index conflict")
	}
	if cli.rawField("warnings") != `["conflict: `+message+`"]` {
		t.Fatalf("CLI did not report the index conflict: %s", cli.rawField("warnings"))
	}
	redisNoLeak(t, targets, "private-user", "private-pass")
	if strings.Contains(cli.stdout, "private-") {
		t.Fatal("targets leaked part of the private URI")
	}
}

func TestRedisTargetsMalformedURI(t *testing.T) {
	t.Parallel()
	const uri = "rediss://hidden-user:hidden-pass@hidden-host/03"
	h := newHome(t, withEnv("BB_REDIS_BAD="+uri))
	writeFile(t, h.dir, "config.json", `{"version":1,"connections":{"redis":{"engine":"redis","uri_env":"BB_REDIS_BAD"},"mongo":{"engine":"mongo","uri_env":"BB_MONGO"}},"targets":{"bad":{"connection":"redis","database":"3","environment":"local","shared_with":[]},"mongo":{"connection":"mongo","database":"fixture","environment":"local","shared_with":[]}}}`)
	h.run("status").mustOK()
	const problem = "Invalid private Redis connection URI."
	cli := h.run("targets").mustOK()
	dashboard := redisHTTPStatus(t, h.get("/api/targets"), 200)
	for _, rows := range [][]any{cli.rows(), dashboard.list} {
		if len(rows) != 2 {
			t.Fatal("malformed Redis target hid a target")
		}
		bad := rows[0].(map[string]any)
		mongo := rows[1].(map[string]any)
		if db, ok := bad["database"]; bad["alias"] != "bad" || !ok || db != nil || mongo["alias"] != "mongo" || mongo["database"] != "fixture" {
			t.Fatal("listing did not preserve the valid target and null the malformed target index")
		}
	}
	bad := dashboard.list[0].(map[string]any)
	if bad["problem"] != problem || bad["configured_database"] != "3" {
		t.Fatal("dashboard did not expose the safe problem and separate configured index")
	}
	if cli.rawField("warnings") != `["bad: `+problem+`"]` || strings.Contains(cli.stdout, "hidden-") {
		t.Fatal("CLI did not report a sanitized warning for the malformed alias")
	}
	redisNoLeak(t, dashboard, "hidden-user", "hidden-pass", "hidden-host")
}

func redisFrame(args ...string) string {
	var frame strings.Builder
	fmt.Fprintf(&frame, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&frame, "$%d\r\n%s\r\n", len(arg), arg)
	}
	return frame.String()
}

type redisExchange struct {
	request, reply string
}

const closeAfterReply = true

func scriptedRedisHome(t *testing.T, exchanges []redisExchange, disconnect ...bool) *home {
	t.Helper()
	return scriptedRedisHomeWithInfo(t, "-NOPERM denied\r\n", exchanges, disconnect...)
}

func scriptedRedisHomeWithInfo(t *testing.T, info string, exchanges []redisExchange, disconnect ...bool) *home {
	t.Helper()
	listener := listenTestPort(t)
	t.Cleanup(func() { listener.Close() })
	if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	exchanges = append([]redisExchange{
		{redisFrame("INFO", "SERVER"), info},
		{redisFrame("CLIENT", "NO-TOUCH", "ON"), "+OK\r\n"},
	}, exchanges...)
	done := make(chan error, 1)
	go func() {
		done <- func() error {
			conn, err := listener.Accept()
			if err != nil {
				return err
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				return err
			}
			for i, x := range exchanges {
				got := make([]byte, len(x.request))
				if _, err := io.ReadFull(conn, got); err != nil {
					return fmt.Errorf("read exchange %d: %w", i, err)
				}
				if string(got) != x.request {
					return fmt.Errorf("unexpected commands at exchange %d", i)
				}
				if _, err := io.WriteString(conn, x.reply); err != nil {
					return err
				}
			}
			if len(disconnect) > 0 && disconnect[0] {
				return nil
			}
			var extra [1]byte
			if n, err := conn.Read(extra[:]); n != 0 || err != io.EOF {
				return fmt.Errorf("expected the connection to close after the last exchange, read %d bytes: %v", n, err)
			}
			return nil
		}()
	}()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	h := newHome(t, withEnv("BB_REDIS=redis://"+listener.Addr().String()))
	h.addTarget("cache", "redis", "0", "BB_REDIS")
	return h
}

func TestRedisListDetailsPipeline(t *testing.T) {
	if !isV3 {
		t.Skip("differs:13 Redis requires v3")
	}
	t.Parallel()
	omitted := strings.Repeat("x", 1<<20)
	h := scriptedRedisHome(t, []redisExchange{
		{redisFrame("SCAN", "0", "COUNT", "100"), "*2\r\n$1\r\n0\r\n" + redisFrame("expired", "empty", "list", omitted)},
		{
			redisFrame("TYPE", "expired") + redisFrame("PTTL", "expired") +
				redisFrame("TYPE", "empty") + redisFrame("PTTL", "empty") +
				redisFrame("TYPE", "list") + redisFrame("PTTL", "list"),
			"+string\r\n:-2\r\n+string\r\n:2\r\n+list\r\n:-1\r\n",
		},
		{redisFrame("STRLEN", "empty") + redisFrame("LLEN", "list"), ":0\r\n:3\r\n"},
		{redisFrame("PTTL", "empty"), ":-2\r\n"},
	})
	r := redisFile(h, "list", `{"details":true}`)
	redisRows(r, `[{"key":"expired","type":"none","ttl_ms":-2,"size":null,"unit":null},{"key":"empty","type":"none","ttl_ms":-2,"size":null,"unit":null},{"key":"list","type":"list","ttl_ms":-1,"size":3,"unit":"elements"}]`)
	redisPage(r, true, `{"cursor":"0","skip":3}`)

	t.Run("defer uncertain trailing key", func(t *testing.T) {
		first, second := strings.Repeat("x", 500000), strings.Repeat("y", 548053)
		info := "redis_version:7.0.8\r\nredis_mode:standalone\r\n"
		h := scriptedRedisHomeWithInfo(t, fmt.Sprintf("$%d\r\n%s\r\n", len(info), info), []redisExchange{
			{redisFrame("SCAN", "0", "COUNT", "100"), "*2\r\n$1\r\n0\r\n" + redisFrame(first, second)},
			{redisFrame("TYPE", first) + redisFrame("PTTL", first), "+string\r\n:-1\r\n"},
			{redisFrame("STRLEN", first), ":1\r\n"},
		})
		r := redisFile(h, "list", `{"details":true}`)
		redisRows(r, `[{"key":"`+first+`","type":"string","ttl_ms":-1,"size":1,"unit":"bytes"}]`)
		redisPage(r, true, `{"cursor":"0","skip":1}`)
	})
}

func TestRedisEmptyScanPageWarning(t *testing.T) {
	if !isV3 {
		t.Skip("differs:13 Redis requires v3")
	}
	t.Parallel()
	exchanges := make([]redisExchange, 50)
	for i := range exchanges {
		exchanges[i] = redisExchange{
			redisFrame("SCAN", strconv.Itoa(i), "MATCH", "absent:*", "COUNT", "100"),
			"*2\r\n" + redisFrame(strconv.Itoa(i + 1))[4:] + "*0\r\n",
		}
	}
	h := scriptedRedisHome(t, exchanges)
	r := redisFile(h, "list", `{"prefix":"absent:","details":true}`)
	redisRows(r, "[]")
	redisPage(r, true, `{"cursor":"50","skip":0}`)
	for _, warning := range r.warnings() {
		if strings.Contains(warning, "No matching keys") && strings.Contains(warning, "meta.next_position") && strings.Contains(warning, "your call budget") {
			return
		}
	}
	t.Fatalf("empty scan page warnings: %v", r.warnings())
}

func TestRedisListDetailsNearBudget(t *testing.T) {
	if !isV3 {
		t.Skip("differs:13 Redis requires v3")
	}
	t.Parallel()
	t.Run("plain key fits", func(t *testing.T) {
		key := strings.Repeat("x", 1047900)
		h := scriptedRedisHome(t, []redisExchange{
			{redisFrame("SCAN", "0", "COUNT", "100"), "*2\r\n$1\r\n0\r\n" + redisFrame(key)},
		})
		r := redisFile(h, "list", `{}`)
		redisRows(r, `[{"key":"`+key+`"}]`)
		redisPage(r, false, "null")
		if len(strings.TrimSuffix(r.stdout, "\n")) > 1<<20 {
			t.Fatalf("oversized envelope: %d bytes", len(r.stdout))
		}
	})

	key := strings.Repeat("x", 1047980)
	h := scriptedRedisHome(t, []redisExchange{
		{redisFrame("SCAN", "0", "COUNT", "100"), "*2\r\n$1\r\n0\r\n" + redisFrame(key)},
		{redisFrame("TYPE", key) + redisFrame("PTTL", key), "+string\r\n:-1\r\n"},
		{redisFrame("STRLEN", key), ":1\r\n"},
	})
	r := redisFile(h, "list", `{"details":true}`)
	redisPage(r, false, "null")
	want := `[{"key":"` + key + `","type":"string","ttl_ms":-1,"size":1,"unit":"bytes"}]`
	if r.rawField("rows") != want || len(strings.TrimSuffix(r.stdout, "\n")) > 1<<20 {
		t.Fatalf("got %d rows and %d envelope bytes", len(r.rows()), len(r.stdout))
	}

	for _, size := range []int{1 << 20, (1 << 20) + 1} {
		for _, details := range []bool{false, true} {
			t.Run(fmt.Sprintf("oversized/%d/details=%t", size, details), func(t *testing.T) {
				h := scriptedRedisHome(t, []redisExchange{
					{redisFrame("SCAN", "0", "COUNT", "100"), "*2\r\n$1\r\n0\r\n" + redisFrame(strings.Repeat("x", size))},
				})
				r := redisFile(h, "list", fmt.Sprintf(`{"details":%t}`, details))
				redisRows(r, "[]")
				redisPage(r, true, "null")
				if r.meta()["truncation_reason"] != "oversized_document" {
					t.Fatalf("unexpected truncation: %v", r.meta())
				}
			})
		}
	}

	t.Run("near metadata limit", func(t *testing.T) {
		h := scriptedRedisHome(t, []redisExchange{
			{redisFrame("SCAN", "0", "COUNT", "100"), "*2\r\n$1\r\n0\r\n" + redisFrame("x")},
			{redisFrame("TYPE", "x") + redisFrame("PTTL", "x"), "+string\r\n:-1\r\n"},
			{redisFrame("STRLEN", "x"), ":1\r\n"},
		})
		writeFile(t, h.dir, "config.json", `{"version":1,"connections":{"file":{"engine":"redis","uri_env":"BB_REDIS"}},"targets":{"big":{"connection":"file","database":"0","environment":"local","shared_with":["`+strings.Repeat("x", 1047848)+`"]}}}`)
		r := h.runWith(runOpts{stdin: `{"details":true}`}, "list", "big", "--file", "-")
		redisRows(r, `[{"key":"x","type":"string","ttl_ms":-1,"size":1,"unit":"bytes"}]`)
		redisPage(r, false, "null")
		if len(strings.TrimSuffix(r.stdout, "\n")) > 1<<20 {
			t.Fatalf("oversized envelope: %d bytes", len(r.stdout))
		}
	})
}

func TestRedisListDetailsDeniedBeforeDisconnect(t *testing.T) {
	if !isV3 {
		t.Skip("differs:13 Redis requires v3")
	}
	t.Parallel()
	h := scriptedRedisHome(t, []redisExchange{
		{redisFrame("SCAN", "0", "COUNT", "100"), "*2\r\n$1\r\n0\r\n" + redisFrame("key")},
		{redisFrame("TYPE", "key") + redisFrame("PTTL", "key"), "-NOPERM denied\r\n"},
	}, closeAfterReply)
	redisFile(h, "list", `{"details":true}`).wantErr("ACCESS_DENIED")
}
