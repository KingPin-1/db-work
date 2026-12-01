package redis

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

func runScript(t *testing.T, cmd, text string, steps ...peerStep) (*result.Result, error) {
	t.Helper()
	s := pipeScript(t, steps...)
	r, err := parseRequest(fileOptions(t, cmd, text))
	if err != nil {
		t.Fatal(err)
	}
	return s.run(context.Background(), cmd, r, "0", time.Now())
}

func rowsJSON(r *result.Result) string {
	value := make([]any, 0, len(r.Rows))
	for _, item := range r.Rows {
		value = append(value, encodeTestValue(item))
	}
	return string(jsv.Marshal(value))
}

func encodeTestValue(v any) any {
	switch x := v.(type) {
	case Bytes:
		value, _ := EncodeBytes(x, 0)
		return value
	case *jsv.Object:
		out := jsv.NewObject()
		for _, k := range x.Keys() {
			item, _ := x.Get(k)
			out.Set(k, encodeTestValue(item))
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, encodeTestValue(item))
		}
		return out
	default:
		return v
	}
}

func expectPosition(t *testing.T, r *result.Result, emitted int, want string, more bool) {
	t.Helper()
	if r.NextPosition == nil {
		t.Fatal("missing continuation callback")
	}
	pos, gotMore := r.NextPosition(emitted)
	if got := string(jsv.Marshal(pos)); got != want || gotMore != more {
		t.Fatalf("with %d rows, position = %s (%v), want %s (%v)", emitted, got, gotMore, want, more)
	}
}

func TestRedisMetadataCommands(t *testing.T) {
	for _, tc := range []struct{ typ, verb, unit string }{
		{"string", "STRLEN", "bytes"}, {"list", "LLEN", "elements"}, {"hash", "HLEN", "fields"},
		{"set", "SCARD", "members"}, {"zset", "ZCARD", "members"}, {"stream", "XLEN", "entries"},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			o := `{"key":{"base64":"/wA="}}`
			r, err := runScript(t, "inspect", o, step("+"+tc.typ+"\r\n", "TYPE", "\xff\x00"),
				step(":-1\r\n", "PTTL", "\xff\x00"), step(":9223372036854775807\r\n", tc.verb, "\xff\x00"))
			if err != nil || rowsJSON(r) != `[{"type":"`+tc.typ+`","ttl_ms":-1,"size":"9223372036854775807","unit":"`+tc.unit+`"}]` {
				t.Fatalf("inspect %v, %v", r, err)
			}
			r, err = runScript(t, "count", o, step("+"+tc.typ+"\r\n", "TYPE", "\xff\x00"), step(":8\r\n", tc.verb, "\xff\x00"))
			if err != nil || len(r.Rows) != 0 || string(jsv.Marshal(r.Meta)) != `{"matched_count":8,"exact":true,"unit":"`+tc.unit+`"}` {
				t.Fatalf("count %v, %v", r, err)
			}
		})
	}
	r, err := runScript(t, "count", "", step(":11\r\n", "DBSIZE"))
	if err != nil || len(r.Rows) != 0 || string(jsv.Marshal(r.Meta)) != `{"matched_count":11,"exact":true,"unit":"keys"}` {
		t.Fatalf("DBSIZE %v, %v", r, err)
	}
	_, err = runScript(t, "count", "", step(":9007199254740992\r\n", "DBSIZE"))
	if err == nil || err.Error() != "INVALID_INPUT: Count exceeds safe JSON integer precision." {
		t.Fatalf("large count %v", err)
	}
	r, err = runScript(t, "inspect", `{"key":"k"}`, step("+vendor-data\r\n", "TYPE", "k"), step(":30\r\n", "PTTL", "k"))
	if err != nil || rowsJSON(r) != `[{"type":"other","ttl_ms":30,"size":null,"unit":null}]` ||
		len(r.Warnings) != 1 || r.Warnings[0] != "This key type has no supported value reader." {
		t.Fatalf("other type %v, %v", r, err)
	}
	_, err = runScript(t, "count", `{"key":"k"}`, step("+vendor-data\r\n", "TYPE", "k"))
	assertFailure(t, err, "feature")
}

func TestRedisDisappearanceAndCallerType(t *testing.T) {
	_, err := runScript(t, "count", `{"key":"k"}`, step("+none\r\n", "TYPE", "k"))
	assertFailure(t, err, "missing")
	_, err = runScript(t, "inspect", `{"key":"k"}`, step("+string\r\n", "TYPE", "k"), step(":-2\r\n", "PTTL", "k"))
	assertFailure(t, err, "missing")
	_, err = runScript(t, "inspect", `{"key":"k"}`, step("+string\r\n", "TYPE", "k"), step(":-1\r\n", "PTTL", "k"),
		step(":0\r\n", "STRLEN", "k"), step(":-2\r\n", "PTTL", "k"))
	assertFailure(t, err, "missing")
	_, err = runScript(t, "count", `{"key":"k"}`, step("+string\r\n", "TYPE", "k"), step(":0\r\n", "STRLEN", "k"), step(":-2\r\n", "PTTL", "k"))
	assertFailure(t, err, "missing")
	_, err = runScript(t, "read", `{"key":"k","type":"string"}`, step("+string\r\n", "TYPE", "k"),
		step(respBulk(""), "GETRANGE", "k", "0", "65536"), step(":-2\r\n", "PTTL", "k"))
	assertFailure(t, err, "missing")
	_, err = runScript(t, "read", `{"key":"k","type":"string"}`, step("+hash\r\n", "TYPE", "k"))
	assertFailure(t, err, "wrongtype")
	var caller *result.CallerError
	if !errors.As(err, &caller) {
		t.Fatal("requested type mismatch lost caller context")
	}
	_, err = runScript(t, "read", `{"key":"k","type":"list"}`, step("+list\r\n", "TYPE", "k"),
		step("-WRONGTYPE synthetic\r\n", "LRANGE", "k", "0", "20"))
	assertFailure(t, err, "wrongtype")
	if !errors.As(err, &caller) {
		t.Fatal("read command WRONGTYPE lost caller context")
	}
	_, err = runScript(t, "read", `{"key":"k","type":"list"}`, step("+list\r\n", "TYPE", "k"),
		step(respStrings(), "LRANGE", "k", "0", "20"), step("-WRONGTYPE synthetic\r\n", "PTTL", "k"))
	assertFailure(t, err, "wrongtype")
	if errors.As(err, &caller) {
		t.Fatal("metadata WRONGTYPE gained caller context")
	}
}

func scanFrame(cursor string, values ...string) string {
	return respArray(respBulk(cursor), respStrings(values...))
}

func TestRedisScanAcrossBatches(t *testing.T) {
	r, err := runScript(t, "list", `{"type":"string","prefix":"a[*","pagesize":4,"position":{"cursor":"8","skip":1}}`,
		step(scanFrame("12", "already", "one", "two"), "SCAN", "8", "MATCH", `a\[\**`, "COUNT", "100", "TYPE", "string"),
		step(scanFrame("14"), "SCAN", "12", "MATCH", `a\[\**`, "COUNT", "100", "TYPE", "string"),
		step(scanFrame("0", "three", "four", "five"), "SCAN", "14", "MATCH", `a\[\**`, "COUNT", "100", "TYPE", "string"))
	if err != nil || rowsJSON(r) != `[{"key":"one"},{"key":"two"},{"key":"three"},{"key":"four"}]` || r.Meta.Str("truncation_reason") != "row_budget" {
		t.Fatalf("scan = %v, %v", r, err)
	}
	expectPosition(t, r, 0, "null", true)
	expectPosition(t, r, 1, `{"cursor":"8","skip":2}`, true)
	expectPosition(t, r, 2, `{"cursor":"12","skip":0}`, true)
	expectPosition(t, r, 3, `{"cursor":"14","skip":1}`, true)
	expectPosition(t, r, 4, `{"cursor":"14","skip":2}`, true)
	r, err = runScript(t, "list", `{}`,
		step(scanFrame("12", "one"), "SCAN", "0", "COUNT", "100"),
		step(scanFrame("0"), "SCAN", "12", "COUNT", "100"))
	if err != nil || len(r.Rows) != 1 {
		t.Fatalf("scan with empty final batch = %v, %v", r, err)
	}
	expectPosition(t, r, 1, "null", false)
	r, err = runScript(t, "list", `{"type":"string","prefix":"a[*","pagesize":4,"position":{"cursor":"14","skip":2}}`,
		step(scanFrame("0", "three", "four", "five"), "SCAN", "14", "MATCH", `a\[\**`, "COUNT", "100", "TYPE", "string"))
	if err != nil || rowsJSON(r) != `[{"key":"five"}]` {
		t.Fatalf("resumed scan %v, %v", r, err)
	}
	expectPosition(t, r, 1, "null", false)

	_, err = runScript(t, "list", `{"position":{"cursor":"8","skip":2}}`,
		step(scanFrame("0", "one"), "SCAN", "8", "COUNT", "100"))
	var w *werr.Error
	if !errors.As(err, &w) || w.Message != "The scan changed. Start again from cursor 0." {
		t.Fatalf("changed scan error = %v", err)
	}
}

func TestRedisScanStepAndTimeLimits(t *testing.T) {
	var steps []peerStep
	for i := range 50 {
		steps = append(steps, step(scanFrame(strconv.Itoa(i+1)), "SCAN", strconv.Itoa(i), "COUNT", "100"))
	}
	r, err := runScript(t, "list", "", steps...)
	if err != nil || len(r.Rows) != 0 || r.Meta.Str("truncation_reason") != "scan_cursor" {
		t.Fatalf("scan steps result = %v, %v", r, err)
	}
	expectPosition(t, r, 0, `{"cursor":"50","skip":0}`, true)

	s := pipeScript(t, step(scanFrame("4"), "SCAN", "0", "COUNT", "100"))
	r, err = s.scan(context.Background(), opScan, request{cursor: "0", pagesize: 20}, time.Now().Add(-5*time.Second))
	if err != nil || len(r.Rows) != 0 {
		t.Fatalf("elapsed scan result = %v, %v", r, err)
	}
	expectPosition(t, r, 0, `{"cursor":"4","skip":0}`, true)
}

func TestRedisCollectionReads(t *testing.T) {
	for _, tc := range []struct {
		input, typ string
		p          peerStep
		rows, pos  string
		more       bool
	}{
		{`{"key":"k","type":"hash","prefix":"[","pagesize":1}`, "hash",
			step(scanFrame("0", "\xff\x00", "01", "literal", ""), "HSCAN", "k", "0", "MATCH", `\[*`, "COUNT", "100"),
			`[{"field":{"base64":"/wA="},"value":"01"}]`, `{"cursor":"0","skip":1}`, true},
		{`{"key":"k","type":"set","pagesize":1}`, "set", step(scanFrame("10", "\xff"), "SSCAN", "k", "0", "COUNT", "100"),
			`[{"member":{"base64":"/w=="}}]`, `{"cursor":"10","skip":0}`, true},
		{`{"key":"k","type":"list","pagesize":2,"position":{"offset":3}}`, "list",
			step(respStrings("a", "b", "c"), "LRANGE", "k", "3", "5"),
			`[{"index":3,"value":"a"},{"index":4,"value":"b"}]`, `{"offset":5}`, true},
		{`{"key":"k","type":"list","pagesize":2,"reverse":true}`, "list",
			step(respStrings("old", "middle", "new"), "LRANGE", "k", "-3", "-1"),
			`[{"index":-1,"value":"new"},{"index":-2,"value":"middle"}]`, `{"offset":2}`, true},
		{`{"key":"k","type":"list","position":{"offset":10000}}`, "list",
			step(respStrings("last", "hidden"), "LRANGE", "k", "10000", "10001"),
			`[{"index":10000,"value":"last"}]`, "null", true},
		{`{"key":"k","type":"zset","pagesize":2}`, "zset",
			step(respStrings("0007", "1.25", "b", "2.5e0", "c", "inf"), "ZRANGE", "k", "0", "2", "WITHSCORES"),
			`[{"rank":0,"member":"0007","score":"1.25"},{"rank":1,"member":"b","score":"2.5e0"}]`, `{"offset":2}`, true},
		{`{"key":"k","type":"zset","pagesize":1,"reverse":true}`, "zset",
			step(respStrings("x", "inf", "y", "-inf"), "ZREVRANGE", "k", "0", "1", "WITHSCORES"),
			`[{"rank":0,"member":"x","score":"inf"}]`, `{"offset":1}`, true},
		{`{"key":"k","type":"stream","pagesize":1,"position":{"after":"1-0"}}`, "stream",
			step(respArray(respArray(respBulk("2-0"), respStrings("f", "01", "f", "\xff\x00")), respArray(respBulk("2-1"), respStrings("last", "x"))),
				"XRANGE", "k", "1-1", "+", "COUNT", "2"),
			`[{"id":"2-0","fields":[{"field":"f","value":"01"},{"field":"f","value":{"base64":"/wA="}}]}]`, `{"after":"2-0"}`, true},
		{`{"key":"k","type":"stream","pagesize":1,"reverse":true,"position":{"before":"9-0"}}`, "stream",
			step(respArray(respArray(respBulk("8-0"), respStrings("f", "v")), respArray(respBulk("7-2"), respStrings("f", "w"))),
				"XREVRANGE", "k", "8-18446744073709551615", "-", "COUNT", "2"),
			`[{"id":"8-0","fields":[{"field":"f","value":"v"}]}]`, `{"before":"8-0"}`, true},
	} {
		t.Run(tc.input, func(t *testing.T) {
			r, err := runScript(t, "read", tc.input, step("+"+tc.typ+"\r\n", "TYPE", "k"), tc.p)
			if err != nil || rowsJSON(r) != tc.rows {
				t.Fatalf("read %v, %v", r, err)
			}
			expectPosition(t, r, len(r.Rows), tc.pos, tc.more)
			expectPosition(t, r, 0, "null", true)
			if len(r.Rows) > 1 {
				if p, more := r.NextPosition(1); p == nil || !more {
					t.Fatal("partial envelope could not continue")
				}
			}
			if strings.Contains(tc.input, "10000") && r.Meta.Str("truncation_reason") != "index_limit" {
				t.Fatal("missing index cutoff reason")
			}
		})
	}

	r, err := runScript(t, "read", `{"key":"k","type":"hash","fields":["a","b","",{"base64":"/w=="}]}`,
		step("+hash\r\n", "TYPE", "k"), step(respArray(respBulk("1"), "$-1\r\n", respBulk(""), respBulk("\xff")), "HMGET", "k", "a", "b", "", "\xff"))
	if err != nil || r.NextPosition != nil || rowsJSON(r) != `[{"field":"a","value":"1"},{"field":"b","value":null},{"field":"","value":""},{"field":{"base64":"/w=="},"value":{"base64":"/w=="}}]` {
		t.Fatalf("HMGET = %v, %v", r, err)
	}
}

func TestRedisStringReads(t *testing.T) {
	r, err := runScript(t, "read", `{"key":"k","type":"string","length":1}`, step("+string\r\n", "TYPE", "k"), step(respBulk("é"), "GETRANGE", "k", "0", "1"))
	if err != nil || rowsJSON(r) != `[{"offset":0,"value":{"base64":"ww=="}}]` {
		t.Fatalf("split UTF-8 = %v, %v", r, err)
	}
	expectPosition(t, r, 1, `{"offset":1}`, true)
	for _, tc := range []struct{ input, start, end, rows string }{
		{`{"key":"k","type":"string"}`, "0", "65536", `[{"offset":0,"value":""}]`},
		{`{"key":"k","type":"string","position":{"offset":5}}`, "5", "65541", `[]`},
	} {
		r, err := runScript(t, "read", tc.input, step("+string\r\n", "TYPE", "k"), step(respBulk(""), "GETRANGE", "k", tc.start, tc.end), step(":-1\r\n", "PTTL", "k"))
		if err != nil || rowsJSON(r) != tc.rows {
			t.Fatalf("empty GETRANGE %v, %v", r, err)
		}
		expectPosition(t, r, len(r.Rows), "null", false)
	}
	r, err = runScript(t, "read", `{"key":"k","type":"string","position":{"offset":536870911}}`,
		step("+string\r\n", "TYPE", "k"), step(respBulk("xy"), "GETRANGE", "k", "536870911", "536870912"))
	if err != nil || rowsJSON(r) != `[{"offset":536870911,"value":"x"}]` || r.Meta.Str("truncation_reason") != "index_limit" {
		t.Fatalf("range boundary %v, %v", r, err)
	}
	expectPosition(t, r, 1, "null", true)
}

func TestRedisRejectsMalformedOperationReplies(t *testing.T) {
	for _, tc := range []struct {
		typ, reason string
		p           peerStep
	}{
		{"hash", "protocol", step(scanFrame("0", "odd"), "HSCAN", "k", "0", "COUNT", "100")},
		{"hash", "protocol", step(respArray(respBulk("0"), respArray("$-1\r\n", respBulk("value"))), "HSCAN", "k", "0", "COUNT", "100")},
		{"set", "protocol", step(scanFrame("00", "member"), "SSCAN", "k", "0", "COUNT", "100")},
		{"set", "limit", step(scanFrame("0", make([]string, maxScanItems+1)...), "SSCAN", "k", "0", "COUNT", "100")},
		{"zset", "protocol", step(respStrings("odd"), "ZRANGE", "k", "0", "20", "WITHSCORES")},
		{"zset", "protocol", step(respStrings("m", "NaN"), "ZRANGE", "k", "0", "20", "WITHSCORES")},
		{"list", "protocol", step(respStrings(make([]string, 22)...), "LRANGE", "k", "0", "20")},
		{"list", "protocol", step("*-1\r\n", "LRANGE", "k", "0", "20")},
		{"stream", "limit", step(respArray(respArray(respBulk("1-0"), respStrings(make([]string, 514)...))), "XRANGE", "k", "-", "+", "COUNT", "21")},
		{"stream", "protocol", step(respArray(respArray(respBulk("1-0"), respStrings("name"))), "XRANGE", "k", "-", "+", "COUNT", "21")},
		{"stream", "protocol", step(respArray(respArray(respBulk("2-0"), respStrings("a", "b")), respArray(respBulk("1-0"), respStrings("c", "d"))), "XRANGE", "k", "-", "+", "COUNT", "21")},
	} {
		_, err := runScript(t, "read", `{"key":"k","type":"`+tc.typ+`"}`, step("+"+tc.typ+"\r\n", "TYPE", "k"), tc.p)
		assertFailure(t, err, tc.reason)
	}
	_, err := runScript(t, "inspect", `{"key":"k"}`, step("+string\r\n", "TYPE", "k"), step(":-3\r\n", "PTTL", "k"))
	assertFailure(t, err, "protocol")
	_, err = runScript(t, "count", "", step(":-1\r\n", "DBSIZE"))
	assertFailure(t, err, "protocol")
}

func TestRedisRunConfigAndTopologyWarning(t *testing.T) {
	ep := tcpScript(t, step("+OK\r\n", "AUTH", "reader", "fixture"), step("-NOPERM denied\r\n", "INFO", "SERVER"),
		step("-NOPERM denied\r\n", "CLIENT", "NO-TOUCH", "ON"), step(":1\r\n", "DBSIZE"))
	o := result.Options{Command: "count", Target: &config.Target{Engine: "redis", Database: "0"},
		Connection: &config.Connection{Engine: "redis", URIEnv: "TEST_URI"},
		Env:        &config.Env{File: map[string]string{"TEST_URI": "redis://reader:fixture@" + ep.Host + ":" + ep.Port + "/0"}}}
	r, err := Run(context.Background(), o, nil)
	if err != nil || len(r.Warnings) != 1 || r.Warnings[0] != topologyWarning {
		t.Fatalf("plain reader count = %v, %v", r, err)
	}
	o.Target.Database = "07"
	_, err = Run(context.Background(), o, nil)
	var w *werr.Error
	if !errors.As(err, &w) || w.Code != "CONFIG_ERROR" {
		t.Fatalf("invalid target index = %v", err)
	}
	o.Target.Database = "0"
	o.Env.HasCaller = true
	o.Env.Caller = map[string]string{"TEST_URI": ""}
	_, err = Run(context.Background(), o, nil)
	if !errors.As(err, &w) || w.Code != "CONFIG_ERROR" {
		t.Fatalf("empty private override = %v", err)
	}
	o.Env.Caller["TEST_URI"] = "postgres://secret"
	_, err = Run(context.Background(), o, nil)
	assertFailure(t, err, "uri")
}

func TestRedisEmptyExclusiveStreamBound(t *testing.T) {
	for _, request := range []string{
		`{"key":"k","type":"stream","position":{"after":"18446744073709551615-18446744073709551615"}}`,
		`{"key":"k","type":"stream","reverse":true,"position":{"before":"0-0"}}`,
	} {
		r, err := runScript(t, "read", request, step("+stream\r\n", "TYPE", "k"), step(":-1\r\n", "PTTL", "k"))
		if err != nil || len(r.Rows) != 0 {
			t.Fatalf("stream boundary returned %v, %v", r, err)
		}
		expectPosition(t, r, 0, "null", false)
	}
	_, err := runScript(t, "read", `{"key":"k","type":"stream","position":{"after":"2-0"}}`,
		step("+stream\r\n", "TYPE", "k"), step("-ERR invalid start ID for the interval\r\n", "XRANGE", "k", "2-1", "+", "COUNT", "21"))
	assertFailure(t, err, "server")
}
