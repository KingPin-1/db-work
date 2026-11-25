package ejson

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/KingPin-1/db-work/internal/jsv"
)

func load(t *testing.T, name string, v any) {
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

func TestRequestVectors(t *testing.T) {
	var vectors []struct {
		Text           string `json:"text"`
		Wrapped        bool   `json:"wrapped"`
		BSON           string `json:"bson"`
		Error          string `json:"error"`
		SerializeError string `json:"serializeError"`
		GuardRejects   bool   `json:"guardRejects"`
	}
	load(t, "input.json", &vectors)
	// v3 refuses $date strings that are not ISO 8601, where 2.0.1 sent epoch 0 or a guess by V8.
	refused := map[string]bool{`{"a":{"$date":"garbage"}}`: true, `{"a":{"$date":""}}`: true, `{"a":{"$date":"275760-09-13T00:00:00Z"}}`: true}
	for _, v := range vectors {
		got, err := Parse(v.Text)
		if refused[v.Text] {
			if err == nil {
				t.Errorf("%s: v3 refuses this date", v.Text)
			}
			continue
		}
		if v.Error != "" {
			if err == nil {
				t.Errorf("%s: want error, got %#v", v.Text, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error %v", v.Text, err)
			continue
		}
		if v.SerializeError != "" {
			continue
		}
		doc := got
		if v.Wrapped {
			o := jsv.NewObject()
			o.Set("v", got)
			doc = o
		}
		b, err := bson.Marshal(ToBSON(doc, true))
		if err != nil {
			t.Errorf("%s: marshal: %v", v.Text, err)
			continue
		}
		if hex.EncodeToString(b) != v.BSON {
			t.Errorf("%s:\n got %x\nwant %s", v.Text, b, v.BSON)
		}
	}
}

func TestOutputVectors(t *testing.T) {
	var vectors []struct {
		Name, BSON, Plain, Promoted string
		PlainError                  string `json:"plainError"`
	}
	load(t, "output.json", &vectors)
	for _, v := range vectors {
		raw, _ := hex.DecodeString(v.BSON)
		if v.PlainError != "" {
			continue
		}
		if got := string(jsv.Marshal(Document(raw, false, nil))); got != v.Plain {
			t.Errorf("%s plain:\n got %s\nwant %s", v.Name, got, v.Plain)
		}
		if got := string(jsv.Marshal(Document(raw, true, nil))); got != v.Promoted {
			t.Errorf("%s promoted:\n got %s\nwant %s", v.Name, got, v.Promoted)
		}
	}
}

func TestSamplingVectors(t *testing.T) {
	var vectors []struct {
		Name     string   `json:"name"`
		BSON     []string `json:"bson"`
		Fields   string   `json:"fields"`
		Previews string   `json:"previews"`
	}
	load(t, "sampling.json", &vectors)
	for _, v := range vectors {
		var docs []bson.Raw
		var previews []any
		for _, h := range v.BSON {
			raw, _ := hex.DecodeString(h)
			docs = append(docs, raw)
			previews = append(previews, SamplePreview(raw))
		}
		if got := string(jsv.Marshal(Canonical(SampleFields(docs)))); got != v.Fields {
			t.Errorf("%s fields:\n got %s\nwant %s", v.Name, got, v.Fields)
		}
		if got := string(jsv.Marshal(Canonical(previews))); got != v.Previews {
			t.Errorf("%s previews:\n got %s\nwant %s", v.Name, got, v.Previews)
		}
	}
}
