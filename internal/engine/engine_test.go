package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
)

func TestHumanVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/human.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		SafeText []struct {
			Value, Text string
		} `json:"safeText"`
		HumanValue []struct {
			Value json.RawMessage `json:"value"`
			Text  string          `json:"text"`
		} `json:"humanValue"`
	}
	json.Unmarshal(data, &v)
	for _, c := range v.SafeText {
		if got := SafeText(c.Value); got != c.Text {
			t.Errorf("SafeText(%q) = %q, want %q", c.Value, got, c.Text)
		}
	}
	for _, c := range v.HumanValue {
		tree, err := jsv.Parse(string(c.Value))
		if err != nil {
			t.Fatal(err)
		}
		if got := HumanValue(tree); got != c.Text {
			t.Errorf("HumanValue(%s)\n got %q\nwant %q", c.Value, got, c.Text)
		}
	}
}

var pgTarget = &config.Target{Alias: "p", Engine: "postgres", Database: "d", Environment: "local", SharedWith: []string{}}

func TestByteBudget(t *testing.T) {
	big := strings.Repeat("x", 300000)
	rows := []any{[]any{big}, []any{big}, []any{big}, []any{big}}
	env := ResultEnvelope("sql", pgTarget, &result.Result{Rows: rows, Pagesize: result.Int(20), PageNo: result.Int(1)}, 0, 0)
	meta, _ := env.Get("meta")
	m := meta.(*jsv.Object)
	if c, _ := env.Get("count"); c != 3.0 {
		t.Fatalf("count %v", c)
	}
	if r, _ := m.Get("truncation_reason"); r != "byte_budget" {
		t.Fatalf("reason %v", r)
	}
	if n := len(jsv.Marshal(env)); n > ByteBudget {
		t.Fatalf("envelope %d bytes", n)
	}
	one := ResultEnvelope("sql", pgTarget, &result.Result{Rows: []any{[]any{strings.Repeat("y", ByteBudget)}}}, 0, 0)
	om, _ := one.Get("meta")
	if r, _ := om.(*jsv.Object).Get("truncation_reason"); r != "oversized_document" {
		t.Fatalf("oversized: %v", r)
	}
	var many []any
	for i := 0; i < 25; i++ {
		many = append(many, []any{float64(i)})
	}
	rb := ResultEnvelope("sql", pgTarget, &result.Result{Rows: many, Pagesize: result.Int(20)}, 0, 0)
	rm, _ := rb.Get("meta")
	if r, _ := rm.(*jsv.Object).Get("truncation_reason"); r != "row_budget" {
		t.Fatalf("row budget: %v", r)
	}
	next, _ := rb.Get("next")
	if len(next.([]any)) != 1 {
		t.Fatal("next hint missing")
	}
}

// TestRowBudgetIncludesOverhead checks the +512 rule: rows may use the budget minus the empty envelope minus 512.
func TestRowBudgetIncludesOverhead(t *testing.T) {
	probe := Envelope(true, "sql", pgTarget.Object(), nil, baseMeta(0, result.Int(20), result.Int(1), 30000.0), nil, nil)
	budget := ByteBudget - (len(jsv.Marshal(probe)) + 512)
	fits := strings.Repeat("z", budget-2-len(`[""]`))
	ok := ResultEnvelope("sql", pgTarget, &result.Result{Rows: []any{[]any{fits}}, Pagesize: result.Int(20), PageNo: result.Int(1)}, 0, 0)
	if c, _ := ok.Get("count"); c != 1.0 {
		t.Fatalf("a row of exactly the budget should fit: %v", c)
	}
	over := ResultEnvelope("sql", pgTarget, &result.Result{Rows: []any{[]any{fits + "z"}}, Pagesize: result.Int(20), PageNo: result.Int(1)}, 0, 0)
	if c, _ := over.Get("count"); c != 0.0 {
		t.Fatalf("one byte more should not fit: %v", c)
	}
}

func TestOversizedMetadata(t *testing.T) {
	meta := jsv.Obj("columns", strings.Repeat("c", ByteBudget))
	env := ResultEnvelope("sql", pgTarget, &result.Result{Rows: []any{[]any{1.0}}, Meta: meta, Warnings: []string{"w"}}, 0, 0)
	m, _ := env.Get("meta")
	mo := m.(*jsv.Object)
	if r, _ := mo.Get("truncation_reason"); r != "metadata_byte_budget" {
		t.Fatalf("reason %v", r)
	}
	if mo.Has("columns") {
		t.Fatal("oversized metadata kept")
	}
	w, _ := env.Get("warnings")
	if string(jsv.Marshal(w)) != `["Oversized metadata omitted. Narrow the query or projection."]` {
		t.Fatalf("warnings %s", jsv.Marshal(w))
	}
}

func TestMaxText(t *testing.T) {
	env := ResultEnvelope("sql", pgTarget, &result.Result{Rows: []any{[]any{strings.Repeat("é", 150), "short", []any{strings.Repeat("a", 120)}}}, Pagesize: result.Int(20)}, 0, 100)
	rows, _ := env.Get("rows")
	got := string(jsv.Marshal(rows))
	want := `[[{"db_work_shortened":{"prefix":"` + strings.Repeat("é", 100) + `","length":150}},"short",[{"db_work_shortened":{"prefix":"` + strings.Repeat("a", 100) + `","length":120}}]]]`
	if got != want {
		t.Fatalf("rows %s", got)
	}
	m, _ := env.Get("meta")
	if n, _ := m.(*jsv.Object).Get("shortened_values"); n != 2.0 {
		t.Fatalf("shortened_values %v", n)
	}
	doc, _ := bson.Marshal(bson.D{{Key: "s", Value: strings.Repeat("😀", 60)}, {Key: "b", Value: bson.Binary{Data: make([]byte, 101)}}, {Key: "n", Value: "ok"}})
	mongoTarget := &config.Target{Alias: "m", Engine: "mongo", Database: "d", Environment: "local"}
	menv := ResultEnvelope("find", mongoTarget, &result.Result{Rows: []any{result.MongoDoc{Raw: doc}}, Pagesize: result.Int(20)}, 0, 100)
	mrows, _ := menv.Get("rows")
	if got := string(jsv.Marshal(mrows)); got != `[{"s":{"db_work_shortened":{"prefix":"`+strings.Repeat("😀", 50)+`","length":120}},"b":{"db_work_shortened":{"type":"binary","length":101}},"n":"ok"}]` {
		t.Fatalf("mongo rows %s", got)
	}
}

func TestPrintHuman(t *testing.T) {
	env := ResultEnvelope("count", &config.Target{Alias: "m", Engine: "mongo", Database: "d", Environment: "local"}, &result.Result{Rows: []any{}, Meta: jsv.Obj("matched_count", 3.0, "exact", true), Warnings: []string{"careful \x1b"}}, 0, 0)
	var out, errb bytes.Buffer
	PrintResult(env, false, &out, &errb)
	if out.String() != "count: 0 row(s) — m / d\nmatched_count: 3 (exact)\n" || errb.String() != "Warning: careful \\u001b\n" {
		t.Fatalf("human %q %q", out.String(), errb.String())
	}
}

func TestParseArgs(t *testing.T) {
	a, err := ParseArgs([]string{"sql", "t", "--file", "x", "--max-text", "500", "--json"})
	if err != nil || a.Flags["max-text"] != "500" || !a.Bools["json"] {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := ParseArgs([]string{"count", "t", "c", "--max-text", "500"}); err == nil {
		t.Fatal("count must not accept --max-text")
	}
}
