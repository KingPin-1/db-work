package pg

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
)

func TestTypeVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/types.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Types []struct {
			OID  uint32 `json:"oid"`
			Text string `json:"text"`
			JSON string `json:"json"`
		} `json:"types"`
		Params []struct {
			Text   string    `json:"text"`
			Values []*string `json:"values"`
		} `json:"params"`
	}
	json.Unmarshal(data, &v)
	for _, c := range v.Types {
		if got := string(jsv.Marshal(ParseText(c.OID, []byte(c.Text)))); got != c.JSON {
			t.Errorf("oid %d %q: %s, want %s", c.OID, c.Text, got, c.JSON)
		}
	}
	for _, c := range v.Params {
		parsed, err := input.ParseJSON(c.Text)
		if err != nil {
			t.Fatal(err)
		}
		values := parsed.([]any)
		for i, want := range c.Values {
			got := PrepareParam(values[i])
			if (want == nil) != (got == nil) || want != nil && string(got) != *want {
				t.Errorf("%s param %d: %q, want %v", c.Text, i, got, want)
			}
		}
	}
}

func TestParseURI(t *testing.T) {
	cases := []struct {
		uri, host, user, pass, mode string
		port                        int
		bad                         bool
	}{
		{uri: "postgres://u:p@h:6543/db?sslmode=require", host: "h", port: 6543, user: "u", pass: "p", mode: "require"},
		{uri: "postgresql://u%40x:p%2Fq@[::1]/db", host: "::1", port: 5432, user: "u@x", pass: "p/q"},
		{uri: "postgres://a:b@c@h/db", host: "h", port: 5432, user: "a", pass: "b@c"},
		{uri: "postgres://u:p^q@h/db", host: "h", port: 5432, user: "u", pass: "p^q"},
		{uri: "postgres://%zz@h/db", bad: true},
		{uri: "postgres://u@h:99999/db", bad: true},
		{uri: "postgres://u@h:12a/db", bad: true},
		{uri: "mysql://u@h/db", bad: true},
		{uri: "postgres://u@h/db?sslmode=verify-full&sslmode=disable", host: "h", port: 5432, user: "u", mode: "verify-full"},
	}
	for _, c := range cases {
		ep, mode, _, err := parseURI(c.uri)
		if c.bad {
			if err == nil {
				t.Errorf("%s: want error", c.uri)
			}
			continue
		}
		if err != nil || ep.host != c.host || ep.port != c.port || ep.user != c.user || ep.password != c.pass || mode != c.mode {
			t.Errorf("%s: %+v %q %v", c.uri, ep, mode, err)
		}
	}
}
