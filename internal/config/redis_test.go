package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

const redisConfig = `{
	"version":1,
	"connections":{
		"cache":{"engine":"redis","uri_env":"CACHE_URI_0"},
		"m":{"engine":"mongo","uri_env":"M_URI"},
		"p":{"engine":"postgres","host":"db","port":5432,"user_env":"P_USER","password_env":"P_SECRET","ssl":false}
	},
	"targets":{
		"cache:local":{"connection":"cache","database":"0","environment":"local","shared_with":[]},
		"cache:beta":{"connection":"cache","database":"2147483647","environment":"beta","shared_with":["ops"],"notes":"fixture"},
		"mongo:local":{"connection":"m","database":"mongoDB","environment":"local","shared_with":[]},
		"pg:production":{"connection":"p","database":"pgDB","environment":"production","shared_with":[]}
	}
}`

func validateText(t *testing.T, s string) (*Config, error) {
	t.Helper()
	v, err := jsv.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return Validate(v)
}

func TestRedisConfigResolveAndSetup(t *testing.T) {
	cfg, err := validateText(t, redisConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ alias, engine, db, uri string }{
		{"cache:local", "redis", "0", "CACHE_URI_0"}, {"cache:beta", "redis", "2147483647", "CACHE_URI_0"},
		{"mongo:local", "mongo", "mongoDB", "M_URI"}, {"pg:production", "postgres", "pgDB", ""},
	} {
		target, c, err := Resolve(cfg, tc.alias)
		if err != nil || target.Engine != tc.engine || target.Database != tc.db || c.URIEnv != tc.uri {
			t.Fatalf("Resolve %s = %v, %v, %v", tc.alias, target, c, err)
		}
	}
	home := t.TempDir()
	if _, err := Setup(home, []byte(redisConfig)); err != nil {
		t.Fatal(err)
	}
	template, err := os.ReadFile(filepath.Join(home, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(template), "CACHE_URI_0=\nM_URI=\nP_USER=\nP_SECRET=\n") {
		t.Fatalf("template has unexpected keys: %s", template)
	}
}

func TestRedisConfigStrict(t *testing.T) {
	for _, replacement := range []struct{ old, replacement string }{
		{`"database":"0"`, `"database":0`}, {`"database":"0"`, `"database":null`},
		{`"database":"0"`, `"database":""`}, {`"database":"0"`, `"database":"00"`},
		{`"database":"0"`, `"database":"-1"`}, {`"database":"0"`, `"database":"+1"`},
		{`"database":"0"`, `"database":"1.0"`}, {`"database":"0"`, `"database":"1e0"`},
		{`"database":"0"`, `"database":" 1"`}, {`"database":"0"`, `"database":"1 "`},
		{`"database":"0"`, `"database":"2147483648"`}, {`"database":"0"`, `"database":"10000000000"`},
		{`"database":"0"`, `"database":"0","extra":null`},
		{`"connection":"cache"`, `"connection":["cache"]`},
		{`"engine":"redis","uri_env":"CACHE_URI_0"`, `"engine":"redis"`},
		{`"uri_env":"CACHE_URI_0"`, `"uri_env":false`},
		{`"uri_env":"CACHE_URI_0"`, `"uri_env":"9BAD"`},
		{`"uri_env":"CACHE_URI_0"`, `"uri_env":"NOT-ENV"`},
		{`"uri_env":"CACHE_URI_0"`, `"uri_env":"CACHE_URI_0","host":"cache"`},
		{`"uri_env":"CACHE_URI_0"`, `"uri_env":"CACHE_URI_0","ssl":true`},
		{`"uri_env":"CACHE_URI_0"`, `"uri_env":"CACHE_URI_0","uri":"redis://private"`},
		{`"database":"pgDB"`, `"database":2147483647`},
		{`"engine":"mongo","uri_env":"M_URI"`, `"engine":"mongo","uri_env":"M_URI","ssl":false`},
	} {
		_, err := validateText(t, strings.Replace(redisConfig, replacement.old, replacement.replacement, 1))
		var e *werr.Error
		if !errors.As(err, &e) || e.Code != "CONFIG_ERROR" {
			t.Fatalf("config mutation %s error = %v", replacement.replacement, err)
		}
	}
}
