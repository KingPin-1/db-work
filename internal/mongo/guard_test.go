package mongo

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/KingPin-1/db-work/internal/ejson"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

func TestGuardCorpus(t *testing.T) {
	data, err := os.ReadFile("../../spec/guard/mongo.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Command, Input, V3, Message string
	}
	json.Unmarshal(data, &cases)
	for _, c := range cases {
		v, err := ejson.Parse(c.Input)
		if err == nil {
			switch c.Command {
			case "find", "aggregate", "explain":
				in, _ := v.(*jsv.Object)
				_, err = ParseRequest(v, c.Command == "aggregate" || c.Command == "explain" && in != nil && in.Has("pipeline"))
			default:
				if _, ok := v.(*jsv.Object); !ok {
					err = werr.Input("Mongo filter must be a plain EJSON document.")
				} else {
					err = Guard(v)
				}
			}
		}
		if c.V3 == "INVALID_INPUT" {
			if err == nil {
				t.Errorf("%s %s: accepted", c.Command, c.Input)
			} else if c.Message != "" && err.(*werr.Error).Message != c.Message {
				t.Errorf("%s %s: %q, want %q", c.Command, c.Input, err.(*werr.Error).Message, c.Message)
			}
		} else if err != nil {
			t.Errorf("%s %s: %v", c.Command, c.Input, err)
		}
	}
	if len(cases) < 60 {
		t.Fatalf("corpus has %d cases", len(cases))
	}
}

// TestBannedAtEveryDepth puts each banned operator in every place a request can carry one.
func TestBannedAtEveryDepth(t *testing.T) {
	places := []string{
		`{"filter":%s}`, `{"filter":{"a":{"$elemMatch":%s}}}`, `{"projection":{"x":%s}}`, `{"sort":%s}`,
		`{"pipeline":[{"$match":%s}]}`, `{"pipeline":[{"$lookup":{"from":"c","as":"x","pipeline":[{"$match":%s}]}}]}`,
		`{"pipeline":[{"$facet":{"a":[{"$match":%s}]}}]}`, `{"pipeline":[{"$unionWith":{"coll":"c","pipeline":[{"$match":%s}]}}]}`,
		`{"pipeline":[{"$match":{"$expr":{"$and":[%s]}}}]}`,
	}
	for _, op := range []string{"$out", "$merge", "$where", "$function", "$accumulator", "$codeWithScope"} {
		for _, place := range places {
			text := jsonf(place, `{"`+op+`":1}`)
			v, err := ejson.Parse(text)
			if err != nil {
				t.Fatalf("%s: %v", text, err)
			}
			o := v.(*jsv.Object)
			_, err = ParseRequest(v, o.Has("pipeline"))
			if err == nil {
				t.Errorf("%s accepted", text)
			}
		}
	}
	for _, place := range places {
		text := jsonf(place, `{"x":{"$code":"function(){}"}}`)
		v, _ := ejson.Parse(text)
		if _, err := ParseRequest(v, v.(*jsv.Object).Has("pipeline")); err == nil || err.(*werr.Error).Message != "BSON Code is forbidden." {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func jsonf(format, inner string) string {
	out := ""
	for i := 0; i < len(format); i++ {
		if format[i] == '%' && i+1 < len(format) && format[i+1] == 's' {
			out += inner
			i++
			continue
		}
		out += string(format[i])
	}
	return out
}

func TestRequestVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/requests.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text string `json:"text"`
		Ok   *struct {
			Pagesize, PageNo, Offset int
			Sort                     *string
		} `json:"ok"`
		Message string `json:"message"`
	}
	json.Unmarshal(data, &cases)
	for _, c := range cases {
		v, err := ejson.Parse(c.Text)
		if err != nil {
			t.Fatal(err)
		}
		req, err := ParseRequest(v, false)
		if c.Ok == nil {
			if err == nil || err.(*werr.Error).Message != c.Message {
				t.Errorf("%s: %v, want %s", c.Text, err, c.Message)
			}
			continue
		}
		if err != nil || req.Page.Size != c.Ok.Pagesize || req.Page.No != c.Ok.PageNo || req.Page.Offset != c.Ok.Offset {
			t.Errorf("%s: %+v %v", c.Text, req, err)
			continue
		}
		if c.Ok.Sort != nil {
			b, _ := bson.MarshalExtJSON(ejson.ToBSON(req.Sort, false), true, false)
			if string(b) != *c.Ok.Sort {
				t.Errorf("%s sort: %s, want %s", c.Text, b, *c.Ok.Sort)
			}
		}
	}
}

// TestDBRefContentsChecked: the guard looks inside DBRef-shaped objects, including a $dbPointer's $db.
func TestDBRefContentsChecked(t *testing.T) {
	for _, text := range []string{
		`{"a":{"$ref":"c","$id":{"$where":"x"}}}`,
		`{"a":{"$ref":"c","$id":1,"x":{"$function":{}}}}`,
		`{"a":{"$dbPointer":{"$ref":"c","$id":1,"$db":{"$code":"f"}}}}`,
		`{"a":{"$dbPointer":{"$ref":"c","$id":1,"$db":{"$where":"x"}}}}`,
	} {
		v, err := ejson.Parse(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if Guard(v) == nil {
			t.Errorf("%s accepted", text)
		}
	}
}

// TestDeepPipelineIsLinear: a pipeline nested 300 levels deep is checked quickly, and a banned stage
// at the bottom is still found.
func TestDeepPipelineIsLinear(t *testing.T) {
	for _, bottom := range []string{`{"$match":{}}`, `{"$out":"x"}`} {
		inner := bottom
		for i := 0; i < 300; i++ {
			if i%2 == 0 {
				inner = `{"$lookup":{"from":"c","as":"x","pipeline":[` + inner + `]}}`
			} else {
				inner = `{"$facet":{"f":[` + inner + `]}}`
			}
		}
		v, err := ejson.Parse(`{"pipeline":[` + inner + `]}`)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, err = ParseRequest(v, true)
		if d := time.Since(start); d > time.Second {
			t.Fatalf("guard took %v", d)
		}
		if (err != nil) != (bottom != `{"$match":{}}`) {
			t.Fatalf("bottom %s: %v", bottom, err)
		}
	}
}
