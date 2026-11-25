package input

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

func TestDecodeVectors(t *testing.T) {
	data, _ := os.ReadFile("../config/testdata/vectors.json")
	var v struct {
		Decode []struct{ Hex, Text string } `json:"decode"`
	}
	json.Unmarshal(data, &v)
	for _, d := range v.Decode {
		b, _ := hex.DecodeString(d.Hex)
		if got := StripBOM(DecodeText(b)); got != d.Text {
			t.Errorf("%s: %q, want %q", d.Hex, got, d.Text)
		}
	}
}

func TestParseVectors(t *testing.T) {
	data, _ := os.ReadFile("../jsv/testdata/vectors.json")
	var v struct {
		Parse []struct {
			Text, Ok, Error, Message string
		} `json:"parse"`
	}
	json.Unmarshal(data, &v)
	for _, p := range v.Parse {
		got, err := ParseJSON(p.Text)
		if p.Error != "" {
			we, ok := err.(*werr.Error)
			if !ok || we.Code != p.Error || we.Message != p.Message {
				t.Errorf("%q: error %v, want %s %s", p.Text, err, p.Error, p.Message)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", p.Text, err)
			continue
		}
		// A lone surrogate cannot live in a Go string; it becomes U+FFFD, as it does on the way to a database.
		if strings.Contains(p.Text, `\ud800`) {
			continue
		}
		if s := string(jsv.Marshal(got)); s != p.Ok {
			t.Errorf("%q: %s, want %s", p.Text, s, p.Ok)
		}
	}
}

func TestReadText(t *testing.T) {
	dir := t.TempDir()
	big := dir + "/big"
	os.WriteFile(big, make([]byte, MaxInput+1), 0o600)
	if _, err := ReadText(big, nil); err == nil || err.(*werr.Error).Message != "Input exceeds 4 MiB." {
		t.Fatalf("big file: %v", err)
	}
	if _, err := ReadText("-", strings.NewReader(strings.Repeat("x", MaxInput+1))); err == nil {
		t.Fatal("big stdin accepted")
	}
	if _, err := ReadText(dir+"/missing", nil); err == nil || err.(*werr.Error).Code != "INPUT_FILE" {
		t.Fatalf("missing file: %v", err)
	}
	if s, _ := ReadText("-", strings.NewReader("\xef\xbb\xbfhi")); s != "hi" {
		t.Fatalf("BOM: %q", s)
	}
}

func TestPageVectors(t *testing.T) {
	data, _ := os.ReadFile("../config/testdata/vectors.json")
	var v struct {
		Paging []struct {
			Input   map[string]any `json:"input"`
			Ok      *Page          `json:"ok"`
			Message string         `json:"message"`
		} `json:"paging"`
	}
	json.Unmarshal(data, &v)
	num := func(x any, ok bool) *float64 {
		if !ok {
			return nil
		}
		var f float64
		switch n := x.(type) {
		case float64:
			f = n
		case string:
			f = jsv.ToNumber(n)
		case bool:
			if n {
				f = 1
			}
		case nil:
			f = 0
		}
		return &f
	}
	for _, p := range v.Paging {
		ps, okS := p.Input["pagesize"]
		pn, okN := p.Input["page_no"]
		got, err := PageOptions(num(ps, okS), num(pn, okN))
		if p.Ok != nil {
			if err != nil || got.Size != p.Ok.Size || got.No != p.Ok.No || got.Offset != p.Ok.Offset {
				t.Errorf("%v: %v %v, want %v", p.Input, got, err, p.Ok)
			}
		} else if err == nil || err.(*werr.Error).Message != p.Message {
			t.Errorf("%v: %v, want %s", p.Input, err, p.Message)
		}
	}
}
