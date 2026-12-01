package redisuri

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want Endpoint
	}{
		{"redis://cache.example.", Endpoint{Host: "cache.example.", Port: "6379"}},
		{"redis://127.0.0.1/", Endpoint{Host: "127.0.0.1", Port: "6379"}},
		{"rediss://[::1]:65000/0", Endpoint{Host: "::1", Port: "65000", TLS: true, PathDB: "0"}},
		{"redis://:s%3A%25%40+%00@cache/2147483647", Endpoint{Host: "cache", Port: "6379", Password: "s:%@+\x00", HasAuth: true, PathDB: "2147483647"}},
		{"rediss://user@cache/3", Endpoint{Host: "cache", Port: "6379", TLS: true, Username: "user", PathDB: "3"}},
		{"rediss://default:p@cache/3", Endpoint{Host: "cache", Port: "6379", TLS: true, Username: "default", Password: "p", HasAuth: true, PathDB: "3"}},
		{"redis://u+%2B:%FF@cache", Endpoint{Host: "cache", Port: "6379", Username: "u++", Password: "\xff", HasAuth: true}},
	} {
		got, err := Parse(tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("Parse(%q) = %+v, %v, want %+v", tc.raw, got, err, tc.want)
		}
	}
}

func TestRejectURI(t *testing.T) {
	for _, raw := range []string{
		"postgres://cache", "REDIS://cache", "redis:cache", "redis://", "redis:///3",
		"redis://cache,other", "redis://cache%2eexample", "redis://cache..example",
		"redis://bad-.example", "redis://-bad.example", "redis://a_b", "redis://café",
		"redis://" + strings.Repeat("a", 64), "redis://" + strings.Repeat(strings.Repeat("a", 63)+".", 4) + "a",
		"redis://127.001.0.1", "redis://256.0.0.1", "redis://::1", "redis://[localhost]",
		"redis://[127.0.0.1]", "redis://[fe80::1%25eth0]", "redis://[::1]extra", "redis://[::1",
		"redis://cache:", "redis://cache:0", "redis://cache:65536", "redis://cache:+2", "redis://cache:port",
		"redis://@cache", "redis://user:@cache", "redis://:secret@@cache", "redis://user:p:secret@cache",
		"redis://user:p=secret@cache", "redis://user:p%2@cache", "redis://user:p%zz@cache",
		"redis://user:p;secret@cache", "redis://user:p\\secret@cache", "redis://user:p secret@cache",
		"redis://user:p\tsecret@cache", "redis://user:p\x7fsecret@cache",
		"redis://cache?", "redis://cache#", "redis://cache?secret=1", "redis://cache#secret",
		"redis://cache//", "redis://cache/03", "redis://cache/%33", "redis://cache/3/4",
		"redis://" + strings.Repeat("x", 513) + ":p@cache",
		"redis://:" + strings.Repeat("x", 8193) + "@cache",
		"redis://:" + strings.Repeat("%41", 5500) + "@cache",
	} {
		if ep, err := Parse(raw); err == nil || err.Error() != "Invalid private Redis connection URI." || ep != (Endpoint{}) {
			t.Errorf("invalid URI was accepted or produced an unsafe error")
		}
	}
}

func TestDBIndex(t *testing.T) {
	for raw, want := range map[string]int32{"0": 0, "3": 3, "2147483647": 2147483647} {
		if got, ok := DBIndex(raw); !ok || got != want {
			t.Errorf("DBIndex(%q) = %d, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"", "00", "01", "-0", "-1", "+1", " 1", "1 ", "1\n", "1.0", "1e1", "１", "2147483648", "10000000000"} {
		if _, ok := DBIndex(raw); ok {
			t.Errorf("DBIndex(%q) succeeded", raw)
		}
	}
	ep, err := Parse("redis://cache/3")
	target, ok := DBIndex("0")
	if err != nil || !ok || ep.PathDB != "3" || target != 0 {
		t.Fatalf("URI suggestion and target index must be independent")
	}
}
