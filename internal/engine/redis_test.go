package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/redis"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

func objectField(o *jsv.Object, name string) *jsv.Object {
	v, _ := o.Get(name)
	obj, _ := v.(*jsv.Object)
	return obj
}

func TestRedisEngineFormsPreflight(t *testing.T) {
	cfg := config.Empty()
	for _, engine := range []string{"redis", "mongo", "postgres"} {
		cfg.Connections.Set(engine, jsv.Obj("engine", engine, "uri_env", "FIXTURE_URI"))
		cfg.Targets.Set(engine, jsv.Obj("connection", engine, "database", "0", "environment", "local", "shared_with", []any{}))
	}
	for _, tc := range []struct {
		args          []string
		code, message string
	}{
		{[]string{"sql", "redis", "--file", "ignore", "--params-file", "ignore"}, "INVALID_INPUT", "This command is not supported on Redis targets."},
		{[]string{"find", "redis", "c", "--file", "ignore"}, "INVALID_INPUT", "This command is not supported on Redis targets."},
		{[]string{"aggregate", "redis", "c", "--file", "ignore"}, "INVALID_INPUT", "This command is not supported on Redis targets."},
		{[]string{"explain", "redis", "--file", "ignore"}, "INVALID_INPUT", "This command is not supported on Redis targets."},
		{[]string{"list", "redis", "--all", "--file", "ignore"}, "INVALID_INPUT", "Redis list does not accept --all."},
		{[]string{"inspect", "redis", "--sample", "2", "--file", "ignore"}, "INVALID_INPUT", "Redis inspect does not accept --sample."},
		{[]string{"inspect", "redis", "k", "--file", "ignore"}, "INVALID_INPUT", "Provide a Redis key position or --file, one only."},
		{[]string{"count", "redis", "k", "--file", "ignore"}, "INVALID_INPUT", "Provide a Redis key position or --file, one only."},
		{[]string{"inspect", "redis"}, "INVALID_INPUT", "Redis inspect requires a key position or --file."},
		{[]string{"read", "redis"}, "INVALID_INPUT", "This command requires --file."},
		{[]string{"read", "mongo", "--file", "ignore"}, "INVALID_INPUT", "This command requires a Redis target."},
		{[]string{"read", "postgres", "--file", "ignore"}, "INVALID_INPUT", "This command requires a Redis target."},
		{[]string{"list", "mongo", "--file", "ignore"}, "USAGE", "Unsupported or repeated command flag. Use --help."},
		{[]string{"list", "postgres", "--file", "ignore"}, "USAGE", "Unsupported or repeated command flag. Use --help."},
		{[]string{"inspect", "mongo", "--file", "ignore"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"inspect", "postgres", "--file", "ignore"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"count", "mongo", "--file", "ignore"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"count", "postgres"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"count", "mongo", "c"}, "INVALID_INPUT", "This command requires --file."},
		{[]string{"count", "postgres", "c", "--file", "ignore"}, "INVALID_INPUT", "This command requires a Mongo target."},
		{[]string{"sql", "mongo", "--file", "ignore"}, "INVALID_INPUT", "SQL and params files require a PostgreSQL target."},
		{[]string{"explain", "postgres", "c", "--file", "ignore"}, "INVALID_INPUT", "PostgreSQL explain does not accept a collection."},
		{[]string{"count", "unknown"}, "UNKNOWN_TARGET", "Unknown target alias. Run db-work targets."},
		{[]string{"list", "redis", "--file", "ignore", "--file", "again"}, "USAGE", "Unsupported or repeated command flag. Use --help."},
		{[]string{"read", "redis", "--file", "ignore", "--pagesize", "2"}, "USAGE", "Unsupported or repeated command flag. Use --help."},
		{[]string{"read", "redis", "extra", "--file", "ignore"}, "USAGE", "Incorrect positional arguments. Use --help."},
		{[]string{"inspect", "redis", "-key"}, "USAGE", "Unsupported short option. Use --help."},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			base := &config.Base{Config: cfg, Env: &config.Env{File: map[string]string{"FIXTURE_URI": "redis://127.0.0.1:1/03"}}}
			env := Execute(context.Background(), tc.args, func() (*config.Base, error) { return base, nil },
				func(string, string) (string, error) { t.Fatal("preflight opened a request file"); return "", nil }, true)
			got := objectField(env, "error")
			if got.Str("code") != tc.code || got.Str("message") != tc.message {
				t.Fatalf("error = %s, want %s %s", jsv.Marshal(got), tc.code, tc.message)
			}
		})
	}
	base := &config.Base{Config: cfg, Env: &config.Env{}}
	bad := Execute(context.Background(), []string{"read", "redis", "--file", "ignore"}, func() (*config.Base, error) { return base, nil },
		func(string, string) (string, error) {
			return `{"key":"k","type":"stream","position":{"offset":0}}`, nil
		}, true)
	if e := objectField(bad, "error"); e.Str("code") != "INVALID_INPUT" || !strings.Contains(e.Str("message"), "Redis stream position") {
		t.Fatalf("invalid Redis request passed resolver: %s", jsv.Marshal(bad))
	}
}

func TestRedisHelpVariants(t *testing.T) {
	const tail = "\nAll commands support --help and --json. Input files may be - for stdin (only one stdin file per invocation). Run db-work guide for the workflow."
	for cmd, want := range map[string]string{
		"list":    "db-work list TARGET [--all] [--json]\ndb-work list TARGET [--file scan.json] [--db N] [--json]",
		"inspect": "db-work inspect TARGET OBJECT [--sample 2] [--file filter-or-projection.json] [--json]\ndb-work inspect TARGET KEY [--db N] [--json]\ndb-work inspect TARGET --file key.json [--db N] [--json]",
		"count":   "db-work count TARGET COLLECTION --file filter.json [--json]\ndb-work count TARGET [KEY] [--db N] [--json]\ndb-work count TARGET --file key.json [--db N] [--json]",
		"read":    "db-work read TARGET --file read.json [--db N] [--max-text N] [--json]",
		"doctor":  "db-work doctor TARGET [--json]",
		"guide":   "db-work guide [setup|mongo|postgres|redis|output|safety|recipes|shells|starter|agents]",
	} {
		env := Execute(context.Background(), []string{cmd, "--help", "--json"}, nil, nil, true)
		rows, _ := env.Get("rows")
		if got := rows.([]any)[0].(*jsv.Object).Str("help"); got != want+tail {
			t.Fatalf("%s help = %q", cmd, got)
		}
	}
	errEnv := Execute(context.Background(), []string{"guide", "unknown"}, nil, nil, true)
	if got := objectField(errEnv, "error").Str("message"); got != "Unknown guide topic. Use setup, mongo, postgres, redis, output, safety, recipes, shells, starter or agents." {
		t.Fatalf("unknown guide topic = %q", got)
	}
}

func TestRedisSafeError(t *testing.T) {
	wrong := &redis.Failure{Code: "DATABASE_ERROR", Reason: "wrongtype"}
	for _, tc := range []struct {
		err    error
		detail bool
	}{
		{wrong, false}, {&result.CallerError{Err: wrong}, true},
		{&result.CallerError{Err: &redis.Failure{Code: "DATABASE_ERROR", Reason: "server"}}, false},
	} {
		e := SafeError(tc.err, true)
		if e.Str("error_class") != "Error" || e.Str("message") != msgDatabase || e.Has("driver_code") || e.Has("driver_code_name") || e.Has("detail") != tc.detail {
			t.Fatalf("unsafe error: %s", jsv.Marshal(e))
		}
		if SafeError(tc.err, false).Has("detail") {
			t.Fatal("a remote error included detail")
		}
		if tc.detail && objectField(e, "detail").Str("message") != "The key has a different type than the requested read." {
			t.Fatalf("wrong detail: %s", jsv.Marshal(e))
		}
	}
	for _, tc := range []struct{ code, reason, message string }{
		{"ACCESS_DENIED", "access", msgAccess}, {"TIMEOUT", "timeout", msgTimeout},
		{"CONNECTION_FAILED", "connect", msgConnection},
		{"CONNECTION_FAILED", "cancelled", "Redis operation was cancelled."},
		{"CONNECTION_CONFIG", "uri", "Invalid private Redis connection URI."},
		{"CONNECTION_CONFIG", "tls", "Cannot verify or establish Redis TLS. Check the host and trusted certificates."},
		{"DATABASE_UNAVAILABLE", "database", "The configured Redis database index is unavailable."},
		{"SERVER_COMPATIBILITY", "version", "This Redis server version is not supported. db-work supports Redis 6.0 or newer and Valkey 7.2 or newer."},
		{"SERVER_COMPATIBILITY", "topology", "Only a standalone Redis endpoint is supported."},
		{"SERVER_COMPATIBILITY", "acl", "This server must support Redis ACL identities."},
		{"SERVER_COMPATIBILITY", "feature", "This Redis feature is not supported."},
		{"OBJECT_NOT_FOUND", "missing", "Redis key was not found in the selected database."},
		{"DATABASE_ERROR", "protocol", "Redis returned an invalid reply."},
		{"DATABASE_ERROR", "limit", "Redis reply exceeds a read limit. Request fewer elements, a shorter range or a narrower prefix."},
	} {
		e := SafeError(&redis.Failure{Code: tc.code, Reason: tc.reason}, true)
		if e.Str("code") != tc.code || e.Str("message") != tc.message || e.Str("error_class") != "Error" || len(e.Keys()) != 3 {
			t.Fatalf("%s redis mapping = %s", tc.reason, jsv.Marshal(e))
		}
	}
}

var redisTarget = &config.Target{Alias: "cache", Engine: "redis", Database: "0", Environment: "local"}

func TestRedisEnvelopeBudgetAndContinuation(t *testing.T) {
	large := redis.Bytes(strings.Repeat("x", 600000))
	for _, tc := range []struct {
		cmd, field string
		position   *jsv.Object
	}{
		{"list", "key", jsv.Obj("cursor", "18446744073709551615", "skip", 4096)},
		{"read", "value", jsv.Obj("offset", 9999)},
		{"read", "member", jsv.Obj("offset", 9999)},
		{"read", "field", jsv.Obj("after", "18446744073709551615-18446744073709551615")},
		{"read", "field", jsv.Obj("before", "18446744073709551615-18446744073709551615")},
	} {
		r := &result.Result{
			Rows:     []any{jsv.Obj(tc.field, large), jsv.Obj(tc.field, large)},
			Pagesize: result.Int(2), Meta: jsv.Obj("has_more", false),
			NextPosition: func(n int) (*jsv.Object, bool) {
				if n == 1 {
					return tc.position, true
				}
				return nil, false
			},
		}
		env := ResultEnvelope(tc.cmd, redisTarget, r, 0, 0)
		meta := objectField(env, "meta")
		n, _ := env.Get("count")
		hasMore, _ := meta.Get("has_more")
		truncated, _ := meta.Get("truncated")
		next, _ := env.Get("next")
		if n != 1.0 || meta.Str("truncation_reason") != "byte_budget" || hasMore != true || truncated != true ||
			string(jsv.Marshal(objectField(meta, "next_position"))) != string(jsv.Marshal(tc.position)) ||
			string(jsv.Marshal(next)) != `["Keep the request and replace position with meta.next_position."]` ||
			len(jsv.Marshal(env)) > ByteBudget {
			t.Fatalf("wrong %s continuation: count %v, meta %s, next %s", tc.field, n, jsv.Marshal(meta), jsv.Marshal(next))
		}
	}

	probe := &result.Result{Rows: []any{jsv.Obj("key", redis.Bytes("k"))}, Pagesize: result.Int(20),
		NextPosition: func(n int) (*jsv.Object, bool) { return nil, n == 0 }}
	env := ResultEnvelope("list", redisTarget, probe, 0, 0)
	// serialized_row_bytes grows from two digits (13) to seven at the boundary.
	fits := ByteBudget - len(jsv.Marshal(env)) + 1 - 5
	for _, tc := range []struct {
		bytes  int
		count  float64
		reason string
	}{
		{fits, 1, ""}, {fits + 1, 0, "oversized_document"},
	} {
		r := &result.Result{Rows: []any{jsv.Obj("key", redis.Bytes(strings.Repeat("k", tc.bytes)))}, Pagesize: result.Int(20),
			NextPosition: func(n int) (*jsv.Object, bool) { return nil, n == 0 }}
		env := ResultEnvelope("list", redisTarget, r, 0, 0)
		meta := objectField(env, "meta")
		count, _ := env.Get("count")
		pos, _ := meta.Get("next_position")
		if count != tc.count || meta.Str("truncation_reason") != tc.reason || string(jsv.Marshal(pos)) != "null" ||
			len(jsv.Marshal(env)) > ByteBudget {
			t.Fatalf("exact boundary %d: count %v, meta %s", tc.bytes, count, jsv.Marshal(meta))
		}
		if tc.reason != "" {
			next, _ := env.Get("next")
			if string(jsv.Marshal(next)) != `["Retry the same position with a shorter range, a narrower prefix or --max-text where supported."]` {
				t.Fatalf("retry hint = %s", jsv.Marshal(next))
			}
		}
	}
}

func TestRedisEnvelopeShorteningAndMetadata(t *testing.T) {
	large := redis.Bytes(strings.Repeat("\xff", 900000))
	r := &result.Result{Rows: []any{jsv.Obj("id", "18446744073709551615-0",
		"fields", []any{jsv.Obj("field", redis.Bytes("\x00\xff"), "value", large), "structure"})},
		Pagesize: result.Int(1), NextPosition: func(int) (*jsv.Object, bool) { return nil, false }}
	env := ResultEnvelope("read", redisTarget, r, 0, 100)
	rows, _ := env.Get("rows")
	meta := objectField(env, "meta")
	shortened, _ := meta.Get("shortened_values")
	rowBytes, _ := meta.Get("serialized_row_bytes")
	want := `[{"id":"18446744073709551615-0","fields":[{"field":{"base64":"AP8="},"value":{"db_work_shortened":{"type":"binary","length":900000}}},"structure"]}]`
	if string(jsv.Marshal(rows)) != want || shortened != 1.0 || rowBytes != float64(len(want)) {
		t.Fatalf("shortened rows = %s, metadata %s", jsv.Marshal(rows), jsv.Marshal(meta))
	}

	r = &result.Result{Rows: []any{jsv.Obj("member", redis.Bytes(strings.Repeat("x", 130))),
		jsv.Obj("member", redis.Bytes(strings.Repeat("x", 150)), "structure", strings.Repeat("m", ByteBudget))},
		Pagesize: result.Int(20), NextPosition: func(n int) (*jsv.Object, bool) { return jsv.Obj("offset", n), n < 2 }}
	env = ResultEnvelope("read", redisTarget, r, 1, 100)
	meta = objectField(env, "meta")
	shortened, _ = meta.Get("shortened_values")
	if shortened != 1.0 || meta.Str("truncation_reason") != "byte_budget" {
		t.Fatalf("discarded shortened value was counted: %s", jsv.Marshal(meta))
	}

	tgt := *redisTarget
	tgt.SharedWith = []string{strings.Repeat("\x00", ByteBudget/4)}
	env = ResultEnvelope("read", &tgt, r, 0, 100)
	meta = objectField(env, "meta")
	target, _ := env.Get("target")
	pos, _ := meta.Get("next_position")
	if target != nil || meta.Str("truncation_reason") != "metadata_byte_budget" || pos != nil ||
		len(jsv.Marshal(env)) > ByteBudget || objectField(env, "error") != nil {
		t.Fatalf("metadata fallback: %s", jsv.Marshal(env))
	}
	env = ErrorEnvelope("read", &tgt, werr.Input("fixture"), 0, false)
	if len(jsv.Marshal(env)) > ByteBudget || objectField(env, "error").Str("code") != "INVALID_INPUT" {
		t.Fatal("large target obscured the read error")
	}
}
