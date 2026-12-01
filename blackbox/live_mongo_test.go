//go:build blackbox

package blackbox

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

func mongoHome(t *testing.T) *home {
	_, mongoURI := requireFixtures(t)
	u, _ := url.Parse(mongoURI)
	wrong := *u
	wrong.User = url.UserPassword("reader", "wrong")
	h := newHome(t, withEnv("BB_MONGO="+mongoURI, "BB_WRONG="+wrong.String()))
	h.addTarget("mg", "mongo", "logs", "BB_MONGO")
	h.addTarget("secret", "mongo", "secret", "BB_MONGO")
	h.addTarget("wrong", "mongo", "logs", "BB_WRONG")
	return h
}

func mongo(h *home, command, collection, input string, args ...string) *result {
	return h.runWith(runOpts{stdin: input}, append([]string{command, "mg", collection, "--file", "-"}, args...)...)
}

func TestMongoDoctorListInspect(t *testing.T) {
	t.Parallel()
	h := mongoHome(t)
	d := h.run("doctor", "mg").mustOK()
	version := regexp.MustCompile(`"version":"[^"]*",`)
	if got := version.ReplaceAllString(d.rawField("rows"), ""); got != `[{"database_access":"connectivity confirmed; collection reads depend on collection permissions","safeguards":{"maxTimeMS":{"$numberInt":"10000"},"allowDiskUse":false,"max_pool_size":{"$numberInt":"2"},"retries":false,"mode":"selected read methods and recursive input guard"},"identity":[{"user":"reader","db":"logs"}],"roles":[{"role":"read","db":"logs"}]}]` {
		t.Fatalf("mongo doctor: %s", got)
	}
	if d.rawField("warnings") != `["Authorized metadata access confirmed; this does not prove permission to read every collection."]` || metaField(d, "query_timeout_ms") != "10000" {
		t.Fatalf("mongo doctor warnings: %s", d.stdout)
	}
	list := h.run("list", "mg").mustOK()
	golden(t, "mongo_list", sortedRows(t, list.rawField("rows")))
	// listCollections with authorizedCollections shows the read role no system collections, so --all adds none here.
	if all := h.run("list", "mg", "--all").mustOK(); strings.Contains(list.rawField("rows"), `"system.`) || len(all.rows()) != len(list.rows()) {
		t.Fatalf("list --all: %s", all.rawField("rows"))
	}
	golden(t, "mongo_inspect_types", h.run("inspect", "mg", "types", "--sample", "1").mustOK().rawField("rows"))
	golden(t, "mongo_inspect_longtext", h.run("inspect", "mg", "longtext").mustOK().rawField("rows"))
	view := h.run("inspect", "mg", "events_view").mustOK()
	if !strings.Contains(view.rawField("rows"), `"kind":"view","indexes":[]`) {
		t.Fatalf("view inspect: %s", view.rawField("rows"))
	}
	ins := h.run("inspect", "mg", "events", "--file", writeFile(t, h.dir, "f.json", `{"id":2}`)).mustOK()
	golden(t, "mongo_inspect_filter", ins.rawField("rows")+"\n"+ins.rawField("warnings"))
	h.run("inspect", "mg", "nope").wantErr("OBJECT_NOT_FOUND", "Collection not found in the selected database.")
	h.run("list", "secret").wantErr("ACCESS_DENIED")
	h.run("doctor", "wrong").wantErr("ACCESS_DENIED")
	ts := h.run("inspect", "mg", "series").mustOK()
	if !strings.Contains(ts.rawField("rows"), `"kind":"timeseries","timeseries":{"timeField":"t","metaField":"m","granularity":"hours","bucketMaxSpanSeconds":{"$numberInt":"2592000"}}`) {
		t.Fatalf("time-series inspect: %s", ts.rawField("rows"))
	}
}

func sortedRows(t *testing.T, raw string) string {
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatal(err)
	}
	sort.Slice(rows, func(i, j int) bool { return string(rows[i]) < string(rows[j]) })
	var parts []string
	for _, r := range rows {
		parts = append(parts, string(r))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func TestMongoReadsAndTypes(t *testing.T) {
	t.Parallel()
	h := mongoHome(t)
	golden(t, "mongo_types", mongo(h, "find", "types", `{}`).mustOK().rawField("rows"))
	if isV3 {
		r := h.runWith(runOpts{bin: "bash"}, "-c",
			`exec "$1" find mg types --file <(printf '%s' '{}') --json`,
			"db-work-test", h.bin).mustOK()
		golden(t, "mongo_types", r.rawField("rows"))
	}
	typed := `{"pipeline":[{"$limit":1},{"$project":{"_id":0,
	 "t_int":{"$type":{"$literal":1}},"t_one_point_zero":{"$type":{"$literal":1.0}},"t_big":{"$type":{"$literal":3000000000}},
	 "t_frac":{"$type":{"$literal":1.5}},"t_neg0":{"$type":{"$literal":-0}},"t_exp":{"$type":{"$literal":1e3}},"t_negexp":{"$type":{"$literal":25e-1}},
	 "date_iso":{"$literal":{"$date":"2026-01-02T03:04:05.678Z"}},"date_day":{"$literal":{"$date":"2026-01-02"}},
	 "date_off":{"$literal":{"$date":"2026-01-02T03:04:05+05:30"}},"date_long":{"$literal":{"$date":{"$numberLong":"1700000000000"}}},
	 "int_str":{"$literal":{"$numberInt":"42"}},"int_junk":{"$literal":{"$numberInt":"4.9"}},
	 "dbl":{"$literal":{"$numberDouble":"1.5"}},"dbl_inf":{"$literal":{"$numberDouble":"-Infinity"}},"dbl_whole":{"$literal":{"$numberDouble":"2"}},
	 "long":{"$literal":{"$numberLong":"9223372036854775807"}},"long_small":{"$literal":{"$numberLong":"5"}},"dec":{"$literal":{"$numberDecimal":"1.50"}},
	 "oid":{"$literal":{"$oid":"0123456789abcdef01234567"}},"bin":{"$literal":{"$binary":{"base64":"AQID","subType":"80"}}},
	 "uuid":{"$literal":{"$uuid":"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"}},"ts":{"$literal":{"$timestamp":{"t":1700000000,"i":3}}},
	 "minkey":{"$literal":{"$minKey":1}},"maxkey":{"$literal":{"$maxKey":1}},"undef":{"$literal":{"$undefined":true}},
	 "dbref":{"$literal":{"$id":1,"$ref":"c","x":2}},"sym":{"$literal":{"$symbol":"s"}},"plain_dollar":{"$literal":{"$foo":1}},
	 "nested":{"$literal":{"a":[1,{"b":-0.0}],"c":null}},"str":{"$literal":"ü \u0007"}}}]}`
	golden(t, "mongo_input_types", mongo(h, "aggregate", "events", typed).mustOK().rawField("rows"))
	reg := mongo(h, "find", "events", `{"filter":{"message":{"$regex":"^FIX","$options":"i"}},"projection":{"_id":0,"id":1}}`).mustOK()
	if reg.rawField("rows") != `[{"id":{"$numberInt":"1"}}]` {
		t.Fatalf("regex filter: %s", reg.rawField("rows"))
	}
	for _, f := range []string{
		`{"_id":{"$date":"2026-01-02T03:04:05"}}`, `{"_id":{"$date":"2026-01-02T03:04"}}`, `{"_id":{"$date":"+002026-01-02T00:00:00Z"}}`,
	} {
		mongo(h, "count", "events", f).mustOK()
	}
}

func TestMongoPagingCountExplain(t *testing.T) {
	t.Parallel()
	h := mongoHome(t)
	r := mongo(h, "find", "paging", `{"sort":{"_id":1},"projection":{"n":0},"pagesize":50,"page_no":2}`).mustOK()
	rows := r.rows()
	if len(rows) != 50 || mustJSON(rows[0]) != `{"_id":{"$numberInt":"51"}}` || r.meta()["has_more"] != true || r.meta()["truncation_reason"] != "row_budget" || r.rawField("warnings") != "[]" {
		t.Fatalf("find page 2: %s %s", r.rawField("meta"), r.rawField("warnings"))
	}
	unsorted := mongo(h, "find", "paging", `{"pagesize":1}`).mustOK()
	if unsorted.rawField("warnings") != `["Paging without explicit sort is unstable. Separate calls do not share a snapshot."]` {
		t.Fatalf("unsorted warning: %s", unsorted.rawField("warnings"))
	}
	agg := mongo(h, "aggregate", "paging", `{"pipeline":[{"$sort":{"_id":-1}},{"$project":{"_id":1}}],"pagesize":3,"page_no":2}`).mustOK()
	if agg.rawField("rows") != `[{"_id":{"$numberInt":"497"}},{"_id":{"$numberInt":"496"}},{"_id":{"$numberInt":"495"}}]` || agg.meta()["has_more"] != true {
		t.Fatalf("aggregate page: %s %s", agg.rawField("rows"), agg.rawField("meta"))
	}
	if agg.rawField("warnings") != `["Stable aggregate paging requires an explicit deterministic $sort. Result caps do not bound server work."]` {
		t.Fatalf("aggregate warning: %s", agg.rawField("warnings"))
	}
	c := mongo(h, "count", "paging", `{"n":{"$gt":490}}`).mustOK()
	if c.rawField("rows") != "[]" || num(c.meta()["matched_count"]) != 10 || c.meta()["exact"] != true || c.meta()["pagesize"] != nil {
		t.Fatalf("count: %s", c.stdout)
	}
	hc := h.runWith(runOpts{human: true, stdin: `{}`}, "count", "mg", "paging", "--file", "-")
	if hc.stdout != "count: 0 row(s) — mg / logs\nmatched_count: 500 (exact)\n" {
		t.Fatalf("human count: %q", hc.stdout)
	}
	ex := mongo(h, "explain", "events", `{"filter":{"id":1},"sort":{"id":1},"pagesize":5}`).mustOK()
	if !strings.Contains(ex.rawField("rows"), `"queryPlanner"`) || ex.rawField("warnings") != `["queryPlanner only; no executionStats or ANALYZE."]` || strings.Contains(ex.rawField("rows"), `"executionStats"`) {
		t.Fatalf("explain: %s", ex.rawField("warnings"))
	}
	mongo(h, "explain", "events", `{"pipeline":[{"$match":{"id":1}}]}`).mustOK()
	budget := mongo(h, "find", "big", `{"filter":{"_id":{"$lt":100}},"sort":{"_id":1},"pagesize":10}`).mustOK()
	if len(budget.rows()) != 3 || budget.meta()["truncation_reason"] != "byte_budget" {
		t.Fatalf("mongo byte budget: %s", budget.rawField("meta"))
	}
	over := mongo(h, "find", "big", `{"filter":{"_id":100}}`).mustOK()
	if len(over.rows()) != 0 || over.meta()["truncation_reason"] != "oversized_document" {
		t.Fatalf("mongo oversized: %s", over.rawField("meta"))
	}
	human := h.runWith(runOpts{human: true, stdin: `{"filter":{"_id":{"$oid":"65a1b2c3d4e5f60718293a4b"}},"projection":{"date":1}}`}, "find", "mg", "types", "--file", "-")
	if !strings.Contains(human.stdout, `"$date": "2023-11-14T22:13:20.123Z"`) {
		t.Fatalf("human dates: %q", human.stdout)
	}
}

func TestMongoDifferences(t *testing.T) {
	t.Parallel()
	h := mongoHome(t)
	// differs:8: key order follows the request and the server, not JavaScript object order.
	ko := mongo(h, "find", "keyorder", `{"sort":{"b":1,"2":1}}`).mustOK()
	want := expect(
		`[{"2":{"$numberInt":"1"},"_id":{"$numberInt":"3"},"b":{"$numberInt":"1"}},{"2":{"$numberInt":"1"},"_id":{"$numberInt":"1"},"b":{"$numberInt":"2"},"sub":{"1":{"$numberInt":"2"},"10":{"$numberInt":"1"},"z":{"$numberInt":"1"}}},{"2":{"$numberInt":"2"},"_id":{"$numberInt":"2"},"b":{"$numberInt":"1"}}]`,
		`[{"_id":{"$numberInt":"3"},"b":{"$numberInt":"1"},"2":{"$numberInt":"1"}},{"_id":{"$numberInt":"2"},"b":{"$numberInt":"1"},"2":{"$numberInt":"2"}},{"_id":{"$numberInt":"1"},"b":{"$numberInt":"2"},"2":{"$numberInt":"1"},"sub":{"10":{"$numberInt":"1"},"z":{"$numberInt":"1"},"1":{"$numberInt":"2"}}}]`)
	if ko.rawField("rows") != want {
		t.Fatalf("differs:8 key order\n got %s\nwant %s", ko.rawField("rows"), want)
	}
	// differs:6: --max-text.
	mt := mongo(h, "find", "longtext", `{}`, "--max-text", "100")
	if !isV3 {
		mt.wantErr("USAGE", "Unsupported or repeated command flag. Use --help.")
	} else {
		mt.mustOK()
		if mt.rawField("rows") != `[{"_id":{"$numberInt":"1"},"s":{"db_work_shortened":{"prefix":"`+strings.Repeat("x", 100)+`","length":5000}},"short":"tiny","bin":{"db_work_shortened":{"type":"binary","length":5001}},"emoji":{"db_work_shortened":{"prefix":"`+strings.Repeat("😀", 50)+`","length":400}}}]` || metaField(mt, "shortened_values") != "3" {
			t.Fatalf("differs:6 max-text: %s", mt.stdout)
		}
		if !strings.Contains(mt.rawField("warnings"), "--max-text") {
			t.Fatalf("differs:6 warning: %s", mt.rawField("warnings"))
		}
		mongo(h, "aggregate", "longtext", `{"pipeline":[{"$project":{"s":1}}]}`, "--max-text", "1000000").mustOK()
	}
	// differs:5: error.detail for errors in the agent's own query.
	bad := mongo(h, "find", "events", `{"filter":{"$nosuchop":1}}`).wantErr("DATABASE_ERROR")
	detail, has := errOf(bad.env)["detail"].(map[string]any)
	if has != isV3 || (isV3 && !strings.Contains(detail["message"].(string), "$nosuchop")) {
		t.Fatalf("differs:5 mongo detail: %s", bad.rawField("error"))
	}
	if !strings.Contains(bad.rawField("error"), `"driver_code":"2","driver_code_name":"BadValue","error_class":"MongoServerError"`) {
		t.Fatalf("mongo server error fields: %s", bad.rawField("error"))
	}
	// differs:2: find sends allowDiskUse:false. The profiler records the command the server received.
	marker := "dbw-" + time.Now().Format("150405.000000")
	mongoRoot(t, `db.getSiblingDB("logs").setProfilingLevel(2)`)
	defer mongoRoot(t, `db.getSiblingDB("logs").setProfilingLevel(0)`)
	mongo(h, "find", "events", `{"filter":{"marker":"`+marker+`"}}`).mustOK()
	mongo(h, "aggregate", "events", `{"pipeline":[{"$match":{"marker":"`+marker+`"}}]}`).mustOK()
	prof := mongoRoot(t, `const p = db.getSiblingDB("logs").system.profile; print(JSON.stringify(p.find({"command.filter.marker":"`+marker+`"}).toArray().map(d => d.command.allowDiskUse ?? "unset")), JSON.stringify(p.find({"command.pipeline.0.$match.marker":"`+marker+`"}).toArray().map(d => d.command.allowDiskUse ?? "unset")))`)
	if strings.TrimSpace(prof) != expect(`["unset"] [false]`, `[false] [false]`) {
		t.Fatalf("differs:2 allowDiskUse seen by the server: %s", prof)
	}
}

// TestMongoRegexValues records how stored regular expressions come back. 2.0.1 converts them through
// JavaScript RegExp, which changes some patterns and options.
func TestMongoRegexValues(t *testing.T) {
	t.Parallel()
	h := mongoHome(t)
	if !isV3 {
		// A stored regex with the s option cannot be converted to a JavaScript RegExp and back.
		mongo(h, "find", "regex", `{}`).wantErr("DATABASE_ERROR")
		r := mongo(h, "find", "regex", `{"projection":{"dotall":0}}`).mustOK()
		if r.rawField("rows") != `[{"_id":{"$numberInt":"1"},"plain":{"$regularExpression":{"pattern":"ab+c","options":"i"}},"slash":{"$regularExpression":{"pattern":"a\\/b","options":""}},"ext":{"$regularExpression":{"pattern":"a b","options":""}}}]` {
			t.Fatalf("2.0.1 regex rows: %s", r.rawField("rows"))
		}
		return
	}
	// differs:10: v3 returns stored patterns and options unchanged, and an s option no longer breaks the read.
	r := mongo(h, "find", "regex", `{}`).mustOK()
	if r.rawField("rows") != `[{"_id":{"$numberInt":"1"},"plain":{"$regularExpression":{"pattern":"ab+c","options":"i"}},"slash":{"$regularExpression":{"pattern":"a/b","options":""}},"dotall":{"$regularExpression":{"pattern":"x.y","options":"s"}},"ext":{"$regularExpression":{"pattern":"a b","options":"x"}}}]` {
		t.Fatalf("differs:10 regex rows: %s", r.rawField("rows"))
	}
	ins := h.run("inspect", "mg", "regex").mustOK()
	if !strings.Contains(ins.rawField("rows"), `"types":{"BSONRegExp":{"$numberInt":"1"}}`) {
		t.Fatalf("differs:10 regex type name: %s", ins.rawField("rows"))
	}
}
