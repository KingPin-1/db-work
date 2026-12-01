package redis

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

func fileOptions(t *testing.T, command, text string) result.Options {
	t.Helper()
	o := result.Options{Command: command}
	if text != "" {
		v, err := input.ParseJSON(text)
		if err != nil {
			t.Fatal(err)
		}
		o.Input, o.HasInput = v, true
	}
	return o
}

func TestRedisRequestDefaultsAndShapes(t *testing.T) {
	for _, tc := range []struct {
		command, text string
		check         func(request) bool
	}{
		{"list", "", func(r request) bool { return r.pagesize == 20 && r.cursor == "0" && r.skip == 0 && r.pattern == nil }},
		{"list", `{"prefix":"[x]?*\\\u0000","type":"hash","pagesize":200,"position":{"cursor":"18446744073709551615","skip":4096}}`,
			func(r request) bool {
				return string(r.pattern) == "\\[x\\]\\?\\*\\\\\x00*" && r.typ == "hash" && r.pagesize == 200 && r.cursor == "18446744073709551615" && r.skip == 4096
			}},
		{"inspect", `{"key":{"base64":"/wA="}}`, func(r request) bool { return r.hasKey && string(r.key) == "\xff\x00" }},
		{"count", `{"key":""}`, func(r request) bool { return r.hasKey && len(r.key) == 0 }},
		{"count", "", func(r request) bool { return !r.hasKey }},
		{"doctor", "", func(r request) bool { return !r.hasKey }},
		{"read", `{"key":"k","type":"string"}`, func(r request) bool { return r.length == 65536 && r.offset == 0 && r.pagesize == 1 }},
		{"read", `{"key":"k","type":"string","length":524288,"position":{"offset":536870911}}`,
			func(r request) bool { return r.length == 524288 && r.offset == 536870911 }},
		{"read", `{"key":"k","type":"list","reverse":true,"pagesize":1,"position":{"offset":10000}}`,
			func(r request) bool { return r.reverse && r.pagesize == 1 && r.offset == 10000 }},
		{"read", `{"key":"k","type":"zset","reverse":false}`, func(r request) bool { return !r.reverse && r.pagesize == 20 }},
		{"read", `{"key":"k","type":"hash","fields":["a",{"base64":""},{"base64":"/wA="}]}`,
			func(r request) bool {
				return len(r.fields) == 3 && len(r.fields[1]) == 0 && string(r.fields[2]) == "\xff\x00"
			}},
		{"read", `{"key":"k","type":"set","position":{"cursor":"0","skip":0}}`, func(r request) bool { return r.cursor == "0" && r.skip == 0 }},
		{"read", `{"key":"k","type":"stream","position":{"after":"18446744073709551615-18446744073709551615"}}`,
			func(r request) bool {
				return !r.reverse && r.streamBound == "18446744073709551615-18446744073709551615"
			}},
		{"read", `{"key":"k","type":"stream","reverse":true,"position":{"before":"0-0"}}`, func(r request) bool { return r.reverse && r.streamBound == "0-0" }},
		{"read", `{"key":"k","type":"hash","prefix":"","pagesize":1,"pagesize":2}`, func(r request) bool { return r.pattern == nil && r.pagesize == 2 }},
	} {
		o := fileOptions(t, tc.command, tc.text)
		got, err := parseRequest(o)
		if err != nil || !tc.check(got) {
			t.Fatalf("%s %s = %+v, %v", tc.command, tc.text, got, err)
		}
	}
}

func TestRedisRejectsInvalidRequestsBeforeSecret(t *testing.T) {
	for _, tc := range []struct{ cmd, text string }{
		{"doctor", `{}`}, {"list", `null`}, {"list", `[]`}, {"list", `{"all":true}`},
		{"list", `{"type":null}`}, {"list", `{"type":"other"}`}, {"list", `{"prefix":null}`},
		{"list", `{"pagesize":1.5}`}, {"list", `{"pagesize":null}`}, {"list", `{"pagesize":0}`}, {"list", `{"pagesize":201}`},
		{"list", `{"position":{"cursor":"0"}}`}, {"list", `{"position":{"skip":0}}`}, {"list", `{"position":null}`},
		{"list", `{"position":{"cursor":"0","skip":0,"offset":0}}`}, {"list", `{"position":{"cursor":0,"skip":0}}`},
		{"list", `{"position":{"cursor":"00","skip":0}}`}, {"list", `{"position":{"cursor":"18446744073709551616","skip":0}}`},
		{"list", `{"position":{"cursor":"0","skip":-1}}`}, {"list", `{"position":{"cursor":"0","skip":4097}}`},
		{"inspect", ""}, {"inspect", `{"key":null}`}, {"inspect", `{"key":3}`}, {"inspect", `{"key":"k","prefix":"p"}`},
		{"count", `{}`}, {"count", `{"key":{"base64":null}}`}, {"count", `{"key":{"base64":"AA==","x":1}}`},
		{"count", `{"key":{"base64":"/x=="}}`}, {"count", `{"key":{"base64":"/w"}}`}, {"count", `{"key":{"base64":"_w=="}}`},
		{"count", `{"key":{"base64":"/w==\n"}}`}, {"count", `{"key":{"base64":" /w=="}}`},
		{"read", ""}, {"read", `null`}, {"read", `{"key":"k"}`}, {"read", `{"type":"set"}`},
		{"read", `{"key":"k","type":"string","pagesize":2}`}, {"read", `{"key":"k","type":"string","length":524289}`},
		{"read", `{"key":"k","type":"string","length":0}`}, {"read", `{"key":"k","type":"string","position":{"offset":536870912}}`},
		{"read", `{"key":"k","type":"list","length":1}`}, {"read", `{"key":"k","type":"list","position":{}}`},
		{"read", `{"key":"k","type":"list","position":{"offset":10001}}`}, {"read", `{"key":"k","type":"list","reverse":null}`},
		{"read", `{"key":"k","type":"hash","fields":[]}`}, {"read", `{"key":"k","type":"hash","fields":[null]}`},
		{"read", `{"key":"k","type":"hash","fields":["p"],"prefix":""}`},
		{"read", `{"key":"k","type":"hash","fields":["p"],"pagesize":20}`},
		{"read", `{"key":"k","type":"hash","fields":["p"],"position":{"cursor":"0","skip":0}}`},
		{"read", `{"key":"k","type":"set","fields":["p"]}`},
		{"read", `{"key":"k","type":"stream","position":{"before":"1-0"}}`},
		{"read", `{"key":"k","type":"stream","reverse":true,"position":{"after":"1-0"}}`},
		{"read", `{"key":"k","type":"stream","position":{"after":"01-0"}}`},
		{"read", `{"key":"k","type":"stream","position":{"after":"0-18446744073709551616"}}`},
		{"read", `{"key":"k","type":"stream","position":{"after":"0-0-0"}}`},
		{"sql", ""},
	} {
		o := fileOptions(t, tc.cmd, tc.text)
		o.Target = &config.Target{Database: "0"}
		o.Connection = &config.Connection{URIEnv: "TEST_REDIS_URI"}
		o.Env = &config.Env{Process: func(string) (string, bool) { t.Fatal("resolved secret for invalid request"); return "", false }}
		for _, err := range []error{Validate(o), func() error { _, err := Run(context.Background(), o, nil); return err }()} {
			var w *werr.Error
			if !errors.As(err, &w) || w.Code != "INVALID_INPUT" {
				t.Fatalf("%s %s error = %v", tc.cmd, tc.text, err)
			}
		}
	}
}

func TestRedisRequestByteAndPositionBounds(t *testing.T) {
	for _, tc := range []struct {
		v  any
		n  int
		ok bool
	}{
		{strings.Repeat("x", maxKey), maxKey, true},
		{strings.Repeat("x", maxKey+1), maxKey, false},
		{strings.Repeat("é", 64), maxPrefix, true},
		{strings.Repeat("é", 65), maxPrefix, false},
		{jsv.Obj("base64", ""), 0, true},
		{jsv.Obj("base64", "AAAA"), 2, false},
		{jsv.Obj("base64", "AAAA"), 3, true},
		{"a\xff", 3, false},
	} {
		if _, ok := parseBytes(tc.v, tc.n); ok != tc.ok {
			t.Fatalf("parseBytes max %d = %v", tc.n, ok)
		}
	}
	prefix := []byte(strings.Repeat("*", maxPrefix))
	if p := escapePrefix(prefix); !validMatch(p) || len(p) != 257 || validMatch(escapePrefix(append(prefix, '*'))) {
		t.Fatal("literal prefix boundary failed")
	}
	pos := result.Options{Command: "count", Object: "healthy", HasObject: true}
	if r, err := parseRequest(pos); err != nil || string(r.key) != "healthy" {
		t.Fatalf("positional key = %q, %v", r.key, err)
	}
	pos.HasInput = true
	if err := Validate(pos); err == nil {
		t.Fatal("accepted two key selectors")
	}
	pos.HasInput, pos.Object = false, ""
	if err := Validate(pos); err == nil {
		t.Fatal("accepted empty positional key")
	}
}
