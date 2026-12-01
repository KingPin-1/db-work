// Package store keeps dashboard targets, history, checks and settings in personal.sqlite, with the
// schema and JSON layout 2.0.1 uses.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/engine"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/redis"
	"github.com/KingPin-1/db-work/internal/redisuri"
	"github.com/KingPin-1/db-work/internal/werr"
)

const schema = `PRAGMA journal_mode=WAL;
      CREATE TABLE IF NOT EXISTS targets(alias TEXT PRIMARY KEY, value TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS history(id INTEGER PRIMARY KEY, started INTEGER, command TEXT, target TEXT,
        outcome TEXT DEFAULT 'running', duration INTEGER, rows INTEGER, database TEXT);
      UPDATE history SET outcome='interrupted' WHERE outcome='running';
      CREATE INDEX IF NOT EXISTS history_started ON history(started);
      CREATE TABLE IF NOT EXISTS disabled(alias TEXT PRIMARY KEY);
      CREATE TABLE IF NOT EXISTS checks(alias TEXT PRIMARY KEY, started INTEGER, outcome TEXT, duration INTEGER, detail TEXT);
      CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT);`

// Store is the service's single writer to personal.sqlite.
type Store struct {
	DB      *sql.DB
	Home    string
	Process func(string) (string, bool)
	aliasMu sync.Mutex
	// Now is replaceable in tests.
	Now func() time.Time
}

// Open creates the home directory and the five tables, and marks runs left "running" as interrupted.
func Open(home string, process func(string) (string, bool)) (*Store, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(home, "personal.sqlite"))+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	var hasDatabase bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_table_info('history') WHERE name='database')`).Scan(&hasDatabase); err != nil {
		db.Close()
		return nil, err
	}
	if !hasDatabase {
		if _, err := db.Exec("ALTER TABLE history ADD COLUMN database TEXT"); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{DB: db, Home: home, Process: process, Now: time.Now}, nil
}

func (s *Store) Close() error { return s.DB.Close() }

// sqliteURI turns a file path into a SQLite file: URI. The path is escaped, so a "?", "#" or "%" in a
// folder name stays part of the name instead of starting the URI's options.
func sqliteURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive paths become file:///C:/...
	}
	return "file://" + (&url.URL{Path: p}).EscapedPath()
}

func (s *Store) nowMS() float64 { return float64(s.Now().UnixMilli()) }

func (s *Store) disabledSet() map[string]bool {
	out := map[string]bool{}
	rows, err := s.DB.Query("SELECT alias FROM disabled")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		rows.Scan(&a)
		out[a] = true
	}
	return out
}

// Setting reads one value; ok is false when it is not stored.
func (s *Store) Setting(key string) (string, bool) {
	var v sql.NullString
	if err := s.DB.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&v); err != nil || !v.Valid {
		return "", false
	}
	return v.String, true
}

// SetSetting writes one value; an empty value with clear removes it.
func (s *Store) SetSetting(key string, value *string) error {
	var err error
	if value == nil {
		_, err = s.DB.Exec("DELETE FROM settings WHERE key=?", key)
	} else {
		_, err = s.DB.Exec("INSERT OR REPLACE INTO settings VALUES (?, ?)", key, *value)
	}
	return err
}

// PruneHistory drops finished history older than days and the retired remote access code.
func (s *Store) PruneHistory(days int) int64 {
	res, err := s.DB.Exec("DELETE FROM history WHERE started < ? AND outcome != 'running'", int64(s.nowMS())-int64(days)*86400000)
	s.SetSetting("remote_code", nil)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	if n > 20000 {
		s.DB.Exec("VACUUM")
	}
	return n
}

// Config is config.json plus the dashboard targets.
func (s *Store) Config() (*config.Base, error) {
	base, err := config.Load(s.Home, true, s.Process)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query("SELECT * FROM targets")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var alias, value string
		if err := rows.Scan(&alias, &value); err != nil {
			return nil, err
		}
		item, err := jsv.Parse(value)
		if err != nil {
			return nil, err
		}
		o, ok := jsv.Reorder(item).(*jsv.Object)
		if !ok {
			return nil, fmt.Errorf("bad stored target")
		}
		apply(base, alias, o)
	}
	return base, rows.Err()
}

// AgentConfig is Config without disabled targets, as agents see it.
func (s *Store) AgentConfig() (*config.Base, error) {
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	for alias := range s.disabledSet() {
		base.Config.Targets.Delete(alias)
	}
	return base, nil
}

func apply(base *config.Base, alias string, item *jsv.Object) {
	key := "local-" + config.PropertyKey(item.Get("id"))
	connV, _ := item.Get("connection")
	base.Config.Connections.Set(key, connV)
	targetV, _ := item.Get("target")
	t := jsv.NewObject()
	if to, ok := targetV.(*jsv.Object); ok {
		t = to.Clone()
	}
	t.Set("connection", key)
	base.Config.Targets.Set(alias, t)
	if uri, ok := item.Get("uri"); ok && truthy(uri) {
		if co, ok := connV.(*jsv.Object); ok {
			base.Env.File[co.Str("uri_env")] = config.PropertyKey(uri, true)
		}
	}
}

func truthy(v any) bool {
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

// SetDisabled switches a target off or on for agents without touching its credentials.
func (s *Store) SetDisabled(alias any, disabled bool) (*jsv.Object, error) {
	s.aliasMu.Lock()
	defer s.aliasMu.Unlock()
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	key, isStr := alias.(string)
	if !isStr || !base.Config.Targets.Has(key) {
		return nil, werr.New("UNKNOWN_TARGET", "Unknown target alias.")
	}
	if disabled {
		s.DB.Exec("INSERT OR IGNORE INTO disabled VALUES (?)", key)
	} else {
		s.DB.Exec("DELETE FROM disabled WHERE alias=?", key)
	}
	return jsv.Obj("alias", key, "disabled", disabled), nil
}

// Delete removes a dashboard target with its saved credentials and last check. Targets from
// config.json live in that file, so they are refused here. History keeps its past rows.
func (s *Store) Delete(alias any) (*jsv.Object, error) {
	key, isStr := alias.(string)
	if !isStr || key == "" {
		return nil, werr.New("UNKNOWN_TARGET", "Unknown target alias.")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("DELETE FROM targets WHERE alias=?", key)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := tx.Exec("DELETE FROM checks WHERE alias=?", key); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	} else {
		tx.Rollback()
	}
	// Config reads the store, so it runs after the transaction ends.
	base, err := s.Config()
	inFile := err == nil && base.Config.Targets.Has(key)
	if n == 0 {
		if inFile {
			return nil, werr.Input("This connection comes from config.json. Remove it from that file, or disable it here.")
		}
		return nil, werr.New("UNKNOWN_TARGET", "Unknown target alias.")
	}
	// A config.json target with the same alias stays, and keeps its disabled setting.
	if !inFile {
		s.DB.Exec("DELETE FROM disabled WHERE alias=?", key)
	}
	return jsv.Obj("alias", key, "deleted", true), nil
}

var reservedKey = regexp.MustCompile(`^DB_WORK_(URI|DRAFT)_`)

func checkEnvKey(key any, allowEnv bool) error {
	if key == nil || key == "" {
		return nil
	}
	if !allowEnv {
		return werr.New("FORBIDDEN", "Remote browsers can add connections with a URI only. Use an environment variable on the computer running db-work.")
	}
	s, ok := key.(string)
	if !ok || reservedKey.MatchString(s) {
		return werr.Input("That environment variable name is reserved by db-work.")
	}
	return nil
}

var (
	mongoURIPattern = regexp.MustCompile(`^mongodb(?:\+srv)?://`)
	pgURIPattern    = regexp.MustCompile(`^postgres(?:ql)?://`)
	remoteTLSKey    = regexp.MustCompile(`^(tls|ssl).*(file|path|cert|key|ca|crl|password)`)
	remoteSSLKey    = regexp.MustCompile(`^ssl(cert|key|rootcert|crl|password)$`)
	remoteMech      = regexp.MustCompile(`(?i)^(mongodb-aws|mongodb-oidc|gssapi|mongodb-x509)$`)
)

// checkRemoteURI refuses URI options that would make the driver use this computer's own files or
// credentials; applied to URIs sent from other computers. The Go Mongo driver also splits options on
// ";", has no "#" fragment and allows "?" in a password, so those spellings are refused outright
// rather than parsed one way here and another way by the driver.
func checkRemoteURI(uri any) error {
	s := config.PropertyKey(uri, true)
	at := strings.LastIndexByte(s, '@')
	if strings.ContainsAny(s, "#;") || at >= 0 && strings.Contains(s[:at], "?") {
		return werr.New("FORBIDDEN", "From another computer, the URI must not contain # or ;, and a ? in the user name or password must be written as %3F.")
	}
	_, q, _ := strings.Cut(s, "?")
	for _, pair := range strings.Split(q, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		key, _ := url.QueryUnescape(strings.ReplaceAll(k, "+", " "))
		val, _ := url.QueryUnescape(strings.ReplaceAll(v, "+", " "))
		lk := strings.ToLower(strings.TrimSpace(key))
		banned := (lk == "authmechanism" && remoteMech.MatchString(strings.TrimSpace(val))) || lk == "authmechanismproperties" || remoteTLSKey.MatchString(lk) || remoteSSLKey.MatchString(lk)
		if banned {
			return werr.New("FORBIDDEN", "The URI option "+key+" is only accepted on the computer running db-work.")
		}
	}
	return nil
}

func uriMatchesEngine(uri, engineName any) bool {
	s, ok := uri.(string)
	if !ok {
		return false
	}
	switch engineName {
	case "mongo":
		return mongoURIPattern.MatchString(s)
	case "postgres":
		return pgURIPattern.MatchString(s)
	default:
		return false
	}
}

func isRedisURI(uri any) bool {
	s, _ := uri.(string)
	scheme, _, found := strings.Cut(jsv.Trim(s), ":")
	return found && (strings.EqualFold(scheme, "redis") || strings.EqualFold(scheme, "rediss"))
}

const redisDatabaseMessage = "Enter a Redis database index from 0 to 2147483647 without leading zeroes."

func checkCredentials(in *jsv.Object, allowEnv bool) error {
	uri, supplied := in.Get("uri")
	uriEnv, _ := in.Get("uri_env")
	engineName := in.Str("engine")
	redisScheme := isRedisURI(uri)
	if engineName != "redis" && !redisScheme {
		if err := checkEnvKey(uriEnv, allowEnv); err != nil {
			return err
		}
		if truthy(uri) && !allowEnv {
			return checkRemoteURI(uri)
		}
		return nil
	}
	if supplied {
		raw, _ := uri.(string)
		if !redisScheme && (mongoURIPattern.MatchString(raw) || pgURIPattern.MatchString(raw)) {
			return werr.Input("URI must match the selected engine.")
		}
		if !validRedisURI(raw) {
			if !allowEnv {
				return werr.New("FORBIDDEN", "This Redis URI is not allowed from another computer.")
			}
			return werr.Input("Invalid private Redis connection URI.")
		}
		if engineName != "redis" {
			return werr.Input("URI must match the selected engine.")
		}
	}
	if err := checkEnvKey(uriEnv, allowEnv); err != nil {
		return err
	}
	if db, present := in.Get("database"); present && !validRedisDatabase(db) {
		return werr.Input(redisDatabaseMessage)
	}
	if supplied {
		ep, _ := redisuri.Parse(in.Str("uri"))
		if _, err := ep.Database(in.Str("database")); err != nil {
			return werr.New("CONFIG_ERROR", err.Error())
		}
	}
	return nil
}

func redisDraftDatabase(uri, database any, hasDB bool, oldEntry *jsv.Object) (any, bool) {
	if raw, ok := uri.(string); ok && raw != "" {
		ep, _ := redisuri.Parse(raw)
		if ep.PathDB != "" {
			return ep.PathDB, true
		}
	}
	if hasDB {
		return database, true
	}
	return oldEntry.Get("database")
}

func validRedisDatabase(database any) bool {
	db, _ := database.(string)
	_, ok := redisuri.DBIndex(db)
	return ok
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func callerEnv(base *config.Base, v any) {
	o, ok := v.(*jsv.Object)
	if !ok || !truthy(v) {
		return
	}
	base.Env.HasCaller = true
	base.Env.Caller = map[string]string{}
	for _, k := range o.Keys() {
		if s, ok := o.Get(k); ok {
			if str, isStr := s.(string); isStr {
				base.Env.Caller[k] = str
			}
		}
	}
}

// SaveOptions control Save: test runs a doctor check first; allowEnv permits env-key credentials.
type SaveOptions struct {
	Test      bool
	AllowEnv  bool
	importing bool
	disabled  *bool
}

// Save adds, edits or renames a dashboard target. The connection check runs first, then the row is written
// only if nobody changed it meanwhile; the compare and the write are one transaction.
func (s *Store) Save(ctx context.Context, in *jsv.Object, opt SaveOptions) (*jsv.Object, error) {
	alias, _ := in.Get("alias")
	database, hasDB := in.Get("database")
	engineV, hasEngine := in.Get("engine")
	uri, _ := in.Get("uri")
	uriEnv, _ := in.Get("uri_env")
	editV, _ := in.Get("edit")
	edit := truthy(editV)
	envV, hasEnvironment := in.Get("environment")
	environment := config.NormalizeEnvironment(envV)
	aliasStr, isStr := alias.(string)
	if !isStr || jsv.Trim(aliasStr) == "" || jsv.UTF16Len(aliasStr) > 160 {
		return nil, werr.Input("Enter a target alias.")
	}
	source := aliasStr
	if in.Has("rename_from") {
		source = in.Str("rename_from")
		if editV != true || jsv.Trim(source) == "" || source == aliasStr {
			return nil, werr.Input("Renaming requires edit and a different existing alias.")
		}
	}
	renaming := source != aliasStr
	if (!edit || renaming) && strings.HasPrefix(aliasStr, "-") {
		return nil, werr.Input("Target alias cannot start with a hyphen.")
	}
	if hasEngine || !edit {
		if err := checkCredentials(in, opt.AllowEnv); err != nil {
			return nil, err
		}
	}
	before, hadRow := s.rowValue(source)
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	if envObj, ok := in.Get("env"); ok && opt.AllowEnv {
		callerEnv(base, envObj)
	}
	var oldConn *jsv.Object
	var oldEntry *jsv.Object
	if e, ok := base.Config.Targets.Get(source); ok {
		oldEntry = e.(*jsv.Object)
		c, _ := base.Config.Connections.Get(config.PropertyKey(oldEntry.Get("connection")))
		oldConn, _ = c.(*jsv.Object)
	}
	if edit && oldEntry == nil {
		return nil, werr.Input("Target no longer exists.")
	}
	if renaming && !hadRow {
		return nil, werr.Input("Rename this connection in config.json.")
	}
	if (!edit || renaming) && base.Config.Targets.Has(aliasStr) {
		return nil, werr.Input("Alias already exists. Use edit to change it.")
	}
	var previous *jsv.Object
	if hadRow {
		if p, err := jsv.Parse(before); err == nil {
			previous, _ = jsv.Reorder(p).(*jsv.Object)
		}
	}
	if edit && !hasEngine {
		engineV, hasEngine = oldConn.Get("engine")
		if err := checkCredentials(in.Clone().Set("engine", engineV), opt.AllowEnv); err != nil {
			return nil, err
		}
	}
	if edit && !opt.importing && !hasDB && oldConn.Str("engine") == engineV && engineV != "redis" {
		database, hasDB = oldEntry.Get("database")
	}
	if renaming {
		if !hasEnvironment {
			environment, hasEnvironment = oldEntry.Get("environment")
		}
		base.Config.Targets.Delete(source)
	}
	id := newID()
	if previous != nil && previous.Has("id") {
		id = config.PropertyKey(previous.Get("id"))
	}
	conn := jsv.NewObject()
	var savedURI any
	hasSaved := false
	switch {
	case truthy(uri):
		if engineV != "redis" && !uriMatchesEngine(uri, engineV) {
			return nil, werr.Input("URI must match the selected engine.")
		}
		if hasEngine {
			conn.Set("engine", engineV)
		}
		conn.Set("uri_env", "DB_WORK_URI_"+strings.ReplaceAll(id, "-", "_"))
		savedURI, hasSaved = uri, true
	case truthy(uriEnv):
		if hasEngine {
			conn.Set("engine", engineV)
		}
		conn.Set("uri_env", uriEnv)
	default:
		if oldConn == nil || oldConn.Str("engine") != engineV {
			return nil, werr.Input("Provide a URI or a URI environment variable.")
		}
		conn = oldConn.Clone()
		if previous != nil {
			savedURI, hasSaved = previous.Get("uri")
		}
	}
	created := s.nowMS()
	if previous != nil {
		if c, ok := previous.Get("created"); ok && c != nil {
			created, _ = c.(float64)
		}
	}
	target := jsv.NewObject()
	if oldEntry != nil {
		target = oldEntry.Clone()
	}
	if conn.Str("engine") == "redis" && !opt.importing {
		var oldRedisEntry *jsv.Object
		if oldConn.Str("engine") == "redis" {
			oldRedisEntry = oldEntry
		}
		database, hasDB = redisDraftDatabase(uri, database, hasDB, oldRedisEntry)
	}
	setOrDelete(target, "database", database, hasDB)
	setOrDelete(target, "environment", environment, hasEnvironment && environment != nil)
	if oldEntry != nil {
		sw, _ := oldEntry.Get("shared_with")
		target.Set("shared_with", sw)
	} else {
		target.Set("shared_with", []any{})
	}
	item := jsv.Obj("id", id, "created", created, "connection", conn)
	if hasSaved && savedURI != nil {
		item.Set("uri", savedURI)
	}
	item.Set("target", target)
	apply(base, aliasStr, item)
	if _, err := config.Validate(configTree(base.Config)); err != nil {
		return nil, err
	}
	var pendingCheck *checkRecord
	needsRenameCheck := renaming && (truthy(uri) || truthy(uriEnv) || target.Str("database") != oldEntry.Str("database"))
	if opt.Test && (needsRenameCheck || !renaming && (truthy(uri) || edit)) {
		started := s.nowMS()
		var id int64
		if !renaming {
			id = s.startHistory(started, "doctor", aliasStr)
		}
		check := engine.CheckTarget(ctx, base, aliasStr)
		record := s.completeHistory(id, started, check)
		record.detail = string(jsv.Marshal(CheckSummary(check)))
		pendingCheck = &record
		if ok, _ := check.Get("ok"); ok != true {
			e, _ := check.Get("error")
			eo := e.(*jsv.Object)
			return nil, werr.New(eo.Str("code"), eo.Str("message"))
		}
	}
	if err := s.saveWithCheck(ctx, aliasStr, source, before, hadRow, string(jsv.Marshal(item)), pendingCheck, opt.disabled); err != nil {
		return nil, err
	}
	out := jsv.Obj("alias", aliasStr)
	if hasDB {
		out.Set("database", database)
	}
	if environment != nil {
		out.Set("environment", environment)
	}
	if hasEngine {
		out.Set("engine", engineV)
	}
	return out, nil
}

// saveIfUnchanged writes the row only if it still matches the snapshot taken before the connection
// check; the compare and the write are one transaction.
func (s *Store) saveIfUnchanged(ctx context.Context, alias, before string, hadRow bool, value string) error {
	return s.saveWithCheck(ctx, alias, alias, before, hadRow, value, nil, nil)
}

func (s *Store) saveWithCheck(ctx context.Context, alias, source, before string, hadRow bool, value string, check *checkRecord, disabled *bool) error {
	if source != alias {
		s.aliasMu.Lock()
		defer s.aliasMu.Unlock()
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var now string
	err = tx.QueryRow("SELECT value FROM targets WHERE alias=?", source).Scan(&now)
	exists := err == nil
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if exists != hadRow || now != before {
		return werr.Input("Target changed during setup. Refresh and retry.")
	}
	if source != alias {
		if err := s.renameTarget(tx, source, alias, value, check == nil); err != nil {
			return err
		}
	} else if _, err := tx.Exec("INSERT OR REPLACE INTO targets VALUES (?, ?)", alias, value); err != nil {
		return err
	}
	if disabled != nil {
		statement := "DELETE FROM disabled WHERE alias=?"
		if *disabled {
			statement = "INSERT OR IGNORE INTO disabled VALUES (?)"
		}
		if _, err := tx.Exec(statement, alias); err != nil {
			return err
		}
	}
	if check != nil {
		if _, err := tx.Exec(writeCheck, alias, check.started, check.outcome, check.duration, check.detail); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) renameTarget(tx *sql.Tx, source, alias, value string, keepCheck bool) error {
	base, err := config.Load(s.Home, true, s.Process)
	if err != nil {
		return err
	}
	var taken bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM targets WHERE alias=?)", alias).Scan(&taken); err != nil {
		return err
	}
	if taken || base.Config.Targets.Has(alias) {
		return werr.Input("Alias already exists. Use edit to change it.")
	}
	if _, err := tx.Exec("UPDATE targets SET alias=?, value=? WHERE alias=?", alias, value, source); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM disabled WHERE alias=?", alias); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO disabled SELECT ? FROM disabled WHERE alias=?", alias, source); err != nil {
		return err
	}
	if !base.Config.Targets.Has(source) {
		if _, err := tx.Exec("DELETE FROM disabled WHERE alias=?", source); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("DELETE FROM checks WHERE alias=?", alias); err != nil {
		return err
	}
	if keepCheck {
		_, err = tx.Exec("UPDATE checks SET alias=? WHERE alias=?", alias, source)
	} else {
		_, err = tx.Exec("DELETE FROM checks WHERE alias=?", source)
	}
	return err
}

func setOrDelete(o *jsv.Object, k string, v any, has bool) {
	if has {
		o.Set(k, v)
	} else if o.Has(k) {
		// JavaScript kept the key with an undefined value, which JSON.stringify drops.
		o.Delete(k)
	}
}

func configTree(c *config.Config) *jsv.Object {
	return jsv.Obj("version", 1.0, "connections", c.Connections, "targets", c.Targets)
}

func (s *Store) rowValue(alias string) (string, bool) {
	var v string
	if err := s.DB.QueryRow("SELECT value FROM targets WHERE alias=?", alias).Scan(&v); err != nil {
		return "", false
	}
	return v, true
}

// encodeURIComponent escapes everything except A-Z a-z 0-9 - _ . ! ~ * ' ( ).
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

var sslmodeParam = regexp.MustCompile(`(?i)[?&]sslmode=`)

// CredentialURI is the target's full URI, or "" when its credential is not set.
func (s *Store) CredentialURI(base *config.Base, conn *config.Connection, connObj *jsv.Object, t *config.Target) string {
	value := func(key string) string {
		v, err := base.Env.Secret(key)
		if err != nil {
			return ""
		}
		return v
	}
	if conn.URIEnv != "" {
		uri := value(conn.URIEnv)
		if ssl, ok := connObj.Get("ssl"); uri != "" && conn.Engine == "postgres" && ok && ssl == true && !sslmodeParam.MatchString(uri) {
			sep := "?"
			if strings.Contains(uri, "?") {
				sep = "&"
			}
			return uri + sep + "sslmode=require"
		}
		return uri
	}
	if conn.Engine != "postgres" {
		return ""
	}
	user, pass := value(conn.UserEnv), value(conn.PasswordEnv)
	if user == "" || pass == "" {
		return ""
	}
	host := conn.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := "5432"
	if p, ok := connObj.Get("port"); ok {
		port = config.PropertyKey(p, true)
	}
	out := "postgres://" + encodeURIComponent(user) + ":" + encodeURIComponent(pass) + "@" + host + ":" + port + "/" + encodeURIComponent(t.Database)
	if ssl, _ := connObj.Get("ssl"); truthy(ssl) {
		out += "?sslmode=require"
	}
	return out
}

func resolve(base *config.Base, alias string) (*config.Target, *config.Connection, *jsv.Object) {
	t, c, err := config.Resolve(base.Config, alias)
	if err != nil {
		return nil, nil, nil
	}
	entry, _ := base.Config.Targets.Get(alias)
	co, _ := base.Config.Connections.Get(config.PropertyKey(entry.(*jsv.Object).Get("connection")))
	return t, c, co.(*jsv.Object)
}

// URI is one target's full connection URI, as Export writes it, for the dashboard's Copy URI on
// the computer running db-work. It is never stored.
func (s *Store) URI(alias any) (*jsv.Object, error) {
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	key, isStr := alias.(string)
	if !isStr || !base.Config.Targets.Has(key) {
		return nil, werr.New("UNKNOWN_TARGET", "Unknown target alias.")
	}
	t, c, co := resolve(base, key)
	if t == nil {
		return nil, werr.New("CONFIG_ERROR", "This connection's configuration is invalid.")
	}
	uri := s.CredentialURI(base, c, co, t)
	if uri == "" {
		return nil, werr.New("CONFIG_ERROR", "This connection's credential is not set, so there is no URI to copy.")
	}
	return jsv.Obj("alias", key, "uri", uri), nil
}

// Export builds the shareable connections file, with plain-text URIs.
func (s *Store) Export(callerEnvV any) (*jsv.Object, []any, error) {
	base, err := s.Config()
	if err != nil {
		return nil, nil, err
	}
	callerEnv(base, callerEnvV)
	disabled := s.disabledSet()
	var targets, missing []any
	for _, alias := range jsv.JSOrder(base.Config.Targets.Keys()) {
		t, c, co := resolve(base, alias)
		item := jsv.Obj("alias", alias, "engine", t.Engine)
		if t.Database != "" {
			item.Set("database", t.Database)
		}
		item.Set("environment", t.Environment)
		if disabled[alias] {
			item.Set("disabled", true)
		}
		if uri := s.CredentialURI(base, c, co, t); uri != "" {
			item.Set("uri", uri)
		} else {
			key := c.URIEnv
			if key == "" {
				key = "DB_WORK_" + regexp.MustCompile(`[^A-Z0-9]`).ReplaceAllString(strings.ToUpper(alias), "_") + "_URI"
			}
			item.Set("uri_env", key)
			missing = append(missing, alias)
		}
		targets = append(targets, item)
	}
	if targets == nil {
		targets = []any{}
	}
	if missing == nil {
		missing = []any{}
	}
	file := jsv.Obj("db_work_export", 1.0, "exported_at", s.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "targets", targets)
	return file, missing, nil
}

// ImportOptions control Import. KeepDisabled is the CLI behaviour in v3 (difference 3).
type ImportOptions struct {
	Replace      bool
	Aliases      []string
	HasAliases   bool
	AllowEnv     bool
	KeepDisabled bool
}

func isExportFile(v any) (*jsv.Object, []any, bool) {
	o, ok := v.(*jsv.Object)
	if !ok {
		return nil, nil, false
	}
	if n, _ := o.Get("db_work_export"); n != 1.0 {
		return nil, nil, false
	}
	t, _ := o.Get("targets")
	arr, ok := t.([]any)
	return o, arr, ok
}

// Import saves targets from a connections file without testing them.
func (s *Store) Import(ctx context.Context, file any, opt ImportOptions) (*jsv.Object, error) {
	_, entries, ok := isExportFile(file)
	if !ok {
		return nil, werr.Input("This is not a db-work connections file.")
	}
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	results := []any{}
	for _, e := range entries {
		eo, _ := e.(*jsv.Object)
		alias := eo.Str("alias")
		if opt.HasAliases {
			found := false
			for _, a := range opt.Aliases {
				if a == alias {
					found = true
				}
			}
			if !found {
				continue
			}
		}
		exists := base.Config.Targets.Has(alias)
		if exists && !opt.Replace {
			results = append(results, jsv.Obj("alias", alias, "result", "skipped", "message", "Alias already exists."))
			continue
		}
		res, err := s.importOne(ctx, eo, alias, exists, opt)
		if err != nil {
			msg := "Invalid entry."
			if we, ok := err.(*werr.Error); ok {
				msg = we.Message
			}
			results = append(results, jsv.Obj("alias", alias, "result", "failed", "message", msg))
			continue
		}
		results = append(results, res)
	}
	return jsv.Obj("results", results), nil
}

func (s *Store) importOne(ctx context.Context, eo *jsv.Object, alias string, exists bool, opt ImportOptions) (*jsv.Object, error) {
	if err := input.KeysOnly(eo, []string{"alias", "engine", "database", "environment", "uri", "uri_env", "disabled"}, "imported target"); err != nil {
		return nil, err
	}
	uri, _ := eo.Get("uri")
	uriEnv, _ := eo.Get("uri_env")
	redis := eo.Str("engine") == "redis" || isRedisURI(uri)
	if !truthy(uri) && !truthy(uriEnv) && !(redis && eo.Has("uri")) {
		return nil, werr.Input("Imported target has no URI or environment variable.")
	}
	in := jsv.Obj("alias", alias)
	for _, k := range []string{"engine", "database", "environment"} {
		if v, ok := eo.Get(k); ok {
			in.Set(k, v)
		}
	}
	if redis {
		for _, key := range []string{"uri", "uri_env"} {
			if v, ok := eo.Get(key); ok {
				in.Set(key, v)
			}
		}
	} else if truthy(uri) {
		in.Set("uri", uri)
	} else {
		in.Set("uri_env", uriEnv)
	}
	in.Set("edit", exists)
	saveOpt := SaveOptions{AllowEnv: opt.AllowEnv, importing: true}
	disabled, _ := eo.Get("disabled")
	if disabled == true || exists && !opt.KeepDisabled {
		value := disabled == true
		saveOpt.disabled = &value
	}
	if _, err := s.Save(ctx, in, saveOpt); err != nil {
		return nil, err
	}
	res := jsv.Obj("alias", alias, "result", map[bool]string{true: "replaced", false: "imported"}[exists])
	if !truthy(uri) {
		res.Set("needs_env", uriEnv)
	}
	return res, nil
}

const writeCheck = "INSERT OR REPLACE INTO checks VALUES (?,?,?,?,?)"

const writeDashboardCheck = `INSERT OR REPLACE INTO checks
	SELECT ?,?,?,?,? WHERE EXISTS (SELECT 1 FROM targets WHERE alias=? AND value=?)`

type checkRecord struct {
	started, duration int64
	outcome, detail   string
}

// Run executes one investigation command, recording it in history (and in checks for doctor).
func (s *Store) Run(ctx context.Context, args []string, getConfig engine.GetConfig, inputText engine.InputText, allowDisabled, withDetail bool) (*jsv.Object, error) {
	started := s.nowMS()
	parsed, err := engine.ParseArgs(args)
	if err != nil {
		return nil, err
	}
	alias, hasAlias := "", false
	if len(parsed.Positions) > 0 {
		alias, hasAlias = parsed.Positions[0], true
	}
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	id := s.startHistory(started, cmd, alias)
	var checkedRow string
	var dashboardCheck bool
	if cmd == "doctor" && hasAlias {
		checkedRow, dashboardCheck = s.rowValue(alias)
	}
	blocked := !allowDisabled && hasAlias && s.disabledSet()[alias]
	get := getConfig
	if blocked {
		get = func() (*config.Base, error) {
			return nil, werr.New("TARGET_DISABLED", "This connection is disabled. Enable it on the db-work Connections page to use it.")
		}
	}
	if inputText == nil {
		inputText = func(_, name string) (string, error) { return input.ReadText(name, nil) }
	}
	env := engine.Execute(ctx, args, get, inputText, withDetail)
	check := s.completeHistory(id, started, env)
	if cmd == "doctor" && hasAlias && !blocked && check.outcome != "UNKNOWN_TARGET" {
		check.detail = string(jsv.Marshal(CheckSummary(env)))
		if dashboardCheck {
			s.DB.Exec(writeDashboardCheck, alias, check.started, check.outcome, check.duration, check.detail, alias, checkedRow)
		} else {
			s.DB.Exec(writeCheck, alias, check.started, check.outcome, check.duration, check.detail)
		}
	}
	return env, nil
}

func (s *Store) startHistory(started float64, command, alias string) int64 {
	res, err := s.DB.Exec("INSERT INTO history(started,command,target) VALUES (?,?,?)", int64(started), command, alias)
	if err != nil {
		return 0
	}
	id, _ := res.LastInsertId()
	return id
}

func (s *Store) completeHistory(id int64, started float64, env *jsv.Object) checkRecord {
	duration := int64(s.nowMS() - started)
	outcome := "ok"
	if ok, _ := env.Get("ok"); ok != true {
		e, _ := env.Get("error")
		outcome = e.(*jsv.Object).Str("code")
	}
	check := checkRecord{started: int64(started), duration: duration, outcome: outcome}
	if id == 0 {
		return check
	}
	count, _ := env.Get("count")
	var database any
	targetValue, _ := env.Get("target")
	if t, ok := targetValue.(*jsv.Object); ok && t.Str("engine") == "redis" {
		if db := t.Str("database"); db != "" {
			database = db
		}
	}
	s.DB.Exec("UPDATE history SET outcome=?,duration=?,rows=?,database=? WHERE id=?", outcome, duration, int64(count.(float64)), database, id)
	// A mistyped command can put query text where the alias belongs; history keeps only real aliases.
	if outcome == "UNKNOWN_TARGET" {
		s.DB.Exec("UPDATE history SET target='' WHERE id=?", id)
	}
	return check
}

// TestDraft checks connection details from the Add/Edit dialog without saving or recording them.
func (s *Store) TestDraft(ctx context.Context, in *jsv.Object, allowEnv bool) (*jsv.Object, error) {
	alias, _ := in.Get("alias")
	engineV, hasEngine := in.Get("engine")
	database, hasDB := in.Get("database")
	uri, _ := in.Get("uri")
	uriEnv, _ := in.Get("uri_env")
	if err := checkCredentials(in, allowEnv); err != nil {
		return nil, err
	}
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	if envObj, ok := in.Get("env"); ok && allowEnv {
		callerEnv(base, envObj)
	}
	conn := jsv.NewObject()
	switch {
	case truthy(uri):
		if engineV != "redis" && !uriMatchesEngine(uri, engineV) {
			return nil, werr.Input("URI must match the selected engine.")
		}
		if hasEngine {
			conn.Set("engine", engineV)
		}
		conn.Set("uri_env", "DB_WORK_DRAFT_URI")
		base.Env.File["DB_WORK_DRAFT_URI"] = uri.(string)
	case truthy(uriEnv):
		if hasEngine {
			conn.Set("engine", engineV)
		}
		conn.Set("uri_env", uriEnv)
	default:
		a, ok := alias.(string)
		if !ok || !base.Config.Targets.Has(a) {
			return nil, werr.Input("Provide a URI or a URI environment variable.")
		}
		_, _, co := resolve(base, a)
		if co.Str("engine") != engineV {
			return nil, werr.Input("Provide a URI to change the engine.")
		}
		conn = co
	}
	if conn.Str("engine") == "redis" {
		var oldEntry *jsv.Object
		if a := in.Str("alias"); base.Config.Targets.Has(a) {
			t, _, _ := resolve(base, a)
			if t.Engine == "redis" {
				existing, _ := base.Config.Targets.Get(a)
				oldEntry = existing.(*jsv.Object)
			}
		}
		database, hasDB = redisDraftDatabase(uri, database, hasDB, oldEntry)
	}
	envV, _ := in.Get("environment")
	if !truthy(envV) {
		envV = "local"
	}
	draftConnection := "draft-connection"
	if conn.Str("engine") == "redis" && base.Config.Connections.Has(draftConnection) {
		draftConnection += "-" + newID()
	}
	base.Config.Connections.Set(draftConnection, conn)
	draft := jsv.Obj("connection", draftConnection)
	if hasDB {
		draft.Set("database", database)
	}
	draft.Set("environment", config.NormalizeEnvironment(envV)).Set("shared_with", []any{})
	base.Config.Targets.Set("draft:test", draft)
	if _, err := config.Validate(configTree(base.Config)); err != nil {
		return nil, err
	}
	env := engine.CheckTarget(ctx, base, "draft:test")
	env.Set("check", CheckSummary(env))
	return env, nil
}

// TargetsView lists every target with its dashboard state.
func (s *Store) TargetsView(only string, hasOnly bool) ([]any, error) {
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	disabled := s.disabledSet()
	saved := map[string]*jsv.Object{}
	if rows, err := s.DB.Query("SELECT alias, value FROM targets"); err == nil {
		for rows.Next() {
			var a, v string
			rows.Scan(&a, &v)
			if p, err := jsv.Parse(v); err == nil {
				saved[a], _ = jsv.Reorder(p).(*jsv.Object)
			}
		}
		rows.Close()
	}
	type check struct {
		started, duration sql.NullFloat64
		outcome, detail   sql.NullString
	}
	checks := map[string]check{}
	if rows, err := s.DB.Query("SELECT alias, started, outcome, duration, detail FROM checks"); err == nil {
		for rows.Next() {
			var a string
			var c check
			rows.Scan(&a, &c.started, &c.outcome, &c.duration, &c.detail)
			checks[a] = c
		}
		rows.Close()
	}
	out := []any{}
	for _, alias := range jsv.JSOrder(base.Config.Targets.Keys()) {
		if hasOnly && alias != only {
			continue
		}
		t, c, co := resolve(base, alias)
		item := saved[alias]
		uri := s.CredentialURI(base, c, co, t)
		var problem string
		configured := t.Database
		if t.Engine == "redis" && uri != "" {
			ep, err := redisuri.Parse(uri)
			if err != nil {
				problem = err.Error()
				t.Database = ""
			} else if problem = ep.IndexConflict(t.Database); problem != "" {
				t.Database = ""
			} else {
				t.Database, _ = ep.Database(t.Database)
			}
		}
		row := t.Object()
		if t.Engine == "redis" {
			row.Set("configured_database", nil)
			if configured != "" {
				row.Set("configured_database", configured)
			}
		}
		if problem != "" {
			row.Set("problem", problem)
		}
		project := "other"
		if i := strings.IndexByte(alias, ':'); i >= 0 {
			project = alias[:i]
		}
		itemURI, _ := item.Get("uri")
		hasSavedURI := item != nil && truthy(itemURI)
		row.Set("project", project).Set("disabled", disabled[alias])
		if item != nil {
			row.Set("source", "dashboard")
		} else {
			row.Set("source", "config.json")
		}
		if hasSavedURI {
			row.Set("credential", "saved").Set("env_key", nil)
		} else {
			row.Set("credential", "env")
			// 2.0.1: connection.uri_env ?? connection.password_env, and no key at all when neither exists.
			if v, ok := co.Get("uri_env"); ok && v != nil {
				row.Set("env_key", v)
			} else if v, ok := co.Get("password_env"); ok {
				row.Set("env_key", v)
			}
		}
		row.Set("credential_set", uri != "")
		row.Set("host", nil)
		if c.Engine != "redis" || validRedisURI(uri) {
			if h, ok := hostOf(uri); ok {
				row.Set("host", h)
			}
		}
		if created, ok := item.Get("created"); item != nil && ok && created != nil {
			row.Set("created", created)
		} else {
			row.Set("created", nil)
		}
		if ch, ok := checks[alias]; ok {
			lc := jsv.Obj("started", nullNum(ch.started), "outcome", nullStr(ch.outcome), "duration", nullNum(ch.duration))
			if d, err := jsv.Parse(ch.detail.String); err == nil {
				if do, ok := jsv.Reorder(d).(*jsv.Object); ok {
					for _, k := range do.Keys() {
						v, _ := do.Get(k)
						lc.Set(k, v)
					}
				}
			}
			row.Set("last_check", lc)
		} else {
			row.Set("last_check", nil)
		}
		out = append(out, row)
	}
	return out, nil
}

func nullNum(n sql.NullFloat64) any {
	if !n.Valid {
		return nil
	}
	return n.Float64
}

func nullStr(n sql.NullString) any {
	if !n.Valid {
		return nil
	}
	return n.String
}

var hostChars = regexp.MustCompile(`^[A-Za-z0-9.\-_:\[\],%]+$`)
var schemePrefix = regexp.MustCompile(`(?i)^[a-z+]+://`)

// hostOf is the host and port of a URI, taken after the last "@" so a password never shows.
func hostOf(uri string) (string, bool) {
	rest := schemePrefix.ReplaceAllString(uri, "")
	after := rest[strings.LastIndexByte(rest, '@')+1:]
	if i := strings.IndexAny(after, "/?#"); i >= 0 {
		after = after[:i]
	}
	return after, hostChars.MatchString(after)
}

func validRedisURI(uri string) bool {
	_, err := redisuri.Parse(uri)
	return err == nil
}

func redisURIChange(mine, incoming string, sameEngine bool) string {
	if mine == "" {
		return "Different URI: yours has no credential set"
	}
	if !sameEngine {
		return "Different URI: credentials"
	}
	a, errA := redisuri.Parse(mine)
	b, errB := redisuri.Parse(incoming)
	if errA != nil || errB != nil {
		return "Different URI: yours is invalid"
	}
	var changed []string
	if a.Host != b.Host || a.Port != b.Port {
		changed = append(changed, "host")
	}
	if (a.HasAuth || b.HasAuth) && a.Username != b.Username {
		changed = append(changed, "user")
	}
	if a.TLS != b.TLS {
		changed = append(changed, "TLS")
	}
	if a.PathDB != b.PathDB {
		changed = append(changed, "database index in URI")
	}
	if a.HasAuth != b.HasAuth || a.Password != b.Password {
		changed = append(changed, "credentials")
	}
	if len(changed) == 0 {
		return "Different URI: spelling"
	}
	return "Different URI: " + strings.Join(changed, ", ")
}

var uriParts = regexp.MustCompile(`(?i)^([a-z+]+)://(?:([^:@/]*)(?::[^@/]*)?@)?([^/?#]+)(/[^?#]*)?(\?[^#]*)?`)

// ImportPreview compares a connections file with the current targets without saving anything.
func (s *Store) ImportPreview(file any, allowEnv bool) ([]any, error) {
	_, entries, ok := isExportFile(file)
	if !ok {
		return nil, werr.Input("This is not a db-work connections file.")
	}
	base, err := s.Config()
	if err != nil {
		return nil, err
	}
	disabledNow := s.disabledSet()
	type parts struct{ user, host, path, query string }
	split := func(uri string) (*parts, error) {
		m := uriParts.FindStringSubmatch(uri)
		if m == nil {
			return nil, nil
		}
		user, err := decodeURIComponent(m[2])
		if err != nil {
			return nil, err
		}
		return &parts{user, m[3], m[4], m[5]}, nil
	}
	out := []any{}
	for _, e := range entries {
		eo, _ := e.(*jsv.Object)
		alias := eo.Str("alias")
		eng, _ := eo.Get("engine")
		db, _ := eo.Get("database")
		envV, _ := eo.Get("environment")
		dis, _ := eo.Get("disabled")
		shown := jsv.Obj("alias", alias, "engine", eng, "database", db, "environment", config.NormalizeEnvironment(envV), "disabled", dis == true)
		with := func(kind string, changes []any, needs any) *jsv.Object {
			o := shown.Clone().Set("kind", kind)
			if changes != nil {
				o.Set("changes", changes)
			}
			if needs != "omit" {
				o.Set("needs", needs)
			}
			return o
		}
		uri, _ := eo.Get("uri")
		uriEnv, _ := eo.Get("uri_env")
		redis := eng == "redis" || isRedisURI(uri)
		if redis {
			if eng == "redis" && !validRedisDatabase(db) {
				shown.Set("database", nil)
			}
			if err := checkCredentials(eo, allowEnv); err != nil {
				out = append(out, with("invalid", []any{err.(*werr.Error).Message}, "omit"))
				continue
			}
		}
		_, dbStr := db.(string)
		if alias == "" || (eng != "mongo" && eng != "postgres" && eng != "redis") || (eng != "redis" && !dbStr) || !(truthy(uri) || truthy(uriEnv)) {
			out = append(out, with("invalid", []any{"This entry is incomplete and cannot be imported."}, "omit"))
			continue
		}
		if !redis && truthy(uri) && !allowEnv {
			if err := checkRemoteURI(uri); err != nil {
				out = append(out, with("invalid", []any{err.(*werr.Error).Message}, "omit"))
				continue
			}
		}
		uriEnvStr := config.PropertyKey(uriEnv, uriEnv != nil)
		if !truthy(uri) && (!allowEnv || reservedKey.MatchString(uriEnvStr)) {
			msg := "Entries without a URI can only be imported on the computer running db-work."
			if allowEnv {
				msg = "This entry refers to an internal db-work variable."
			}
			out = append(out, with("invalid", []any{msg}, "omit"))
			continue
		}
		var needs any
		if !truthy(uri) {
			pv := ""
			if s.Process != nil {
				pv, _ = s.Process(uriEnvStr)
			}
			if pv == "" && base.Env.File[uriEnvStr] == "" {
				needs = uriEnv
			}
		}
		if !base.Config.Targets.Has(alias) {
			kind := "new"
			if needs != nil {
				kind = "nocred"
			}
			out = append(out, with(kind, nil, needs))
			continue
		}
		t, c, co := resolve(base, alias)
		changes := []any{}
		if t.Engine != eng {
			changes = append(changes, "Engine: "+t.Engine+" → "+config.PropertyKey(eng, true))
		}
		if eng == "redis" && !eo.Has("database") {
			db = ""
		}
		if t.Database != db && (eng == "redis" || t.Engine == "redis") {
			changes = append(changes, "Database index differs")
		} else if t.Database != db {
			changes = append(changes, "Database: "+t.Database+" → "+config.PropertyKey(db, true))
		}
		shownEnv, _ := shown.Get("environment")
		if t.Environment != shownEnv {
			changes = append(changes, "Environment: "+t.Environment+" → "+config.PropertyKey(shownEnv, shownEnv != nil))
		}
		if truthy(uri) && !allowEnv {
			// Comparing with the saved URI would let another computer confirm a password guess.
			changes = append(changes, "URI not compared from another computer")
		} else if truthy(uri) {
			mine := s.CredentialURI(base, c, co, t)
			if mine != uri && (eng == "redis" || t.Engine == "redis") {
				changes = append(changes, redisURIChange(mine, config.PropertyKey(uri, true), eng == t.Engine))
			} else if mine != uri {
				var a, b *parts
				var err error
				if mine != "" {
					if a, err = split(mine); err != nil {
						return nil, err
					}
				}
				if b, err = split(config.PropertyKey(uri, true)); err != nil {
					return nil, err
				}
				var what []string
				if a == nil {
					what = append(what, "yours has no credential set")
				} else if b != nil {
					if a.user != b.user {
						what = append(what, "user")
					}
					if a.host != b.host {
						what = append(what, "host")
					}
					if len(what) == 0 {
						if a.path != b.path || a.query != b.query {
							what = append(what, "options")
						} else {
							what = append(what, "password")
						}
					}
				}
				suffix := ""
				if a != nil {
					suffix = " differ"
					if len(what) <= 1 {
						suffix += "s"
					}
				}
				changes = append(changes, "Different URI: "+strings.Join(what, " and ")+suffix)
			}
		} else if c.URIEnv != uriEnvStr {
			changes = append(changes, "Credential variable: "+uriEnvStr)
		}
		if disabledNow[alias] != (dis == true) {
			if dis == true {
				changes = append(changes, "Disabled in the file")
			} else {
				changes = append(changes, "Enabled in the file")
			}
		}
		kind := "same"
		if len(changes) > 0 {
			kind = "differs"
		}
		out = append(out, with(kind, changes, needs))
	}
	return out, nil
}

func decodeURIComponent(s string) (string, error) {
	v, ok := jsv.DecodeURIComponent(s)
	if !ok {
		return "", fmt.Errorf("URIError: malformed URI sequence")
	}
	return v, nil
}

type historyRow struct {
	id                                 int64
	started                            float64
	command, target, outcome, database sql.NullString
	duration, rows                     sql.NullFloat64
}

func (r historyRow) object(withID bool) *jsv.Object {
	o := jsv.NewObject()
	if withID {
		o.Set("id", float64(r.id))
	}
	if r.database.Valid {
		o.Set("database", r.database.String)
	}
	o.Set("started", r.started).Set("command", nullStr(r.command)).Set("target", nullStr(r.target)).Set("outcome", nullStr(r.outcome)).Set("duration", nullNum(r.duration)).Set("rows", nullNum(r.rows))
	return o
}

// Stats totals history for the Activity page.
func (s *Store) Stats(rangeName, target, command, tz string) (*jsv.Object, error) {
	specs := map[string][2]float64{"24h": {24, 3600e3}, "7d": {7, 864e5}, "14d": {14, 864e5}, "30d": {30, 864e5}}
	spec, ok := specs[rangeName]
	if !ok {
		return nil, werr.Input("Unknown range.")
	}
	n, size := spec[0], spec[1]
	offset := jsv.ToNumber(tz) * 60e3
	if math.IsNaN(offset) || offset == 0 {
		offset = 0
	}
	now := s.nowMS()
	current := math.Floor((now-offset)/size)*size + offset
	start := current - (n-1)*size
	previousStart := start - n*size
	clauses := []string{"started >= ?", "outcome != 'running'"}
	values := []any{previousStart}
	if target != "" {
		clauses = append(clauses, "target = ?")
		values = append(values, target)
	}
	if command != "" {
		clauses = append(clauses, "command = ?")
		values = append(values, command)
	}
	rows, err := s.DB.Query("SELECT started, command, target, outcome, duration, rows, database FROM history WHERE "+strings.Join(clauses, " AND ")+" ORDER BY started", values...)
	if err != nil {
		return nil, err
	}
	var all []historyRow
	for rows.Next() {
		var r historyRow
		var started sql.NullFloat64
		rows.Scan(&started, &r.command, &r.target, &r.outcome, &r.duration, &r.rows, &r.database)
		r.started = started.Float64
		all = append(all, r)
	}
	rows.Close()
	pct := func(list []float64, p float64) any {
		if len(list) == 0 {
			return nil
		}
		sorted := append([]float64{}, list...)
		sort.Float64s(sorted)
		return sorted[max(0, int(math.Ceil(p*float64(len(sorted))))-1)]
	}
	totals := func(list []historyRow) *jsv.Object {
		var durations []float64
		failed, sum := 0.0, 0.0
		for _, r := range list {
			if r.outcome.String != "ok" {
				failed++
			}
			durations = append(durations, r.duration.Float64)
			sum += r.rows.Float64
		}
		return jsv.Obj("calls", float64(len(list)), "failed", failed, "p50", pct(durations, 0.5), "p95", pct(durations, 0.95), "rows", sum)
	}
	var nowRows, prevRows []historyRow
	for _, r := range all {
		if r.started >= start {
			nowRows = append(nowRows, r)
		} else {
			prevRows = append(prevRows, r)
		}
	}
	buckets := []any{}
	for i := 0.0; i < n; i++ {
		from := start + i*size
		var in []historyRow
		for _, r := range nowRows {
			if r.started >= from && r.started < from+size {
				in = append(in, r)
			}
		}
		b := jsv.Obj("start", from)
		t := totals(in)
		for _, k := range t.Keys() {
			v, _ := t.Get(k)
			b.Set(k, v)
		}
		buckets = append(buckets, b)
	}
	type group struct {
		name          string
		calls, failed float64
		targets       map[string]bool
		last          float64
	}
	groupBy := func(key func(historyRow) string) []*group {
		var order []*group
		m := map[string]*group{}
		for _, r := range nowRows {
			k := key(r)
			if k == "" {
				continue
			}
			g := m[k]
			if g == nil {
				g = &group{name: k, targets: map[string]bool{}}
				m[k] = g
				order = append(order, g)
			}
			g.calls++
			if r.outcome.String != "ok" {
				g.failed++
			}
			g.targets[r.target.String] = true
			g.last = math.Max(g.last, r.started)
		}
		sort.SliceStable(order, func(i, j int) bool { return order[i].calls > order[j].calls })
		return order
	}
	targetsOut := []any{}
	for i, g := range groupBy(func(r historyRow) string { return r.target.String }) {
		if i >= 8 {
			break
		}
		targetsOut = append(targetsOut, jsv.Obj("target", g.name, "calls", g.calls, "failed", g.failed))
	}
	commandsOut := []any{}
	for _, g := range groupBy(func(r historyRow) string { return r.command.String }) {
		commandsOut = append(commandsOut, jsv.Obj("command", g.name, "calls", g.calls))
	}
	var errOrder []*group
	errs := map[string]*group{}
	for _, r := range nowRows {
		if r.outcome.String == "ok" {
			continue
		}
		g := errs[r.outcome.String]
		if g == nil {
			g = &group{name: r.outcome.String, targets: map[string]bool{}}
			errs[r.outcome.String] = g
			errOrder = append(errOrder, g)
		}
		g.calls++
		g.targets[r.target.String] = true
		g.last = math.Max(g.last, r.started)
	}
	sort.SliceStable(errOrder, func(i, j int) bool { return errOrder[i].calls > errOrder[j].calls })
	errorsOut := []any{}
	for _, g := range errOrder {
		errorsOut = append(errorsOut, jsv.Obj("code", g.name, "calls", g.calls, "targets", float64(len(g.targets)), "last", g.last))
	}
	recent := []any{}
	for i := len(nowRows) - 1; i >= 0 && len(recent) < 10; i-- {
		recent = append(recent, nowRows[i].object(false))
	}
	return jsv.Obj("range", rangeName, "start", start, "size", size, "totals", totals(nowRows), "previous", totals(prevRows), "buckets", buckets,
		"targets", targetsOut, "commands", commandsOut, "errors", errorsOut, "recent", recent), nil
}

// History lists the latest 200 runs matching the filters, with totals.
func (s *Store) History(q url.Values) (*jsv.Object, error) {
	var clauses []string
	var values []any
	for _, k := range []string{"target", "command", "outcome"} {
		if v := q.Get(k); v != "" {
			clauses = append(clauses, k+"=?")
			values = append(values, v)
		}
	}
	for _, kv := range [][2]string{{"from", ">="}, {"until", "<"}} {
		if v := q.Get(kv[0]); v != "" {
			clauses = append(clauses, "started"+kv[1]+"?")
			f := jsv.ToNumber(v)
			if math.IsNaN(f) {
				values = append(values, nil)
			} else {
				values = append(values, f)
			}
		}
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	rows, err := s.DB.Query("SELECT id, started, command, target, outcome, duration, rows, database FROM history"+where+" ORDER BY id DESC LIMIT 200", values...)
	if err != nil {
		return nil, err
	}
	list := []any{}
	for rows.Next() {
		var r historyRow
		var started sql.NullFloat64
		rows.Scan(&r.id, &started, &r.command, &r.target, &r.outcome, &r.duration, &r.rows, &r.database)
		r.started = started.Float64
		list = append(list, r.object(true))
	}
	rows.Close()
	var calls, failures float64
	var avg sql.NullFloat64
	s.DB.QueryRow(`SELECT count(*) calls, count(CASE WHEN outcome NOT IN ('ok','running') THEN 1 END) failures,
        round(avg(duration)) average_ms FROM history`+where, values...).Scan(&calls, &failures, &avg)
	return jsv.Obj("rows", list, "stats", jsv.Obj("calls", calls, "failures", failures, "average_ms", nullNum(avg))), nil
}

// ClearHistory deletes finished history.
func (s *Store) ClearHistory() { s.DB.Exec("DELETE FROM history WHERE outcome != 'running'") }

var privilegedWarning = regexp.MustCompile(`(?i)privileged|elevated`)

var redisSummaryVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var redisSummaryIdentity = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,128}$`)

const elevatedNotesWarning = "Target configuration identifies elevated credentials. Use a dedicated read role; the harness is not a privileged-account security boundary."

func redisCheckSummary(row *jsv.Object, warnings []any) *jsv.Object {
	var server, identity, assessment, nopass, noTouch any
	product := row.Str("product")
	if product == "Redis" || product == "Valkey" {
		server = product
		if version := row.Str("version"); redisSummaryVersion.MatchString(version) {
			server = product + " " + version
		}
	}
	if user := row.Str("identity"); redisSummaryIdentity.MatchString(user) {
		identity = user
	}
	switch a := row.Str("acl_assessment"); a {
	case "write_or_admin", "limited_rules", "unknown":
		assessment = a
	}
	nopassValue, _ := row.Get("nopass")
	if b, ok := nopassValue.(bool); ok {
		nopass = b
	}
	noTouchValue, _ := row.Get("no_touch")
	if b, ok := noTouchValue.(bool); ok {
		noTouch = b
	}
	privileged := assessment == "write_or_admin"
	safeWarnings := []any{}
	for _, warning := range warnings {
		switch warning {
		case elevatedNotesWarning:
			privileged = true
			fallthrough
		case "The account name is unavailable for display.",
			"The default Redis account accepts connections without a password. Use a dedicated account with a password.",
			"This Redis account accepts any password. Use a dedicated account with a password.",
			"Privileged account detected. Redis ACLs allow a write or administrative command. Use a dedicated read account.",
			"Redis write permissions could not be determined. Check this account's ACL rules with the database owner.",
			"Reads may update Redis eviction metadata because CLIENT NO-TOUCH is unavailable to this connection.", redis.WarnKeyspace:
			safeWarnings = append(safeWarnings, warning)
		}
	}
	databases, _ := row.Get("databases")
	return jsv.Obj("server", server, "identity", identity, "roles", []any{}, "read_only", nil, "databases", databases,
		"acl_assessment", assessment, "nopass", nopass, "no_touch", noTouch, "privileged", privileged, "warnings", safeWarnings)
}

// CheckSummary keeps what the dashboard shows of a doctor result; error.detail is never stored.
func CheckSummary(env *jsv.Object) *jsv.Object {
	warningsV, _ := env.Get("warnings")
	warnings, _ := warningsV.([]any)
	if warnings == nil {
		warnings = []any{}
	}
	if ok, _ := env.Get("ok"); ok != true {
		e, _ := env.Get("error")
		eo := e.(*jsv.Object).Clone()
		eo.Delete("detail")
		return jsv.Obj("error", eo, "warnings", warnings)
	}
	rowsV, _ := env.Get("rows")
	rows, _ := rowsV.([]any)
	row := jsv.NewObject()
	if len(rows) > 0 {
		if r, ok := rows[0].(*jsv.Object); ok {
			row = r
		}
	}
	t, _ := env.Get("target")
	target, _ := t.(*jsv.Object)
	if target.Str("engine") == "redis" {
		return redisCheckSummary(row, warnings)
	}
	var server, identity, readOnly any
	roles := []any{}
	version, _ := row.Get("version")
	if target.Str("engine") == "mongo" {
		if truthy(version) {
			server = "MongoDB " + config.PropertyKey(version, true)
		}
		ids, _ := row.Get("identity")
		var parts []string
		if arr, ok := ids.([]any); ok {
			for _, u := range arr {
				uo, _ := u.(*jsv.Object)
				parts = append(parts, uo.Str("user")+" ("+uo.Str("db")+")")
			}
		}
		if s := strings.Join(parts, ", "); s != "" {
			identity = s
		}
		rs, _ := row.Get("roles")
		if arr, ok := rs.([]any); ok {
			for _, r := range arr {
				ro, _ := r.(*jsv.Object)
				roles = append(roles, ro.Str("role")+" on "+ro.Str("db"))
			}
		}
	} else {
		v := ""
		if version != nil {
			v = config.PropertyKey(version, true)
		}
		fields := strings.Split(v, " ")
		if s := strings.Join(fields[:min(2, len(fields))], " "); s != "" {
			server = s
		}
		identity, _ = row.Get("identity")
		rs, _ := row.Get("roles")
		if arr, ok := rs.([]any); ok {
			for _, r := range arr {
				ro, _ := r.(*jsv.Object)
				name, _ := ro.Get("rolname")
				roles = append(roles, name)
			}
		}
		readOnly, _ = row.Get("default_transaction_read_only")
	}
	if len(roles) > 20 {
		roles = roles[:20]
	}
	privileged := false
	for _, w := range warnings {
		if s, ok := w.(string); ok && privilegedWarning.MatchString(s) {
			privileged = true
		}
	}
	return jsv.Obj("server", server, "identity", identity, "roles", roles, "read_only", readOnly, "privileged", privileged, "warnings", warnings)
}
