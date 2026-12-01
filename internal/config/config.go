// Package config reads DB_WORK_HOME (config.json and .env) with 2.0.1's exact rules.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/redisuri"
	"github.com/KingPin-1/db-work/internal/werr"
)

// Home is DB_WORK_HOME made absolute, or ~/.db-work.
func Home() string {
	h := os.Getenv("DB_WORK_HOME")
	if h == "" {
		dir, _ := os.UserHomeDir()
		h = filepath.Join(dir, ".db-work")
	}
	abs, err := filepath.Abs(h)
	if err != nil {
		return h
	}
	return abs
}

// Instance identifies the service for a home: sha256 of the absolute path, in hex.
func Instance(home string) string {
	sum := sha256.Sum256([]byte(home))
	return hex.EncodeToString(sum[:])
}

// Port is DB_WORK_PORT, or 18000 + first 16 bits of the instance hash mod 12000. 0 means invalid.
func Port(home string) int {
	if p := os.Getenv("DB_WORK_PORT"); p != "" {
		f := jsv.ToNumber(p)
		if !jsv.IsInteger(f) || f < 0 || f > 65535 {
			return 0
		}
		return int(f)
	}
	n, _ := strconv.ParseUint(Instance(home)[:4], 16, 32)
	return 18000 + int(n%12000)
}

var envLine = regexp.MustCompile(`^(?:export[` + jsSpace + `]+)?([A-Za-z_][A-Za-z0-9_]*)[` + jsSpace + `]*=[` + jsSpace + `]*([^\n\r\x{2028}\x{2029}]*)$`)

const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// Pairs is an ordered string map (later keys replace earlier values in place).
type Pairs struct {
	Keys []string
	Vals map[string]string
}

func (p *Pairs) Set(k, v string) {
	if p.Vals == nil {
		p.Vals = map[string]string{}
	}
	if _, ok := p.Vals[k]; !ok {
		p.Keys = append(p.Keys, k)
	}
	p.Vals[k] = v
}

// ParseEnv reads literal dotenv values: no expansion, comments only on their own lines.
func ParseEnv(text string) (*Pairs, error) {
	out := &Pairs{Vals: map[string]string{}}
	text = input.StripBOM(text)
	for _, raw := range splitLines(text) {
		line := jsv.Trim(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := envLine.FindStringSubmatch(line)
		if m == nil {
			return nil, werr.New("CONFIG_ERROR", "Invalid line in private .env file.")
		}
		value := m[2]
		if strings.HasPrefix(value, `"`) || strings.HasPrefix(value, "'") {
			if len(value) < 2 || !strings.HasSuffix(value, value[:1]) {
				return nil, werr.New("CONFIG_ERROR", "Unclosed quote in private .env.")
			}
			value = value[1 : len(value)-1]
		}
		out.Set(m[1], value)
	}
	return out, nil
}

// splitLines splits on \n or \r\n only; a lone \r stays in the line.
func splitLines(s string) []string {
	parts := strings.Split(s, "\n")
	for i, p := range parts {
		parts[i] = strings.TrimSuffix(p, "\r")
	}
	return parts
}

var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var hostBad = regexp.MustCompile(`[` + jsSpace + `/@?#]`)

// Config is a validated config.json (plus dashboard targets added by the store). Objects iterate in
// JavaScript property order, as 2.0.1's plain objects did.
type Config struct {
	Connections *jsv.Object
	Targets     *jsv.Object
}

func Empty() *Config { return &Config{Connections: jsv.NewObject(), Targets: jsv.NewObject()} }

func field(o *jsv.Object, k string) (any, bool) { return o.Get(k) }

func truthy(v any, ok bool) bool {
	if !ok {
		return false
	}
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0 && !math.IsNaN(x)
	}
	return true
}

// PropertyKey is JavaScript's String(v) as used when v names a property.
func PropertyKey(v any, ok bool) string {
	if !ok {
		return "undefined"
	}
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		return x
	case float64:
		return jsv.NumberString(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = PropertyKey(e, true)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// Validate is 2.0.1's validateConfig over a parsed config.json tree.
func Validate(v any) (*Config, error) {
	if err := input.KeysOnly(v, []string{"version", "connections", "targets"}, "config"); err != nil {
		return nil, err
	}
	root := v.(*jsv.Object)
	version, _ := root.Get("version")
	conns, _ := root.Get("connections")
	targets, _ := root.Get("targets")
	co, okc := conns.(*jsv.Object)
	to, okt := targets.(*jsv.Object)
	if version != 1.0 || !okc || co == nil || !okt || to == nil {
		return nil, werr.New("CONFIG_ERROR", "Config requires version 1, connections and targets.")
	}
	cfgErr := func(msg string) error { return werr.New("CONFIG_ERROR", msg) }
	for _, name := range jsv.JSOrder(co.Keys()) {
		entryV, _ := co.Get(name)
		if name == "" {
			return nil, cfgErr("Connection names cannot be empty.")
		}
		if entry, ok := entryV.(*jsv.Object); ok && entry.Str("engine") == "redis" {
			if err := input.KeysOnly(entry, []string{"engine", "uri_env"}, "connection"); err != nil || !envKey.MatchString(entry.Str("uri_env")) {
				return nil, cfgErr("Redis connections require only engine and a valid uri_env.")
			}
			continue
		}
		if err := input.KeysOnly(entryV, []string{"engine", "uri_env", "host", "port", "user_env", "password_env", "ssl"}, "connection"); err != nil {
			return nil, err
		}
		e := entryV.(*jsv.Object)
		engine, _ := e.Get("engine")
		if engine != "mongo" && engine != "postgres" {
			return nil, cfgErr("Unknown connection engine.")
		}
		for _, f := range []string{"uri_env", "user_env", "password_env"} {
			if val, ok := e.Get(f); ok {
				s, isStr := val.(string)
				if !isStr || !envKey.MatchString(s) {
					return nil, cfgErr("Invalid " + f + " environment key.")
				}
			}
		}
		uriEnv, hasURI := field(e, "uri_env")
		if engine == "mongo" {
			only := true
			for _, k := range e.Keys() {
				if k != "engine" && k != "uri_env" {
					only = false
				}
			}
			if !truthy(uriEnv, hasURI) || !only {
				return nil, cfgErr("Mongo connections require only engine and uri_env.")
			}
			continue
		}
		var ok bool
		if truthy(uriEnv, hasURI) {
			ok = !e.Has("host") && !e.Has("port") && !e.Has("user_env") && !e.Has("password_env")
		} else {
			host, hasHost := e.Get("host")
			_, isStr := host.(string)
			u, hu := e.Get("user_env")
			p, hp := e.Get("password_env")
			ok = hasHost && isStr && truthy(u, hu) && truthy(p, hp)
		}
		if !ok {
			return nil, cfgErr("Postgres requires either uri_env or host/user_env/password_env.")
		}
		if host, has := e.Get("host"); has {
			s, _ := host.(string)
			if s == "" || hostBad.MatchString(s) {
				return nil, cfgErr("Invalid Postgres host.")
			}
		}
		if port, has := e.Get("port"); has {
			f, isNum := port.(float64)
			if !isNum || !jsv.IsInteger(f) || f <= 0 || f > 65535 {
				return nil, cfgErr("Invalid port.")
			}
		}
		if ssl, has := e.Get("ssl"); has {
			if _, isBool := ssl.(bool); !isBool {
				return nil, cfgErr("ssl must be true or false.")
			}
		}
	}
	for _, alias := range jsv.JSOrder(to.Keys()) {
		entryV, _ := to.Get(alias)
		e, _ := entryV.(*jsv.Object)
		conn, hasConn := e.Get("connection")
		connection, exists := co.Get(PropertyKey(conn, hasConn))
		connEntry, _ := connection.(*jsv.Object)
		isRedis := connEntry.Str("engine") == "redis"
		if err := input.KeysOnly(entryV, []string{"connection", "database", "environment", "shared_with", "notes"}, "target"); err != nil {
			if isRedis {
				return nil, cfgErr("Redis targets allow only connection, database, environment, shared_with and notes.")
			}
			return nil, err
		}
		if alias == "" || !exists {
			return nil, cfgErr("Target references an unknown connection.")
		}
		if isRedis {
			if _, ok := conn.(string); !ok {
				return nil, cfgErr("Redis targets require an exact connection name.")
			}
			if _, ok := redisuri.DBIndex(e.Str("database")); e.Has("database") && !ok {
				return nil, cfgErr(redisuri.IndexMessage)
			}
		} else if s := e.Str("database"); s == "" || strings.ContainsRune(s, 0) {
			return nil, cfgErr("Target requires an exact database name.")
		}
		switch env, _ := e.Get("environment"); env {
		case "production", "preprod", "beta", "local":
		default:
			return nil, cfgErr("Invalid target environment. Use production, beta or local.")
		}
		sw, _ := e.Get("shared_with")
		arr, ok := sw.([]any)
		if ok {
			for _, x := range arr {
				if _, isStr := x.(string); !isStr {
					ok = false
				}
			}
		}
		if !ok {
			return nil, cfgErr("shared_with must be a string array.")
		}
		if notes, has := e.Get("notes"); has {
			if _, isStr := notes.(string); !isStr {
				return nil, cfgErr("notes must be text.")
			}
		}
	}
	return &Config{Connections: co, Targets: to}, nil
}

// Base is a loaded configuration plus the private .env values (and URIs saved in the dashboard).
type Base struct {
	Config       *Config
	Env          *Env
	RedisIndexes *jsv.Object
}

// Env resolves credentials: the caller's environment first when it was sent, else the service
// process environment, then the private .env file.
type Env struct {
	File      map[string]string
	Caller    map[string]string
	HasCaller bool
	Process   func(string) (string, bool)
}

func (e *Env) Secret(key string) (string, error) {
	var v string
	var ok bool
	if e.HasCaller {
		v, ok = e.Caller[key]
	} else if e.Process != nil {
		v, ok = e.Process(key)
	}
	if !ok {
		v, ok = e.File[key]
	}
	if !ok || v == "" {
		return "", werr.New("CONFIG_ERROR", "A required private environment value is missing. Fill the configured environment keys.")
	}
	return v, nil
}

var errLoad = werr.New("CONFIG_ERROR", "Cannot load private config. Run db-work setup and edit config.json/.env in DB_WORK_HOME or ~/.db-work.")

// Load reads config.json (an empty config when missing and allowMissing) and .env from home.
func Load(home string, allowMissing bool, process func(string) (string, bool)) (*Base, error) {
	cfg := Empty()
	data, err := os.ReadFile(filepath.Join(home, "config.json"))
	switch {
	case err == nil:
		tree, perr := jsv.Parse(input.StripBOM(input.DecodeText(data)))
		if perr != nil {
			return nil, errLoad
		}
		if cfg, err = Validate(jsv.Reorder(tree)); err != nil {
			return nil, err
		}
	case errors.Is(err, fs.ErrNotExist) && allowMissing:
	default:
		return nil, errLoad
	}
	env := &Env{File: map[string]string{}, Process: process}
	data, err = os.ReadFile(filepath.Join(home, ".env"))
	switch {
	case err == nil:
		pairs, perr := ParseEnv(input.DecodeText(data))
		if perr != nil {
			return nil, perr
		}
		env.File = pairs.Vals
	case errors.Is(err, fs.ErrNotExist):
	default:
		return nil, errLoad
	}
	return &Base{Config: cfg, Env: env}, nil
}

// NormalizeEnvironment reports the retired preprod label as production.
func NormalizeEnvironment(env any) any {
	if env == "preprod" {
		return "production"
	}
	return env
}

// Target is the public description of a resolved alias.
type Target struct {
	Alias       string
	Engine      string
	Database    string
	Environment string
	SharedWith  []string
}

// Object returns the envelope form {alias, engine, database, environment, shared_with}.
func (t *Target) Object() *jsv.Object {
	shared := make([]any, len(t.SharedWith))
	for i, s := range t.SharedWith {
		shared[i] = s
	}
	var database any = t.Database
	if t.Engine == "redis" && t.Database == "" {
		database = nil
	}
	return jsv.Obj("alias", t.Alias, "engine", t.Engine, "database", database, "environment", t.Environment, "shared_with", shared)
}

// Connection is a validated connection entry.
type Connection struct {
	Engine      string
	URIEnv      string
	Host        string
	Port        int
	UserEnv     string
	PasswordEnv string
	SSL         *bool
}

func ConnectionFrom(o *jsv.Object) *Connection {
	c := &Connection{Engine: o.Str("engine"), URIEnv: o.Str("uri_env"), Host: o.Str("host"), UserEnv: o.Str("user_env"), PasswordEnv: o.Str("password_env")}
	if p, ok := o.Get("port"); ok {
		c.Port = int(p.(float64))
	}
	if s, ok := o.Get("ssl"); ok {
		b := s.(bool)
		c.SSL = &b
	}
	return c
}

// Resolve finds alias in a validated config.
func Resolve(cfg *Config, alias string) (*Target, *Connection, error) {
	entryV, ok := cfg.Targets.Get(alias)
	if !ok {
		return nil, nil, werr.New("UNKNOWN_TARGET", "Unknown target alias. Run db-work targets.")
	}
	entry := entryV.(*jsv.Object)
	conn, has := entry.Get("connection")
	connV, _ := cfg.Connections.Get(PropertyKey(conn, has))
	c := connV.(*jsv.Object)
	var shared []string
	sw, _ := entry.Get("shared_with")
	for _, s := range sw.([]any) {
		shared = append(shared, s.(string))
	}
	env, _ := NormalizeEnvironment(entry.Str("environment")).(string)
	return &Target{Alias: alias, Engine: c.Str("engine"), Database: entry.Str("database"), Environment: env, SharedWith: shared}, ConnectionFrom(c), nil
}

// Setup writes placeholder config.json and .env, refusing to overwrite either.
func Setup(home string, template []byte) (*jsv.Object, error) {
	tree, err := jsv.Parse(strings.TrimPrefix(input.DecodeUTF8(template), "\uFEFF"))
	if err != nil {
		return nil, werr.New("CONFIG_ERROR", "Cannot read valid setup template.")
	}
	tree = jsv.Reorder(tree)
	cfg, err := Validate(tree)
	if err != nil {
		return nil, err
	}
	content := string(jsv.MarshalIndent(tree)) + "\n"
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	for _, name := range []string{"config.json", ".env"} {
		if _, err := os.Lstat(filepath.Join(home, name)); err == nil {
			return nil, werr.New("CONFIG_EXISTS", "Setup refuses existing config.json or .env.")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	var keys []string
	seen := map[string]bool{}
	for _, name := range jsv.JSOrder(cfg.Connections.Keys()) {
		c, _ := cfg.Connections.Get(name)
		for _, f := range []string{"uri_env", "user_env", "password_env"} {
			if k := c.(*jsv.Object).Str(f); k != "" && !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	if err := writeNew(filepath.Join(home, "config.json"), content); err != nil {
		return nil, err
	}
	env := "# Private credentials; never share this file. Values are literal.\n"
	for i, k := range keys {
		if i > 0 {
			env += "\n"
		}
		env += k + "="
	}
	if err := writeNew(filepath.Join(home, ".env"), env+"\n"); err != nil {
		return nil, err
	}
	return jsv.Obj("home", home, "files", []any{"config.json", ".env"}), nil
}

func writeNew(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return werr.New("CONFIG_EXISTS", "Setup refuses existing config.json or .env.")
		}
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
