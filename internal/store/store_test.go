package store

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/KingPin-1/db-work/internal/jsv"
)

func open(t *testing.T) *Store {
	s, err := Open(t.TempDir(), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func target(alias, database string, edit bool) *jsv.Object {
	return jsv.Obj("alias", alias, "engine", "postgres", "database", database, "environment", "local", "uri_env", "SOME_URI", "edit", edit)
}

// TestStaleEditFails runs two overlapping edits of one alias: the one whose snapshot is stale must
// fail instead of overwriting the other.
func TestStaleEditFails(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.Save(ctx, target("a", "d0", false), SaveOptions{AllowEnv: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := s.rowValue("a")
	if _, err := s.Save(ctx, target("a", "d1", true), SaveOptions{AllowEnv: true}); err != nil {
		t.Fatal(err)
	}
	// Replay the second edit's final step with the snapshot taken before the first edit.
	tx, _ := s.DB.Begin()
	var now string
	tx.QueryRow("SELECT value FROM targets WHERE alias=?", "a").Scan(&now)
	tx.Rollback()
	if now == before {
		t.Fatal("first edit did not change the row")
	}
	err := s.saveIfUnchanged(ctx, "a", before, true, `{"id":"x"}`)
	if err == nil || err.Error() != "INVALID_INPUT: Target changed during setup. Refresh and retry." {
		t.Fatalf("stale write: %v", err)
	}
	if v, _ := s.rowValue("a"); v != now {
		t.Fatal("stale write changed the row")
	}
	if err := s.saveIfUnchanged(ctx, "a", now, true, now); err != nil {
		t.Fatalf("current write: %v", err)
	}
}

func TestRemoteRules(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.Save(ctx, target("r", "d", false), SaveOptions{AllowEnv: false}); err == nil || err.Error() != "FORBIDDEN: Remote browsers can add connections with a URI only. Use an environment variable on the computer running db-work." {
		t.Fatalf("remote env key: %v", err)
	}
	for _, uri := range []string{"postgres://u@h/d?sslrootcert=/etc/x", "mongodb://h/?authMechanism=MONGODB-AWS", "mongodb://h/?tlsCertificateKeyFile=/k", "mongodb://h/?authMechanismProperties=x",
		"mongodb://h/?appName=a;authMechanism=MONGODB-AWS", "mongodb://h/?x=#&tlsCAFile=/home/u/secret", "mongodb://u:p?z@h/?authMechanism=GSSAPI", "mongodb://h/?authmechanism=%20gssapi"} {
		if err := checkRemoteURI(uri); err == nil {
			t.Errorf("%s accepted from a remote browser", uri)
		}
	}
	if err := checkRemoteURI("postgres://u:p@h/d?sslmode=require&application_name=x"); err != nil {
		t.Errorf("plain options refused: %v", err)
	}
}

// TestRemoteCannotOverrideCredentials: a caller environment in a dashboard request from another
// computer is ignored, so it cannot replace the URI that passed the remote check.
func TestRemoteCannotOverrideCredentials(t *testing.T) {
	s := open(t)
	in := jsv.Obj("engine", "postgres", "database", "d", "uri", "postgres://u:p@127.0.0.1:1/d",
		"env", jsv.Obj("DB_WORK_DRAFT_URI", "postgres://u:p@127.0.0.1:2/d?sslrootcert=/etc/passwd"))
	env, err := s.TestDraft(context.Background(), in, false)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := env.Get("error")
	if code := e.(*jsv.Object).Str("code"); code != "CONNECTION_FAILED" {
		t.Fatalf("draft test should use the checked URI: %s", jsv.Marshal(env))
	}
}

func TestRemoteImportPreviewHidesCredentials(t *testing.T) {
	s := open(t)
	if _, err := s.Import(context.Background(), jsv.Obj("db_work_export", 1.0, "targets", []any{jsv.Obj("alias", "a", "engine", "postgres", "database", "d", "environment", "local", "uri", "postgres://u:secret@h/d")}), ImportOptions{AllowEnv: true}); err != nil {
		t.Fatal(err)
	}
	file := jsv.Obj("db_work_export", 1.0, "targets", []any{jsv.Obj("alias", "a", "engine", "postgres", "database", "d", "environment", "local", "uri", "postgres://u:secret@h/d")})
	local, _ := s.ImportPreview(file, true)
	remote, _ := s.ImportPreview(file, false)
	if k, _ := local[0].(*jsv.Object).Get("kind"); k != "same" {
		t.Fatalf("local preview: %s", jsv.Marshal(local))
	}
	if got := string(jsv.Marshal(remote)); !strings.Contains(got, "URI not compared from another computer") {
		t.Fatalf("remote preview: %s", got)
	}
}

// TestHomesWithURICharacters: homes whose names contain URI characters open their own database.
func TestHomesWithURICharacters(t *testing.T) {
	base := t.TempDir()
	names := []string{"b#c", "d%41", "with space", "é"}
	if runtime.GOOS != "windows" { // Windows does not allow "?" in file names.
		names = append(names, "a?one", "a?two")
	}
	for _, name := range names {
		s, err := Open(filepath.Join(base, name), nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v := name
		s.SetSetting("marker", &v)
		s.Close()
		if _, err := os.Stat(filepath.Join(base, name, "personal.sqlite")); err != nil {
			t.Fatalf("%s: database not in its home: %v", name, err)
		}
	}
	for _, name := range names {
		s, _ := Open(filepath.Join(base, name), nil)
		if got, _ := s.Setting("marker"); got != name {
			t.Errorf("%s reads marker %q", name, got)
		}
		s.Close()
	}
	if _, err := os.Stat(filepath.Join(base, "a")); err == nil {
		t.Fatal("a stray database file named a was created")
	}
}

// TestUnknownAliasNotKept: text given where an alias belongs is not kept in history when it is not an alias.
func TestUnknownAliasNotKept(t *testing.T) {
	s := open(t)
	env, err := s.Run(context.Background(), []string{"doctor", "SELECT secret_value"}, s.Config, nil, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := env.Get("error"); e.(*jsv.Object).Str("code") != "UNKNOWN_TARGET" {
		t.Fatalf("envelope %s", jsv.Marshal(env))
	}
	var target string
	s.DB.QueryRow("SELECT target FROM history").Scan(&target)
	if target != "" {
		t.Fatalf("history kept %q", target)
	}
}
