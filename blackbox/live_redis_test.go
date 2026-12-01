//go:build blackbox

package blackbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func requireRedis(t *testing.T, tls bool) {
	t.Helper()
	if !isV3 {
		t.Skip("differs:13 Redis requires v3")
	}
	if tls && os.Getenv("REDIS_TLS") != "1" {
		t.Skip("requires REDIS_TLS=1")
	}
	keys := []string{"IMAGE", "NO_TOUCH", "URI", "FULL_URI", "LIMITED_URI", "ADMIN_URI", "DEFAULT_URI", "NARROW_URI", "PREFIX_URI", "CONTAINER"}
	if tls {
		keys = append(keys, "TLS_URI", "CA")
	}
	for _, key := range keys {
		if os.Getenv("FIXTURE_REDIS_"+key) != "" {
			continue
		}
		if os.Getenv("DB_WORK_REQUIRE_REDIS") == "1" {
			t.Fatalf("missing required Redis fixture FIXTURE_REDIS_%s", key)
		}
		t.Skip("needs scripts/fixtures.sh")
	}
}

func redisHome(t *testing.T, key, db string, extra ...string) *home {
	t.Helper()
	h := newHome(t, withEnv(append(extra, "BB_REDIS="+os.Getenv("FIXTURE_REDIS_"+key))...))
	h.addTarget("cache", "redis", db, "BB_REDIS")
	return h
}

func redisFile(h *home, command, request string, flags ...string) *result {
	h.t.Helper()
	return h.runWith(runOpts{stdin: request}, append([]string{command, "cache", "--file", "-"}, flags...)...)
}

func redisRows(r *result, want string) {
	r.t.Helper()
	r.mustOK()
	if got := r.rawField("rows"); got != want {
		r.t.Fatalf("rows = %.500s, want %.500s", got, want)
	}
}

func redisPage(r *result, more bool, position string) {
	r.t.Helper()
	r.mustOK()
	m := r.meta()
	if p, ok := m["page_no"]; !ok || p != nil || m["has_more"] != more || m["truncated"] != more {
		r.t.Fatalf("page metadata: %v", m)
	}
	if p, ok := m["next_position"]; !ok || mustJSON(p) != position {
		r.t.Fatalf("position = %v, want %s", p, position)
	}
	if len(strings.TrimSuffix(r.stdout, "\n")) > 1<<20 || num(r.env["count"]) != float64(len(r.rows())) ||
		num(m["serialized_row_bytes"]) != float64(len(r.rawField("rows"))) {
		r.t.Fatalf("page byte or row counts: %v", m)
	}
}

func redisCount(r *result, n int, unit string) {
	r.t.Helper()
	redisRows(r, "[]")
	m := r.meta()
	if num(r.env["count"]) != 0 || num(m["matched_count"]) != float64(n) || m["unit"] != unit || m["exact"] != true {
		r.t.Fatalf("count metadata: %v, want %d %s", m, n, unit)
	}
}

func TestRedisInspectCountAndErrors(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	h := redisHome(t, "URI", "0")
	for _, tc := range []struct {
		key, typ, unit string
		n              int
	}{
		{"fixture:text", "string", "bytes", 9},
		{"fixture:list", "list", "elements", 3},
		{"fixture:hash", "hash", "fields", 3},
		{"fixture:set", "set", "members", 4},
		{"fixture:zset", "zset", "members", 4},
		{"fixture:stream", "stream", "entries", 3},
		{"fixture:empty", "string", "bytes", 0},
	} {
		redisRows(h.run("inspect", "cache", tc.key), fmt.Sprintf(`[{"type":%q,"ttl_ms":-1,"size":%d,"unit":%q}]`, tc.typ, tc.n, tc.unit))
		redisCount(h.run("count", "cache", tc.key), tc.n, tc.unit)
	}
	ttl := num(h.run("inspect", "cache", "fixture:ttl").mustOK().row(0)["ttl_ms"])
	if ttl <= 0 || ttl > 86400000 {
		t.Fatalf("timed key TTL: %.0f", ttl)
	}
	for _, key := range []string{"fixture:missing", "fixture:expired"} {
		h.run("inspect", "cache", key).wantErr("OBJECT_NOT_FOUND", "Redis key was not found in the selected database.")
		h.run("count", "cache", key).wantErr("OBJECT_NOT_FOUND")
	}
	count := h.run("count", "cache")
	redisCount(count, 369, "keys")
	list := h.run("list", "cache").mustOK()
	const unknownMode = "Could not confirm a standalone server because this account may not run INFO. On a Redis Cluster node, key lists and counts cover that node only."
	if !slices.Equal(count.warnings(), []string{unknownMode}) || !slices.Equal(list.warnings(), []string{unknownMode}) {
		t.Fatal("plain reader list and bare count must warn about unconfirmed mode")
	}

	binary := writeFile(t, h.dir, "binary.json", `{"key":{"base64":"/wA="}}`)
	redisRows(h.run("inspect", "cache", "--file", binary), `[{"type":"string","ttl_ms":-1,"size":4,"unit":"bytes"}]`)
	redisCount(h.run("count", "cache", "--file", binary), 4, "bytes")
	wrong := redisFile(h, "read", `{"key":"fixture:text","type":"list"}`).wantErr("DATABASE_ERROR")
	if mustJSON(errOf(wrong.env)["detail"]) != `{"message":"The key has a different type than the requested read."}` {
		t.Fatalf("wrong type: %s", wrong.rawField("error"))
	}
	h.addTarget("no-select", "redis", "3", "BB_REDIS")
	h.run("doctor", "no-select").wantErr("ACCESS_DENIED")

	limited := redisHome(t, "LIMITED_URI", "0")
	redisRows(limited.run("inspect", "cache", "fixture:text"), `[{"type":"string","ttl_ms":-1,"size":9,"unit":"bytes"}]`)
	redisFile(limited, "read", `{"key":"fixture:text","type":"string"}`).wantErr("ACCESS_DENIED")
	badURI := strings.Replace(os.Getenv("FIXTURE_REDIS_URI"), ":fixture@", ":bad-auth-marker@", 1)
	h.addTarget("bad-auth", "redis", "0", "BB_BAD_REDIS")
	r := h.runWith(runOpts{env: []string{"BB_BAD_REDIS=" + badURI}}, "doctor", "bad-auth").wantErr("ACCESS_DENIED")
	if strings.Contains(r.stdout+r.stderr, "bad-auth-marker") {
		t.Fatal("authentication failure revealed the submitted credential")
	}

	full := redisHome(t, "FULL_URI", "3")
	full.addTarget("empty", "redis", "4", "BB_REDIS")
	full.addTarget("bad-db", "redis", "2147483647", "BB_REDIS")
	full.run("doctor", "bad-db").wantErr("DATABASE_UNAVAILABLE", "The configured Redis database index is unavailable.")
	redisCount(full.run("count", "cache"), 1, "keys")
	redisCount(full.run("count", "empty"), 0, "keys")
	redisRows(redisFile(full, "read", `{"key":"fixture:db","type":"string"}`), `[{"offset":0,"value":"three"}]`)
	redisRows(redisFile(h, "read", `{"key":"fixture:db","type":"string"}`), `[{"offset":0,"value":"zero"}]`)
	h.addTarget("conflict", "redis", "0", "BB_REDIS_PATH")
	h.runWith(runOpts{env: []string{"BB_REDIS_PATH=" + os.Getenv("FIXTURE_REDIS_URI") + "/3"}},
		"inspect", "conflict", "fixture:text").wantErr("CONFIG_ERROR", "Redis target database differs from the database index in its private URI.")
}

func TestRedisDoctor(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	h := newHome(t)
	const unknown = "Redis write permissions could not be determined. Check this account's ACL rules with the database owner."
	const touch = "Reads may update Redis eviction metadata because CLIENT NO-TOUCH is unavailable to this connection."
	const privileged = "Privileged account detected. Redis ACLs allow a write or administrative command. Use a dedicated read account."
	const defaultWarning = "The default Redis account accepts connections without a password. Use a dedicated account with a password."
	image := os.Getenv("FIXTURE_REDIS_IMAGE")
	product := "Redis"
	if strings.Contains(image, "valkey") {
		product = "Valkey"
	}
	for _, tc := range []struct {
		alias, env, assessment string
		identity, nopass       any
		warnings               []string
	}{
		{"plain", "URI", "unknown", nil, nil, []string{unknown}},
		{"full", "FULL_URI", "unknown", "reader_full", nil, []string{unknown}},
		{"admin", "ADMIN_URI", "write_or_admin", "admin", false, []string{privileged}},
		{"default", "DEFAULT_URI", "write_or_admin", "default", true, []string{defaultWarning, privileged}},
		{"passwordless", "DEFAULT_URI", "write_or_admin", "default", true, []string{defaultWarning, privileged}},
		{"narrow", "NARROW_URI", "limited_rules", "narrow", false, nil},
		{"prefix", "PREFIX_URI", "write_or_admin", "prefix", false, []string{privileged}},
	} {
		t.Run(tc.alias, func(t *testing.T) {
			h.addTarget(tc.alias, "redis", "0", "BB_TEST_"+strings.ToUpper(tc.alias))
			uri := os.Getenv("FIXTURE_REDIS_" + tc.env)
			if tc.alias == "passwordless" {
				uri = "redis://no-such-user@" + strings.TrimPrefix(uri, "redis://")
			}
			r := h.runWith(runOpts{env: []string{"BB_TEST_" + strings.ToUpper(tc.alias) + "=" + uri}}, "doctor", tc.alias).mustOK()
			row := r.row(0)
			if len(row) != 9 || row["database"] != "0" || row["identity"] != tc.identity || row["nopass"] != tc.nopass || row["acl_assessment"] != tc.assessment {
				t.Fatalf("doctor row: %v", row)
			}
			switch tc.alias {
			case "plain", "narrow", "prefix":
				if row["product"] != nil || row["version"] != nil || row["mode"] != nil || row["databases"] != nil {
					t.Fatalf("account lacks INFO: %v", row)
				}
			default:
				dbs, _ := row["databases"].([]any)
				if len(dbs) != 2 || dbs[0].(map[string]any)["index"] != "0" || num(dbs[0].(map[string]any)["keys"]) <= 0 ||
					mustJSON(dbs[1]) != `{"index":"3","keys":1}` {
					t.Fatalf("doctor database indexes: %v", dbs)
				}
				version, _ := row["version"].(string)
				if row["product"] != product || row["mode"] != "standalone" || strings.Count(version, ".") != 2 {
					t.Fatalf("server metadata for %s: %v", image, row)
				}
			}
			noTouch := (tc.env == "FULL_URI" || tc.env == "ADMIN_URI" || tc.env == "DEFAULT_URI") &&
				os.Getenv("FIXTURE_REDIS_NO_TOUCH") == "1"
			want := tc.warnings
			if !noTouch {
				want = append(want, touch)
			}
			if row["databases"] == nil {
				want = append(want, "The list of database indexes with keys is not available for this account.")
			}
			if row["no_touch"] != noTouch || !slices.Equal(r.warnings(), want) {
				t.Fatalf("no_touch = %v, warnings = %v", row["no_touch"], r.warnings())
			}
		})
	}
}

func TestRedisReads(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	h := redisHome(t, "URI", "0")
	for _, tc := range []struct {
		request, rows, position string
	}{
		{`{"key":"fixture:text","type":"string","length":2}`, `[{"offset":0,"value":{"base64":"QcM="}}]`, `{"offset":2}`},
		{`{"key":"fixture:text","type":"string","position":{"offset":2}}`, `[{"offset":2,"value":{"base64":"qfCfmIAwMQ=="}}]`, "null"},
		{`{"key":"fixture:text","type":"string","position":{"offset":9}}`, "[]", "null"},
		{`{"key":"fixture:empty","type":"string"}`, `[{"offset":0,"value":""}]`, "null"},
		{`{"key":{"base64":"/wA="},"type":"string"}`, `[{"offset":0,"value":{"base64":"MDEA/w=="}}]`, "null"},
		{`{"key":"fixture:nul\u0000key","type":"string"}`, `[{"offset":0,"value":"value\u0000with NUL"}]`, "null"},
		{`{"key":"fixture:list","type":"list"}`, `[{"index":0,"value":"01"},{"index":1,"value":"{\"n\":1}"},{"index":2,"value":{"base64":"/wA="}}]`, "null"},
		{`{"key":"fixture:list","type":"list","reverse":true,"pagesize":1}`, `[{"index":-1,"value":{"base64":"/wA="}}]`, `{"offset":1}`},
		{`{"key":"fixture:list","type":"list","reverse":true,"position":{"offset":1}}`, `[{"index":-2,"value":"{\"n\":1}"},{"index":-3,"value":"01"}]`, "null"},
		{`{"key":"fixture:zset","type":"zset"}`, `[{"rank":0,"member":"low","score":"-inf"},{"rank":1,"member":"0007","score":"1.25"},{"rank":2,"member":"0010","score":"1.25"},{"rank":3,"member":"high","score":"inf"}]`, "null"},
		{`{"key":"fixture:zset","type":"zset","reverse":true,"pagesize":2}`, `[{"rank":0,"member":"high","score":"inf"},{"rank":1,"member":"0010","score":"1.25"}]`, `{"offset":2}`},
		{`{"key":"fixture:zset","type":"zset","reverse":true,"position":{"offset":2}}`, `[{"rank":2,"member":"0007","score":"1.25"},{"rank":3,"member":"low","score":"-inf"}]`, "null"},
		{`{"key":"fixture:stream","type":"stream","pagesize":1}`, `[{"id":"1-0","fields":[{"field":"n","value":"01"},{"field":"n","value":{"base64":"/wA="}}]}]`, `{"after":"1-0"}`},
		{`{"key":"fixture:stream","type":"stream","position":{"after":"1-0"}}`, `[{"id":"2-0","fields":[{"field":"kind","value":"next"}]},{"id":"2-1","fields":[{"field":"n","value":"last"}]}]`, "null"},
		{`{"key":"fixture:stream","type":"stream","reverse":true,"pagesize":1}`, `[{"id":"2-1","fields":[{"field":"n","value":"last"}]}]`, `{"before":"2-1"}`},
		{`{"key":"fixture:stream","type":"stream","reverse":true,"position":{"before":"2-1"}}`, `[{"id":"2-0","fields":[{"field":"kind","value":"next"}]},{"id":"1-0","fields":[{"field":"n","value":"01"},{"field":"n","value":{"base64":"/wA="}}]}]`, "null"},
		{`{"key":"fixture:stream-edge","type":"stream","position":{"after":"1-18446744073709551615"}}`, `[{"id":"2-0","fields":[{"field":"n","value":"second"}]}]`, "null"},
		{`{"key":"fixture:stream-edge","type":"stream","reverse":true,"position":{"before":"2-0"}}`, `[{"id":"1-18446744073709551615","fields":[{"field":"n","value":"first"}]}]`, "null"},
	} {
		r := redisFile(h, "read", tc.request)
		redisRows(r, tc.rows)
		redisPage(r, tc.position != "null", tc.position)
	}
	redisRows(redisFile(h, "read", `{"key":"fixture:hash","type":"hash","fields":["match:*1","missing","match:*0","match:*1"]}`),
		`[{"field":"match:*1","value":{"base64":"/wA="}},{"field":"missing","value":null},{"field":"match:*0","value":"01"},{"field":"match:*1","value":{"base64":"/wA="}}]`)
}

func redisWalk(h *home, command string, request map[string]any, field string) map[string]any {
	h.t.Helper()
	found := map[string]any{}
	for page := 0; page < 100; page++ {
		r := redisFile(h, command, mustJSON(request)).mustOK()
		for i := range r.rows() {
			row := r.row(i)
			key := row[field].(string)
			if _, duplicate := found[key]; duplicate {
				h.t.Fatalf("repeated %s in unchanged scan: %q", field, key)
			}
			found[key] = row["value"]
		}
		pos := r.meta()["next_position"]
		redisPage(r, pos != nil, mustJSON(pos))
		if pos == nil {
			return found
		}
		if mustJSON(pos) == mustJSON(request["position"]) {
			h.t.Fatalf("scan position stopped advancing: %v", pos)
		}
		request["position"] = pos
	}
	h.t.Fatal("scan did not finish after 100 pages")
	return nil
}

func TestRedisScans(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	h := redisHome(t, "URI", "0")
	r := redisFile(h, "list", `{"prefix":"app:*?[x]\\","type":"string"}`)
	redisRows(r, `[{"key":"app:*?[x]\\hit"}]`)
	redisPage(r, false, "null")
	r = redisFile(h, "list", `{"prefix":{"base64":"/w=="}}`)
	redisRows(r, `[{"key":{"base64":"/wA="}}]`)
	redisPage(r, false, "null")
	for _, request := range []string{`{"prefix":"app:*?[x]\\","type":"hash"}`, `{"prefix":"does-not-exist:"}`} {
		r = redisFile(h, "list", request)
		redisRows(r, "[]")
		redisPage(r, false, "null")
	}
	keys := redisWalk(h, "list", map[string]any{"prefix": "walk:", "type": "string", "pagesize": 17}, "key")
	if len(keys) != 350 {
		t.Fatalf("walk yielded %d of 350 keys", len(keys))
	}
	for i := range 350 {
		key := fmt.Sprintf("walk:%03d", i)
		if _, ok := keys[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	hash := redisWalk(h, "read", map[string]any{"key": "fixture:hash", "type": "hash", "prefix": "match:*", "pagesize": 1}, "field")
	if mustJSON(hash) != `{"match:*0":"01","match:*1":{"base64":"/wA="}}` {
		t.Fatalf("hash scan: %v", hash)
	}
	set := redisWalk(h, "read", map[string]any{"key": "fixture:set", "type": "set", "prefix": "match:*", "pagesize": 1}, "member")
	if mustJSON(set) != `{"match:*0":null,"match:*1":null}` {
		t.Fatalf("set scan: %v", set)
	}
	set = redisWalk(h, "read", map[string]any{"key": "budget:set", "type": "set", "pagesize": 31}, "member")
	if len(set) != 150 {
		t.Fatalf("compact set yielded %d of 150 members", len(set))
	}
}

func TestRedisBudget(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	h := redisHome(t, "URI", "0")
	r := redisFile(h, "read", `{"key":"budget:list","type":"list","pagesize":5}`)
	redisPage(r, true, `{"offset":3}`)
	if len(r.rows()) != 3 || r.meta()["truncation_reason"] != "byte_budget" {
		t.Fatalf("list byte budget: %v", r.meta())
	}
	next := redisFile(h, "read", `{"key":"budget:list","type":"list","pagesize":5,"position":{"offset":3}}`)
	redisPage(next, false, "null")
	for i, page := range []*result{r, next} {
		start := i * 3
		for j := range page.rows() {
			idx := start + j
			row := page.row(j)
			if num(row["index"]) != float64(idx) || row["value"] != strings.Repeat(string(rune('a'+idx)), 307200) {
				t.Fatalf("list value at index %d changed across the cap", idx)
			}
		}
	}
	if len(next.rows()) != 2 {
		t.Fatalf("list continuation returned %d rows", len(next.rows()))
	}

	req := map[string]any{"key": "budget:hash", "type": "hash", "pagesize": 5}
	first := redisFile(h, "read", mustJSON(req)).mustOK()
	if len(first.rows()) == 0 || first.meta()["truncation_reason"] != "byte_budget" || first.meta()["next_position"] == nil {
		t.Fatalf("hash byte budget: %v", first.meta())
	}
	hash := redisWalk(h, "read", req, "field")
	if len(hash) != 5 {
		t.Fatalf("large compact hash yielded %d of 5 fields", len(hash))
	}
	for i := range 5 {
		if hash[fmt.Sprintf("f%d", i)] != strings.Repeat(string(rune('a'+i)), 307200) {
			t.Errorf("compact hash value %d changed across the cap", i)
		}
	}
	r = redisFile(h, "read", `{"key":"budget:hash","type":"hash","fields":["f4","f3","f2","f1","f0"]}`).mustOK()
	if len(r.rows()) != 3 || r.row(0)["field"] != "f4" || r.meta()["truncation_reason"] != "byte_budget" ||
		r.meta()["has_more"] != true || r.rawField("next") != `["Request fewer fields or use --max-text where supported."]` {
		t.Fatalf("HMGET byte budget: %v, next %s", r.meta(), r.rawField("next"))
	}
	if _, ok := r.meta()["next_position"]; ok {
		t.Fatal("HMGET must not return a continuation")
	}

	const large = `{"key":"budget:oversized","type":"list"}`
	r = redisFile(h, "read", large)
	redisRows(r, "[]")
	redisPage(r, true, "null")
	if r.meta()["truncation_reason"] != "oversized_document" {
		t.Fatalf("oversized first row: %v", r.meta())
	}
	r = redisFile(h, "read", large, "--max-text", "100")
	redisRows(r, `[{"index":0,"value":{"db_work_shortened":{"prefix":"`+strings.Repeat("y", 100)+`","length":1100000}}},{"index":1,"value":{"db_work_shortened":{"type":"binary","length":200}}}]`)
	redisPage(r, false, "null")
	if num(r.meta()["shortened_values"]) != 2 {
		t.Fatalf("shortening: %v", r.meta())
	}

	redisFile(h, "read", `{"key":"budget:wire","type":"hash","fields":["large"]}`, "--max-text", "100").
		wantErr("DATABASE_ERROR", "Redis reply exceeds a read limit. Request fewer elements, a shorter range or a narrower prefix.")
}

func TestRedisTLS(t *testing.T) {
	requireRedis(t, true)
	t.Parallel()
	trusted := redisHome(t, "TLS_URI", "3", "SSL_CERT_FILE="+os.Getenv("FIXTURE_REDIS_CA"))
	redisRows(redisFile(trusted, "read", `{"key":"fixture:db","type":"string"}`), `[{"offset":0,"value":"tls"}]`)

	untrusted := redisHome(t, "TLS_URI", "3", "SSL_CERT_FILE=")
	untrusted.run("doctor", "cache").wantErr("CONNECTION_CONFIG", "Cannot verify or establish Redis TLS. Check the host and trusted certificates.")
	untrusted.addTarget("plaintext", "redis", "3", "BB_PLAIN_TLS")
	r := untrusted.runWith(runOpts{env: []string{"BB_PLAIN_TLS=" + strings.Replace(os.Getenv("FIXTURE_REDIS_TLS_URI"), "rediss://", "redis://", 1)}}, "doctor", "plaintext")
	if r.ok() || !slices.Contains([]string{"CONNECTION_FAILED", "TIMEOUT"}, r.errCode()) {
		t.Fatalf("plaintext on TLS-only port: %s", r.stdout)
	}
}

func TestRedisDatabaseSelection(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	uri := os.Getenv("FIXTURE_REDIS_FULL_URI")
	h := newHome(t, withEnv("BB_PATH="+uri+"/3", "BB_DEFAULT="+uri, "BB_PLAIN="+os.Getenv("FIXTURE_REDIS_URI")))
	config := `{"version":1,"connections":{
		"path":{"engine":"redis","uri_env":"BB_PATH"},
		"default":{"engine":"redis","uri_env":"BB_DEFAULT"},
		"plain":{"engine":"redis","uri_env":"BB_PLAIN"},
		"mongo":{"engine":"mongo","uri_env":"BB_UNUSED"},
		"pg":{"engine":"postgres","uri_env":"BB_UNUSED"}
	},"targets":{
		"cache":{"connection":"path","environment":"local","shared_with":[]},
		"default":{"connection":"default","environment":"local","shared_with":[]},
		"plain":{"connection":"plain","environment":"local","shared_with":[]},
		"mongo":{"connection":"mongo","database":"fixture","environment":"local","shared_with":[]},
		"pg":{"connection":"pg","database":"fixture","environment":"local","shared_with":[]}
	}}`
	writeFile(t, h.dir, "config.json", config)
	h.run("status").mustOK()
	targets := h.runWith(runOpts{env: []string{"BB_DEFAULT=" + uri + "/4"}}, "targets").mustOK()
	indexes := map[string]any{}
	for _, row := range targets.rows() {
		target := row.(map[string]any)
		indexes[target["alias"].(string)] = target["database"]
	}
	if indexes["cache"] != "3" || indexes["default"] != "4" || strings.Contains(targets.stdout, uri) {
		t.Fatalf("targets indexes = %v", indexes)
	}
	redisCount(h.run("count", "cache"), 1, "keys")
	if r := h.run("count", "default").mustOK(); r.env["target"].(map[string]any)["database"] != "0" {
		t.Fatal("URI without a path did not use index 0")
	}
	redisCount(h.run("count", "default", "--db", "3"), 1, "keys")
	r3 := h.runWith(runOpts{stdin: `{"key":"fixture:db","type":"string","length":2}`}, "read", "default", "--file", "-", "--db", "3")
	redisRows(r3, `[{"offset":0,"value":"th"}]`)
	if r3.env["target"].(map[string]any)["database"] != "3" || !strings.Contains(r3.rawField("next"), "--db 3") {
		t.Fatalf("wrong database or continuation hint: %s", r3.stdout)
	}
	redisRows(h.run("inspect", "cache", "fixture:db", "--db", "0"), `[{"type":"string","ttl_ms":-1,"size":4,"unit":"bytes"}]`)
	h.run("list", "cache", "--db", "0").mustOK()
	r := redisFile(h, "read", `{"key":"fixture:db","type":"string","length":2}`, "--db", "0")
	redisRows(r, `[{"offset":0,"value":"ze"}]`)
	if r.env["target"].(map[string]any)["database"] != "0" || !strings.Contains(r.rawField("next"), "--db 0") {
		t.Fatalf("wrong database or continuation hint: %s", r.stdout)
	}
	h.run("count", "plain", "--db", "3").wantErr("ACCESS_DENIED", "This Redis account needs +select to read other database indexes.")
	for _, db := range []string{"03", "-1", "-", "2147483648"} {
		h.run("count", "cache", "--db", db).wantErr("INVALID_INPUT")
	}
	for _, alias := range []string{"mongo", "pg"} {
		h.run("list", alias, "--db", "0").wantErr("INVALID_INPUT", "--db requires a Redis target.")
	}
}

func TestRedisInvalidReadOverrideHistory(t *testing.T) {
	t.Parallel()
	h := newHome(t, withEnv("BB_REDIS=redis://127.0.0.1:1/3"))
	writeFile(t, h.dir, "config.json", `{"version":1,"connections":{"redis":{"engine":"redis","uri_env":"BB_REDIS"}},"targets":{"cache":{"connection":"redis","environment":"local","shared_with":[]}}}`)
	for _, tc := range []struct {
		index string
		flags []string
	}{
		{index: "3"},
		{index: "5", flags: []string{"--db", "5"}},
	} {
		r := redisFile(h, "read", `{}`, tc.flags...)
		r.wantErr("INVALID_INPUT")
		if r.env["target"].(map[string]any)["database"] != tc.index {
			t.Fatalf("invalid read did not report database %s", tc.index)
		}
		if len(tc.flags) != 0 && !strings.Contains(r.rawField("next"), "--db "+tc.index) {
			t.Fatalf("invalid read lost the override in its hint: %s", r.rawField("next"))
		}
	}
	history := redisHTTPStatus(t, h.get("/api/history?target=cache&command=read"), 200)
	rows := history.body["rows"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["database"] != "5" || rows[1].(map[string]any)["database"] != "3" {
		t.Fatal("invalid reads did not record the effective indexes")
	}
}

func TestRedisInvalidDBDoesNotReadStdin(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	h.addTarget("cache", "redis", "3", "BB_REDIS")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.bin, "count", "cache", "--db", "-", "--json")
	cmd.Dir, cmd.Env, cmd.Stdin = h.dir, h.env(), reader
	out, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatal("count waited for stdin to close")
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("count returned %v, output %s", err, out)
	}
	var envelope struct {
		Error struct{ Code string }
	}
	if err := json.Unmarshal(out, &envelope); err != nil || envelope.Error.Code != "INVALID_INPUT" {
		t.Fatalf("count did not reject --db -: %s", out)
	}
}

func TestRedisListDetails(t *testing.T) {
	requireRedis(t, false)
	t.Parallel()
	h := redisHome(t, "FULL_URI", "0")

	r := h.runWith(runOpts{bin: "bash"}, "-c",
		`exec "$1" list cache --file <(printf '%s' '{"prefix":"fixture:","details":true}') --json`,
		"db-work-test", h.bin).mustOK()
	for i := range r.rows() {
		row := r.row(i)
		metadata := redisFile(h, "inspect", mustJSON(map[string]any{"key": row["key"]})).mustOK().row(0)
		ttl := num(row["ttl_ms"])
		if ttl < 0 && ttl != num(metadata["ttl_ms"]) || ttl >= 0 && (num(metadata["ttl_ms"]) <= 0 || ttl < num(metadata["ttl_ms"])) {
			t.Fatalf("unexpected TTL for %v: %v versus %v", row["key"], ttl, metadata["ttl_ms"])
		}
		delete(row, "key")
		delete(row, "ttl_ms")
		delete(metadata, "ttl_ms")
		if mustJSON(row) != mustJSON(metadata) {
			t.Fatalf("list metadata %v differs from inspect %v", row, metadata)
		}
	}
	if len(r.rows()) < 10 {
		t.Fatalf("mixed list returned %d rows", len(r.rows()))
	}

	r = redisFile(h, "list", `{"prefix":"fixture:db","type":"string","details":true}`, "--db", "3")
	redisRows(r, `[{"key":"fixture:db","type":"string","ttl_ms":-1,"size":5,"unit":"bytes"}]`)
	redisFile(h, "list", `{"details":"true"}`).wantErr("INVALID_INPUT", "details must be true or false.")

	prefix := redisHome(t, "PREFIX_URI", "0")
	got := redisFile(prefix, "list", `{"prefix":"fixture:hash","details":true}`).wantErr("ACCESS_DENIED")
	want := prefix.run("inspect", "cache", "fixture:hash").wantErr("ACCESS_DENIED")
	if mustJSON(errOf(got.env)) != mustJSON(errOf(want.env)) {
		t.Fatal("list and inspect reported different metadata permission errors")
	}
}
