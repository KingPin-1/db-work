package store

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KingPin-1/db-work/internal/jsv"
)

const (
	testRedisURI       = "rediss://reader:fixture%40pw+@cache.test:6380/3"
	redisRemoteMessage = "This Redis URI is not allowed from another computer."
	redisUnknownACL    = "Redis write permissions could not be determined. Check this account's ACL rules with the database owner."
	redisEviction      = "Reads may update Redis eviction metadata because CLIENT NO-TOUCH is unavailable to this connection."
)

func redisTarget(alias string) *jsv.Object {
	return jsv.Obj("alias", alias, "engine", "redis", "database", "3", "environment", "local", "uri", testRedisURI)
}

func redisExport(entries ...any) *jsv.Object {
	return jsv.Obj("db_work_export", 1.0, "targets", entries)
}

func objectField(o *jsv.Object, key string) *jsv.Object {
	v, _ := o.Get(key)
	nested, _ := v.(*jsv.Object)
	return nested
}

func arrayField(o *jsv.Object, key string) []any {
	v, _ := o.Get(key)
	items, _ := v.([]any)
	return items
}

func entryAt(t *testing.T, items []any, index int) *jsv.Object {
	t.Helper()
	if len(items) <= index {
		t.Fatalf("missing entry %d", index)
	}
	o, ok := items[index].(*jsv.Object)
	if !ok {
		t.Fatalf("entry %d is not an object", index)
	}
	return o
}

func wantRedisError(t *testing.T, err error, code, message string) {
	t.Helper()
	if err == nil || err.Error() != code+": "+message {
		t.Fatalf("expected %s with fixed message, got %v", code, err)
	}
}

func TestRedisStoreValidation(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for _, input := range []any{nil, 3.0, "", "03", "+3", "-1", "3 ", "2147483648"} {
		entry := redisTarget("cache").Set("database", input)
		_, err := s.Save(ctx, entry, SaveOptions{AllowEnv: true})
		wantRedisError(t, err, "INVALID_INPUT", redisDatabaseMessage)
		_, err = s.TestDraft(ctx, entry, true)
		wantRedisError(t, err, "INVALID_INPUT", redisDatabaseMessage)
		file := redisExport(entry)
		preview, err := s.ImportPreview(file, true)
		if err != nil || entryAt(t, preview, 0).Str("kind") != "invalid" {
			t.Fatalf("invalid index preview: %v", err)
		}
		result, err := s.Import(ctx, file, ImportOptions{AllowEnv: true})
		if err != nil || entryAt(t, arrayField(result, "results"), 0).Str("message") != redisDatabaseMessage {
			t.Fatalf("invalid index import: %v", err)
		}
	}
	for _, input := range []any{nil, 42.0, "", "redis://host/01", "redis://reader:p%Q1@host/0", "redis://host/?", "rediss://host/#", " redis://host/0", "redis://host/2147483648"} {
		entry := redisTarget("cache").Set("uri", input)
		_, err := s.Save(ctx, entry, SaveOptions{AllowEnv: true})
		wantRedisError(t, err, "INVALID_INPUT", "Invalid private Redis connection URI.")
		_, err = s.TestDraft(ctx, entry, true)
		wantRedisError(t, err, "INVALID_INPUT", "Invalid private Redis connection URI.")
		preview, err := s.ImportPreview(redisExport(entry), true)
		if err != nil || entryAt(t, preview, 0).Str("kind") != "invalid" {
			t.Fatalf("invalid URI preview: %v", err)
		}
		result, err := s.Import(ctx, redisExport(entry), ImportOptions{AllowEnv: true})
		if err != nil || entryAt(t, arrayField(result, "results"), 0).Str("message") != "Invalid private Redis connection URI." {
			t.Fatalf("invalid URI import: %v", err)
		}
	}
	bound := redisTarget("bound").Set("database", "2147483647").Set("uri", "redis://cache.test")
	if _, err := s.Save(ctx, bound, SaveOptions{AllowEnv: true}); err != nil {
		t.Fatalf("largest canonical index: %v", err)
	}
}

func TestRedisStoreRemoteValidation(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for _, engine := range []string{"redis", "postgres", "mongo"} {
		for _, uri := range []string{
			"rediss://reader:credential-marker@host/0?tlsCertificateKeyFile_marker=secret",
			"redis://host/01", "REDIS://host/0", "redis://host/0;", "redis://host/#",
		} {
			entry := redisTarget("cache").Set("engine", engine).Set("uri", uri)
			_, err := s.Save(ctx, entry, SaveOptions{})
			wantRedisError(t, err, "FORBIDDEN", redisRemoteMessage)
			_, err = s.TestDraft(ctx, entry, false)
			wantRedisError(t, err, "FORBIDDEN", redisRemoteMessage)
			file := redisExport(entry)
			preview, err := s.ImportPreview(file, false)
			if err != nil {
				t.Fatal(err)
			}
			row := entryAt(t, preview, 0)
			if changes := arrayField(row, "changes"); row.Str("kind") != "invalid" || len(changes) != 1 || changes[0] != redisRemoteMessage {
				t.Fatal("remote preview did not use the fixed Redis URI policy message")
			}
			result, err := s.Import(ctx, file, ImportOptions{})
			if err != nil {
				t.Fatal(err)
			}
			row = entryAt(t, arrayField(result, "results"), 0)
			if row.Str("result") != "failed" || row.Str("message") != redisRemoteMessage {
				t.Fatal("remote import did not use the fixed Redis URI policy message")
			}
		}
	}
	mismatch := redisTarget("cache").Set("engine", "postgres")
	_, err := s.Save(ctx, mismatch, SaveOptions{})
	wantRedisError(t, err, "INVALID_INPUT", "URI must match the selected engine.")

	entry := redisTarget("cache").Set("uri_env", "CACHE_URI")
	entry.Delete("uri")
	_, err = s.Save(ctx, entry, SaveOptions{})
	const envDenied = "Remote browsers can add connections with a URI only. Use an environment variable on the computer running db-work."
	wantRedisError(t, err, "FORBIDDEN", envDenied)
	_, err = s.TestDraft(ctx, entry, false)
	wantRedisError(t, err, "FORBIDDEN", envDenied)
	result, err := s.Import(ctx, redisExport(entry), ImportOptions{})
	if err != nil || entryAt(t, arrayField(result, "results"), 0).Str("message") != envDenied {
		t.Fatalf("remote import of an env key: %v", err)
	}
	preview, err := s.ImportPreview(redisExport(entry), false)
	if err != nil || entryAt(t, preview, 0).Str("kind") != "invalid" {
		t.Fatalf("remote preview of an env key: %v", err)
	}
}

func TestRedisStoreImportExport(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	saved := redisTarget("cache").Set("disabled", true)
	missing := redisTarget("missing").Set("uri_env", "FIXTURE_CACHE_URI")
	missing.Delete("uri")
	file := redisExport(saved, missing)
	preview, err := s.ImportPreview(file, true)
	if err != nil || entryAt(t, preview, 0).Str("kind") != "new" || entryAt(t, preview, 1).Str("kind") != "nocred" {
		t.Fatalf("import preview kinds: %v", err)
	}
	result, err := s.Import(ctx, file, ImportOptions{AllowEnv: true})
	if err != nil || entryAt(t, arrayField(result, "results"), 0).Str("result") != "imported" ||
		entryAt(t, arrayField(result, "results"), 1).Str("needs_env") != "FIXTURE_CACHE_URI" || !s.disabledSet()["cache"] {
		t.Fatalf("import result or disabled state: %v", err)
	}
	copied, err := s.URI("cache")
	if err != nil || copied.Str("uri") != testRedisURI {
		t.Fatalf("copy URI differs from original: %v", err)
	}
	exported, missingAliases, err := s.Export(nil)
	if err != nil || len(missingAliases) != 1 || missingAliases[0] != "missing" {
		t.Fatalf("export missing credentials: %v", err)
	}
	out := entryAt(t, arrayField(exported, "targets"), 0)
	if out.Str("uri") != testRedisURI || out.Str("database") != "3" {
		t.Fatal("export did not preserve the URI and target database separately")
	}
	copyStore := open(t)
	if _, err := copyStore.Import(ctx, exported, ImportOptions{AllowEnv: true}); err != nil {
		t.Fatal(err)
	}
	roundTrip, _, err := copyStore.Export(nil)
	if err != nil || string(jsv.Marshal(arrayField(roundTrip, "targets"))) != string(jsv.Marshal(arrayField(exported, "targets"))) {
		t.Fatalf("connections changed on import/export round trip: %v", err)
	}
	if preview, err := s.ImportPreview(file, true); err != nil || entryAt(t, preview, 0).Str("kind") != "same" {
		t.Fatalf("same target preview: %v", err)
	}
	changed := redisTarget("cache").Set("database", "4").Set("uri", "redis://different-user:other-password@other.host:6381/4")
	preview, err = s.ImportPreview(redisExport(changed), true)
	if err != nil {
		t.Fatal(err)
	}
	changes := arrayField(entryAt(t, preview, 0), "changes")
	want := []any{"Database index differs", "Different URI: host, user, TLS, database index in URI, credentials", "Enabled in the file"}
	if string(jsv.Marshal(changes)) != string(jsv.Marshal(want)) {
		t.Fatal("Redis URI differences should be labels only")
	}
	first, err := s.ImportPreview(redisExport(saved), false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ImportPreview(redisExport(saved.Clone().Set("uri", "redis://other.host")), false)
	if err != nil || string(jsv.Marshal(first)) != string(jsv.Marshal(second)) || !strings.Contains(string(jsv.Marshal(first)), "URI not compared from another computer") {
		t.Fatalf("remote preview compared private credentials: %v", err)
	}
	replacement := redisExport(changed)
	res, err := s.Import(ctx, replacement, ImportOptions{AllowEnv: true})
	if err != nil || entryAt(t, arrayField(res, "results"), 0).Str("result") != "skipped" {
		t.Fatalf("existing target import skip: %v", err)
	}
	for _, keepDisabled := range []bool{true, false} {
		res, err := s.Import(ctx, replacement, ImportOptions{AllowEnv: true, Replace: true, KeepDisabled: keepDisabled})
		if err != nil || entryAt(t, arrayField(res, "results"), 0).Str("result") != "replaced" || s.disabledSet()["cache"] != keepDisabled {
			t.Fatalf("replace with keep disabled %t: %v", keepDisabled, err)
		}
	}
}

func redisPeer(t *testing.T, response func([]string) string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			serveRedisPeer(conn, response)
			conn.Close()
		}
	}()
	return listener.Addr().String()
}

func serveRedisPeer(conn net.Conn, response func([]string) string) {
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	r := bufio.NewReader(conn)
	readSize := func(prefix byte) (int, bool) {
		line, err := r.ReadString('\n')
		if err != nil || len(line) < 4 || line[0] != prefix {
			return 0, false
		}
		size, err := strconv.Atoi(strings.TrimSuffix(line[1:], "\r\n"))
		return size, err == nil && size >= 0 && size <= 65536
	}
	for {
		count, ok := readSize('*')
		if !ok || count < 1 || count > 16 {
			return
		}
		args := make([]string, count)
		for i := range args {
			size, ok := readSize('$')
			if !ok {
				return
			}
			bytes := make([]byte, size+2)
			if _, err := io.ReadFull(r, bytes); err != nil {
				return
			}
			args[i] = string(bytes[:size])
		}
		if _, err := io.WriteString(conn, response(args)); err != nil {
			return
		}
	}
}

func redisBulk(s string) string { return fmt.Sprintf("$%d\r\n%s\r\n", len(s), s) }

func redisDoctorReply(args []string) string {
	switch args[0] {
	case "AUTH":
		if args[len(args)-1] == "reject-credential" {
			return "-WRONGPASS unsafe-raw-error-marker\r\n"
		}
		return "+OK\r\n"
	case "INFO":
		return redisBulk("server_name:valkey\r\nvalkey_version:8.1.1\r\nredis_version:7.2.4\r\nserver_mode:standalone\r\n")
	case "SELECT":
		if len(args) == 2 && args[1] == "3" {
			return "+OK\r\n"
		}
		return "-ERR DB index is out of range\r\n"
	case "CLIENT":
		return "-NOPERM unsafe-no-touch-marker\r\n"
	case "ACL":
		switch args[1] {
		case "WHOAMI":
			return redisBulk("fixture-reader")
		case "GETUSER":
			return "*8\r\n" + redisBulk("flags") + "*1\r\n" + redisBulk("on") +
				redisBulk("commands") + redisBulk("-@all +getrange") +
				redisBulk("passwords") + "*1\r\n" + redisBulk("private-acl-hash-marker") +
				redisBulk("keys") + redisBulk("~private-pattern-marker")
		case "DRYRUN":
			return redisBulk("private-probe-denial-marker")
		}
	}
	return "-ERR unexpected fixture command\r\n"
}

func TestRedisStoreDraftEditAndHistory(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	startedRead := make(chan struct{}, 1)
	releaseRead := make(chan struct{})
	resumeRead := sync.OnceFunc(func() { close(releaseRead) })
	defer resumeRead()
	host := redisPeer(t, func(args []string) string {
		switch args[0] {
		case "TYPE":
			return "+string\r\n"
		case "GETRANGE":
			startedRead <- struct{}{}
			select {
			case <-releaseRead:
			case <-time.After(2 * time.Second):
			}
			return redisBulk("private-value-marker")
		default:
			return redisDoctorReply(args)
		}
	})
	uri := "redis://fixture-reader:fixture%40pw+@" + host + "/3"
	badURI := "redis://fixture-reader:reject-credential@" + host + "/3"
	s.Process = func(key string) (string, bool) { return uri, key == "FIXTURE_CACHE_URI" }
	literal := redisTarget("cache").Set("uri", uri)
	draftEnv := jsv.Obj("DB_WORK_DRAFT_URI", badURI, "FIXTURE_CACHE_URI", badURI)
	draft, err := s.TestDraft(ctx, literal.Clone().Set("env", draftEnv), false)
	if err != nil || objectField(draft, "check").Str("server") != "Valkey 8.1.1" {
		t.Fatalf("remote literal draft check: %v", err)
	}
	viaEnv := redisTarget("env-cache").Set("uri_env", "FIXTURE_CACHE_URI")
	viaEnv.Delete("uri")
	draft, err = s.TestDraft(ctx, viaEnv, true)
	if err != nil || objectField(draft, "check").Str("identity") != "fixture-reader" {
		t.Fatalf("env draft check: %v", err)
	}
	if _, err := s.Save(ctx, viaEnv, SaveOptions{AllowEnv: true, Test: true}); err != nil {
		t.Fatal(err)
	}
	storedEnv := viaEnv.Clone().Set("env", draftEnv)
	storedEnv.Delete("uri_env")
	draft, err = s.TestDraft(ctx, storedEnv, false)
	if err != nil || objectField(draft, "check").Str("server") != "Valkey 8.1.1" {
		t.Fatalf("remote configured alias draft: %v", err)
	}
	draft, err = s.TestDraft(ctx, storedEnv, true)
	if err != nil || objectField(draft, "error").Str("code") != "ACCESS_DENIED" {
		t.Fatalf("local caller override should be used: %v", err)
	}
	history, err := s.History(nil)
	if err != nil || len(arrayField(history, "rows")) != 0 {
		t.Fatalf("draft tests or env setup recorded history: %v", err)
	}
	if _, err := s.Save(ctx, literal, SaveOptions{Test: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := s.rowValue("cache")
	savedView, err := s.TargetsView("cache", true)
	if err != nil {
		t.Fatal(err)
	}
	view := entryAt(t, savedView, 0)
	check := objectField(view, "last_check")
	if view.Str("host") != host || check.Str("outcome") != "ok" || check.Str("acl_assessment") != "limited_rules" {
		t.Fatal("saved connection lacks the validated host and persistent check")
	}
	variant := literal.Clone().Set("edit", true).Set("uri", badURI)
	_, err = s.Save(ctx, variant, SaveOptions{AllowEnv: true, Test: true})
	if err == nil || !strings.HasPrefix(err.Error(), "ACCESS_DENIED: ") {
		t.Fatalf("bad credential edit did not fail: %v", err)
	}
	if after, _ := s.rowValue("cache"); after != before {
		t.Fatal("failed test changed saved data")
	}
	savedView, err = s.TargetsView("cache", true)
	if err != nil || string(jsv.Marshal(objectField(entryAt(t, savedView, 0), "last_check"))) != string(jsv.Marshal(check)) {
		t.Fatalf("failed edit replaced last check: %v", err)
	}
	if _, err := s.SetDisabled("cache", true); err != nil {
		t.Fatal(err)
	}
	keep := variant.Clone().Set("environment", "beta")
	keep.Delete("uri")
	if _, err := s.Save(ctx, keep, SaveOptions{Test: true}); err != nil || !s.disabledSet()["cache"] {
		t.Fatalf("edit without new credentials on a disabled target: %v", err)
	}
	after, _ := s.rowValue("cache")
	beforeVal, _ := jsv.Parse(before)
	afterVal, _ := jsv.Parse(after)
	oldRow := beforeVal.(*jsv.Object)
	newRow := afterVal.(*jsv.Object)
	oldTime, _ := oldRow.Get("created")
	newTime, _ := newRow.Get("created")
	if oldRow.Str("id") == "" || newRow.Str("id") != oldRow.Str("id") || oldTime != newTime || newRow.Str("uri") != uri {
		t.Fatal("credential-free edit changed the saved URI, ID or creation time")
	}
	wantRedisError(t, s.saveIfUnchanged(ctx, "cache", before, true, before), "INVALID_INPUT", "Target changed during setup. Refresh and retry.")

	runRead := func(alias string) (*jsv.Object, error) {
		return s.Run(ctx, []string{"read", alias, "--file", "-"}, s.AgentConfig,
			func(string, string) (string, error) {
				return "{\"key\":\"private-key-marker\",\"type\":\"string\"}", nil
			}, false, true)
	}
	disabled, err := runRead("cache")
	if err != nil || objectField(disabled, "error").Str("code") != "TARGET_DISABLED" {
		t.Fatalf("disabled alias outcome: %v", err)
	}
	unknown, err := runRead("private-unknown-alias-marker")
	if err != nil || objectField(unknown, "error").Str("code") != "UNKNOWN_TARGET" {
		t.Fatalf("unknown alias outcome: %v", err)
	}
	if _, err := s.SetDisabled("cache", false); err != nil {
		t.Fatal(err)
	}
	type readResult struct {
		result *jsv.Object
		err    error
	}
	resultCh := make(chan readResult, 1)
	go func() {
		result, err := runRead("cache")
		resultCh <- readResult{result, err}
	}()
	select {
	case <-startedRead:
	case res := <-resultCh:
		t.Fatalf("read did not reach the peer: %v (%s)", res.err, objectField(res.result, "error").Str("code"))
	case <-time.After(2 * time.Second):
		t.Fatal("read did not start")
	}
	history, err = s.History(url.Values{"command": {"read"}})
	if err != nil {
		t.Fatal(err)
	}
	rows := arrayField(history, "rows")
	for i, want := range [][2]string{{"cache", "running"}, {"", "UNKNOWN_TARGET"}, {"cache", "TARGET_DISABLED"}} {
		row := entryAt(t, rows, i)
		if row.Str("target") != want[0] || row.Str("outcome") != want[1] {
			t.Fatalf("history row %d has wrong target or outcome", i)
		}
	}
	resumeRead()
	res := <-resultCh
	if ok, _ := res.result.Get("ok"); res.err != nil || ok != true {
		t.Fatalf("read failed: %v (%s)", res.err, objectField(res.result, "error").Str("code"))
	}
	history, err = s.History(nil)
	if err != nil || entryAt(t, arrayField(history, "rows"), 0).Str("outcome") != "ok" {
		t.Fatalf("completed history row: %v", err)
	}
	s.Process = func(key string) (string, bool) { return badURI, key == "FIXTURE_CACHE_URI" }
	failed, err := s.Run(ctx, []string{"doctor", "env-cache"}, s.AgentConfig, nil, false, true)
	if err != nil || objectField(failed, "error").Str("code") != "ACCESS_DENIED" {
		t.Fatalf("failed saved check: %v", err)
	}
	failedView, err := s.TargetsView("env-cache", true)
	if err != nil {
		t.Fatal(err)
	}
	failedCheck := objectField(entryAt(t, failedView, 0), "last_check")
	if failedCheck.Str("outcome") != "ACCESS_DENIED" || objectField(failedCheck, "error").Has("detail") {
		t.Fatal("failed check was not saved with a safe error")
	}
	for _, data := range []any{draft, history, savedView, failedView} {
		str := string(jsv.Marshal(data))
		for _, marker := range []string{uri, "fixture%40pw", "reject-credential", "private-key-marker", "private-value-marker", "private-unknown-alias-marker", "private-acl-hash-marker", "private-pattern-marker", "private-probe-denial-marker", "unsafe-raw-error-marker"} {
			if strings.Contains(str, marker) {
				t.Fatal("draft, history or last check disclosed a private marker")
			}
		}
	}
}

func TestRedisStoreSafeHostAndCheckSummary(t *testing.T) {
	s := open(t)
	s.Process = func(string) (string, bool) { return "rediss://private-host-marker?tlsCAFile=/private", true }
	in := redisTarget("bad-env").Set("uri_env", "BAD_REDIS_URI")
	in.Delete("uri")
	if _, err := s.Save(context.Background(), in, SaveOptions{AllowEnv: true}); err != nil {
		t.Fatal(err)
	}
	view, err := s.TargetsView("", false)
	if err != nil {
		t.Fatal(err)
	}
	if v, has := entryAt(t, view, 0).Get("host"); !has || v != nil {
		t.Fatal("invalid resolved URI displayed a host")
	}
	target := jsv.Obj("engine", "redis")
	row := jsv.Obj("product", "Valkey", "version", "8.1.1", "identity", "reader",
		"acl_assessment", "unknown", "nopass", nil, "no_touch", false, "hashes", []any{"private-hash"})
	env := jsv.Obj("ok", true, "target", target, "rows", []any{row}, "warnings", []any{redisUnknownACL, redisEviction, "private-warning"})
	summary := CheckSummary(env)
	want := jsv.Obj("server", "Valkey 8.1.1", "identity", "reader", "roles", []any{}, "read_only", nil, "databases", nil,
		"acl_assessment", "unknown", "nopass", nil, "no_touch", false, "privileged", false, "warnings", []any{redisUnknownACL, redisEviction})
	if string(jsv.Marshal(summary)) != string(jsv.Marshal(want)) {
		t.Fatal("unknown ACL check shape or warnings differ")
	}
	for _, warnings := range [][]any{{elevatedNotesWarning}, {redisEviction}} {
		row.Set("acl_assessment", "write_or_admin").Set("identity", "bad identity").Set("version", "8.1.1 unsafe")
		if warnings[0] == elevatedNotesWarning {
			row.Set("acl_assessment", "unknown")
		}
		check := CheckSummary(env.Set("warnings", warnings))
		privileged, _ := check.Get("privileged")
		if privileged != true || check.Str("identity") != "" || check.Str("server") != "Valkey" {
			t.Fatal("privileged flag, identity or server is unsafe")
		}
	}
	failure := jsv.Obj("ok", false, "target", target, "error",
		jsv.Obj("code", "ACCESS_DENIED", "message", "Safe failure.", "detail", jsv.Obj("message", "private-error-detail")))
	got := CheckSummary(failure)
	if e := objectField(got, "error"); e.Str("code") != "ACCESS_DENIED" || e.Has("detail") || len(arrayField(got, "warnings")) != 0 {
		t.Fatal("failed check should contain the safe error and empty warnings")
	}
}
