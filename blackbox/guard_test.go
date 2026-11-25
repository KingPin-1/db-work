//go:build blackbox

package blackbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type sqlCase struct {
	SQL     string `json:"sql"`
	V2      string `json:"v2"`
	V3      string `json:"v3"`
	Differs string `json:"differs"`
	Exec    bool   `json:"exec"`
}

type mongoCase struct {
	Command string `json:"command"`
	Input   string `json:"input"`
	V2      string `json:"v2"`
	V3      string `json:"v3"`
	Message string `json:"message"`
	Differs string `json:"differs"`
}

func loadCorpus[T any](t *testing.T, name string) []T {
	data, err := os.ReadFile(filepath.Join(repoRoot, "spec", "guard", name))
	if err != nil {
		t.Fatal(err)
	}
	var out []T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func caseName(i int, s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == '/' {
			return '_'
		}
		return r
	}, s)
	if len(s) > 50 {
		s = s[:50]
	}
	return strconv.Itoa(i) + "_" + s
}

// TestSQLGuardCorpus checks every corpus statement through the CLI against a target where nothing
// listens: a statement the guard accepts fails later with CONNECTION_FAILED, never touching a database.
func TestSQLGuardCorpus(t *testing.T) {
	t.Parallel()
	cases := loadCorpus[sqlCase](t, "sql.json")
	h := newHome(t, withEnv("BB_PG="+deadPG))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")
	type item struct {
		i int
		c sqlCase
	}
	var items []item
	for i, c := range cases {
		items = append(items, item{i, c})
	}
	parallelEach(t, items, func(it item) string { return caseName(it.i, it.c.SQL) }, func(t *testing.T, it item) {
		want := expect(it.c.V2, it.c.V3)
		file := writeFile(t, h.dir, "q"+strconv.Itoa(it.i)+".sql", it.c.SQL)
		r := h.run("sql", "pg", "--file", file)
		got := r.errCode()
		if got == "CONNECTION_FAILED" {
			got = "ok"
		}
		if got != want {
			t.Fatalf("differs:%s %q: want %s, got %s", it.c.Differs, it.c.SQL, want, r.stdout)
		}
	})
}

// TestSQLAllowedQueriesExecute runs the accepted statements marked exec on the fixture, so the guard
// does not let through text PostgreSQL itself rejects.
func TestSQLAllowedQueriesExecute(t *testing.T) {
	t.Parallel()
	pgURI, _ := requireFixtures(t)
	h := newHome(t, withEnv("BB_PG="+pgURI))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")
	type item struct {
		i int
		c sqlCase
	}
	var items []item
	for i, c := range loadCorpus[sqlCase](t, "sql.json") {
		if c.Exec && expect(c.V2, c.V3) == "ok" {
			items = append(items, item{i, c})
		}
	}
	parallelEach(t, items, func(it item) string { return caseName(it.i, it.c.SQL) }, func(t *testing.T, it item) {
		r := h.runWith(runOpts{stdin: it.c.SQL}, "sql", "pg", "--file", "-")
		if !r.ok() {
			t.Fatalf("%q failed on PostgreSQL: %s", it.c.SQL, r.stdout)
		}
	})
}

func TestMongoGuardCorpus(t *testing.T) {
	t.Parallel()
	cases := loadCorpus[mongoCase](t, "mongo.json")
	mongoURI := os.Getenv("FIXTURE_MONGO_URI")
	dead := newHome(t, withEnv("BB_MONGO="+deadMongo))
	dead.addTarget("mg", "mongo", "logs", "BB_MONGO")
	var live *home
	if mongoURI != "" {
		live = newHome(t, withEnv("BB_MONGO="+mongoURI))
		live.addTarget("mg", "mongo", "logs", "BB_MONGO")
	}
	type item struct {
		i int
		c mongoCase
	}
	var items []item
	for i, c := range cases {
		items = append(items, item{i, c})
	}
	parallelEach(t, items, func(it item) string { return caseName(it.i, it.c.Command+" "+it.c.Input) }, func(t *testing.T, it item) {
		want := expect(it.c.V2, it.c.V3)
		h := dead
		if want != "INVALID_INPUT" {
			if live == nil {
				t.Skip("needs scripts/fixtures.sh")
			}
			h = live
		}
		args := []string{it.c.Command, "mg", "events", "--file", "-"}
		r := h.runWith(runOpts{stdin: it.c.Input}, args...)
		if want == "ok" {
			if !r.ok() {
				t.Fatalf("%s %s: want ok, got %s", it.c.Command, it.c.Input, r.stdout)
			}
			return
		}
		r.wantErr(want)
		if it.c.Message != "" && it.c.Differs == "" && r.errMessage() != it.c.Message {
			t.Fatalf("%s %s: message %q, want %q", it.c.Command, it.c.Input, r.errMessage(), it.c.Message)
		}
	})
}

func TestMongoInspectFilterGuard(t *testing.T) {
	t.Parallel()
	h := newHome(t, withEnv("BB_MONGO="+deadMongo))
	h.addTarget("mg", "mongo", "logs", "BB_MONGO")
	h.runWith(runOpts{stdin: `{"$where":"x"}`}, "inspect", "mg", "events", "--file", "-").wantErr("INVALID_INPUT", "Mongo input contains a forbidden executable or write operator.")
	h.runWith(runOpts{stdin: `[1]`}, "inspect", "mg", "events", "--file", "-").wantErr("INVALID_INPUT", "Mongo filter must be a plain EJSON document.")
}
