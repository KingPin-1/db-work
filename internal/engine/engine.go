// Package engine handles investigation arguments, dispatch and the envelope byte budget.
package engine

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	dbwork "github.com/KingPin-1/db-work"
	"github.com/KingPin-1/db-work/assets"
	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/ejson"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/mongo"
	"github.com/KingPin-1/db-work/internal/pg"
	"github.com/KingPin-1/db-work/internal/redis"
	"github.com/KingPin-1/db-work/internal/redisuri"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

// Version comes from the VERSION file; a build can override it with -ldflags "-X main.version=X.Y.Z".
var Version = dbwork.Version()

const ByteBudget = 1024 * 1024

type commandSpec struct {
	min, max int
	flags    []string
}

var commands = map[string]commandSpec{
	"guide": {0, 1, nil}, "help": {0, 1, nil}, "version": {0, 0, nil},
	"setup": {0, 0, []string{"template"}}, "targets": {0, 0, nil}, "doctor": {1, 1, nil},
	"list": {1, 1, []string{"all", "file", "db"}}, "inspect": {1, 2, []string{"sample", "file", "db"}},
	"find": {2, 2, []string{"file", "max-text"}}, "aggregate": {2, 2, []string{"file", "max-text"}}, "count": {1, 2, []string{"file", "db"}},
	"read": {1, 1, []string{"file", "max-text", "db"}},
	"sql":  {1, 1, []string{"file", "params-file", "pagesize", "page_no", "max-text"}}, "explain": {1, 2, []string{"file", "params-file"}},
}

var topics = []string{"setup", "mongo", "postgres", "redis", "output", "safety", "recipes", "shells", "starter", "agents"}

// IsCommand reports an investigation-layer command name.
func IsCommand(name string) bool { _, ok := commands[name]; return ok }

// Args are parsed command-line arguments.
type Args struct {
	Command   string
	Flags     map[string]string
	Bools     map[string]bool
	Positions []string
}

func (a *Args) flag(k string) (string, bool) { v, ok := a.Flags[k]; return v, ok }

// ParseArgs applies strict per-command flags and positional counts.
func ParseArgs(argv []string) (*Args, error) {
	if len(argv) > 0 && argv[0] == "--help" {
		argv = append([]string{"guide", "--help"}, argv[1:]...)
	} else if len(argv) > 0 && argv[0] == "--version" {
		argv = append([]string{"version"}, argv[1:]...)
	}
	command := "guide"
	if len(argv) > 0 {
		command = argv[0]
	}
	spec, ok := commands[command]
	if !ok {
		return nil, werr.New("USAGE", "Unknown command. Run db-work guide.")
	}
	a := &Args{Command: command, Flags: map[string]string{}, Bools: map[string]bool{}}
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if !strings.HasPrefix(arg, "--") {
			if strings.HasPrefix(arg, "-") {
				return nil, werr.New("USAGE", "Unsupported short option. Use --help.")
			}
			a.Positions = append(a.Positions, arg)
			continue
		}
		key := arg[2:]
		allowed := key == "json" || key == "help"
		for _, f := range spec.flags {
			if f == key {
				allowed = true
			}
		}
		_, seenV := a.Flags[key]
		if !allowed || seenV || a.Bools[key] {
			return nil, werr.New("USAGE", "Unsupported or repeated command flag. Use --help.")
		}
		if key == "json" || key == "help" || key == "all" {
			a.Bools[key] = true
			continue
		}
		if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "--") {
			return nil, werr.New("USAGE", "Flag requires a value.")
		}
		i++
		a.Flags[key] = argv[i]
	}
	if !a.Bools["help"] && (len(a.Positions) < spec.min || len(a.Positions) > spec.max) {
		return nil, werr.New("USAGE", "Incorrect positional arguments. Use --help.")
	}
	return a, nil
}

var usageLines = map[string]string{
	"guide": "guide [setup|mongo|postgres|redis|output|safety|recipes|shells|starter|agents]", "help": "help [TOPIC]", "version": "version",
	"setup": "setup [--template PATH]", "targets": "targets [--json]", "doctor": "doctor TARGET [--json]", "list": "list TARGET [--all] [--json]",
	"inspect":   "inspect TARGET OBJECT [--sample 2] [--file filter-or-projection.json] [--json]",
	"find":      "find TARGET COLLECTION --file query.json [--max-text N] [--json]",
	"aggregate": "aggregate TARGET COLLECTION --file pipeline.json [--max-text N] [--json]",
	"count":     "count TARGET COLLECTION --file filter.json [--json]",
	"read":      "read TARGET --file read.json [--db N] [--max-text N] [--json]",
	"sql":       "sql TARGET --file query.sql [--params-file params.json] [--pagesize 20] [--page_no 1] [--max-text N] [--json]",
	"explain":   "explain TARGET [COLLECTION] --file FILE [--params-file FILE] [--json]",
}

var redisUsageLines = map[string][]string{
	"list":    {"list TARGET [--file scan.json] [--db N] [--json]"},
	"inspect": {"inspect TARGET KEY [--db N] [--json]", "inspect TARGET --file key.json [--db N] [--json]"},
	"count":   {"count TARGET [KEY] [--db N] [--json]", "count TARGET --file key.json [--db N] [--json]"},
}

// Usage is the --help text for an investigation command.
func Usage(command string) string {
	usage := "db-work " + usageLines[command]
	for _, form := range redisUsageLines[command] {
		usage += "\ndb-work " + form
	}
	return usage + "\nAll commands support --help and --json. Input files may be - for stdin (only one stdin file per invocation). Run db-work guide for the workflow."
}

func guide(topic string, has bool) (string, error) {
	if !has {
		return assets.Guide(""), nil
	}
	for _, t := range topics {
		if t == topic {
			return assets.Guide(topic), nil
		}
	}
	return "", werr.New("USAGE", "Unknown guide topic. Use setup, mongo, postgres, redis, output, safety, recipes, shells, starter or agents.")
}

// Envelope builds an ordered envelope object.
func Envelope(ok bool, command any, target any, rows []any, meta *jsv.Object, warnings, next []string) *jsv.Object {
	if rows == nil {
		rows = []any{}
	}
	return jsv.Obj("ok", ok, "command", command, "target", target, "count", float64(len(rows)), "rows", rows, "meta", meta, "warnings", strs(warnings), "next", strs(next))
}

func strs(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func baseMeta(durationMS float64, pagesize, pageNo *int, timeout any) *jsv.Object {
	return jsv.Obj("duration_ms", durationMS, "pagesize", intOrNull(pagesize), "page_no", intOrNull(pageNo), "has_more", false, "truncated", false, "truncation_reason", nil, "query_timeout_ms", timeout)
}

func intOrNull(p *int) any {
	if p == nil {
		return nil
	}
	return float64(*p)
}

func timeoutFor(t *config.Target) any {
	switch {
	case t == nil:
		return nil
	case t.Engine == "postgres":
		return 30000.0
	case t.Engine == "redis":
		return float64(redis.TimeoutMS)
	}
	return float64(input.MaxTimeMS)
}

// ResultEnvelope fits a successful result into the 1 MiB envelope budget without shortening values
// (apart from --max-text, which applies before the budget).
func ResultEnvelope(command string, target *config.Target, r *result.Result, durationMS float64, maxText int) *jsv.Object {
	var targetObj any
	if target != nil {
		targetObj = target.Object()
	}
	isRedis := target != nil && target.Engine == "redis"
	if isRedis && command == "list" && r.NextPosition != nil {
		rows := make([]any, len(r.Rows))
		for i, row := range r.Rows {
			rows[i] = encodeRedisRow(row, nil)
		}
		env, _ := redisListEnvelope(target.Object(), r, rows, durationMS, 0)
		return env
	}
	meta := baseMeta(durationMS, r.Pagesize, r.PageNo, timeoutFor(target))
	if r.Meta != nil {
		for _, k := range r.Meta.Keys() {
			v, _ := r.Meta.Get(k)
			meta.Set(k, v)
		}
	}
	if isRedis && r.NextPosition != nil {
		position, _ := r.NextPosition(len(r.Rows))
		meta.Set("next_position", position)
	}
	warnings := append([]string{}, r.Warnings...)
	next := append([]string{}, r.Next...)
	for i, hint := range next {
		next[i] = redisNextHint(hint, r.RedisDB)
	}
	env := Envelope(true, command, targetObj, nil, meta, warnings, next)
	overhead := len(jsv.Marshal(env)) + 512
	if overhead >= ByteBudget {
		if isRedis {
			return redisMetadataFallback(command, targetObj, r, durationMS, maxText)
		}
		meta = jsv.Obj("duration_ms", durationMS, "pagesize", intOrNull(r.Pagesize), "page_no", intOrNull(r.PageNo), "has_more", true, "truncated", true, "truncation_reason", "metadata_byte_budget", "query_timeout_ms", timeoutForMeta(target))
		warnings = []string{"Oversized metadata omitted. Narrow the query or projection."}
		env = Envelope(true, command, targetObj, nil, meta, warnings, next)
		overhead = len(jsv.Marshal(env)) + 512
	}
	pagesize := 200
	if r.Pagesize != nil {
		pagesize = *r.Pagesize
	}
	var sh *ejson.Shortener
	if maxText > 0 {
		sh = &ejson.Shortener{Max: maxText}
	}
	capped := capRows(r.Rows, pagesize, ByteBudget-overhead, target != nil && target.Engine == "mongo", isRedis, sh)
	env.Set("rows", capped.rows).Set("count", float64(len(capped.rows)))
	hasMore, _ := meta.Get("has_more")
	truncated, _ := meta.Get("truncated")
	meta.Set("has_more", capped.reason != "" || hasMore == true)
	meta.Set("truncated", capped.reason != "" || truncated == true)
	if capped.reason != "" {
		meta.Set("truncation_reason", capped.reason)
	}
	meta.Set("serialized_row_bytes", float64(capped.bytes))
	if sh != nil {
		meta.Set("shortened_values", float64(capped.shortened))
		if capped.shortened > 0 {
			warnings = append(warnings, jsv.NumberString(float64(capped.shortened))+" text or binary value(s) longer than --max-text were shortened. Request a narrower projection or a larger --max-text to see them in full.")
		}
	}
	env.Set("meta", meta).Set("warnings", strs(warnings))
	if isRedis {
		if r.NextPosition != nil {
			position, more := r.NextPosition(len(capped.rows))
			if capped.reason == "oversized_document" {
				position, more = nil, true
			}
			meta.Set("next_position", position).Set("has_more", more).Set("truncated", more)
		}
		if capped.reason != "" {
			hint := "Retry the same position with a shorter range, a narrower prefix or --max-text where supported."
			if capped.reason != "oversized_document" {
				if r.NextPosition != nil {
					hint = "Keep the request and replace position with meta.next_position."
				} else {
					hint = "Request fewer fields or use --max-text where supported."
				}
			}
			env.Set("next", strs([]string{redisNextHint(hint, r.RedisDB)}))
		}
		if len(jsv.Marshal(env)) > ByteBudget {
			return redisMetadataFallback(command, targetObj, r, durationMS, maxText)
		}
		return env
	}
	if capped.reason != "" {
		if command == "list" || command == "targets" {
			next = append(next, "Metadata list capped. Use an exact known target/object with doctor or inspect; these listing commands do not accept paging flags.")
		} else {
			next = append(next, "Narrow projection for oversized values, or use pagesize/page_no for a bounded next page.")
		}
		env.Set("next", strs(next))
	}
	return env
}

func redisListEnvelope(target *jsv.Object, page *result.Result, rows []any, durationMS float64, warningBytes int) (*jsv.Object, int) {
	targetBytes := len(jsv.Marshal(target)) - len("null")
	rowBytes := make([]int, 1, len(rows)+1)
	rowBytes[0] = 2
	for i, row := range rows {
		size := rowBytes[i] + len(jsv.Marshal(row))
		if i > 0 {
			size++
		}
		rowBytes = append(rowBytes, size)
	}

	for count := len(rows); count >= 0; count-- {
		if rowBytes[count]+targetBytes > ByteBudget {
			continue
		}
		meta := baseMeta(durationMS, page.Pagesize, page.PageNo, float64(redis.TimeoutMS))
		position, more := page.NextPosition(count)
		meta.Set("has_more", more).Set("truncated", more).Set("next_position", position)
		reason := page.Meta.Str("truncation_reason")
		next := append([]string{}, page.Next...)
		switch {
		case count == 0 && len(page.Rows) > 0:
			reason = "oversized_document"
			next = []string{"Retry the same position with a shorter range, a narrower prefix or --max-text where supported."}
		case count < len(page.Rows):
			reason = "byte_budget"
			next = []string{"Keep the request and replace position with meta.next_position."}
		}
		if reason != "" {
			meta.Set("truncation_reason", reason)
		}
		meta.Set("serialized_row_bytes", rowBytes[count])
		for i, hint := range next {
			next[i] = redisNextHint(hint, page.RedisDB)
		}
		env := Envelope(true, "list", nil, nil, meta, page.Warnings, next).Set("count", float64(count))
		size := len(jsv.Marshal(env)) + targetBytes + rowBytes[count] - 2
		if count > 0 {
			size += warningBytes
		}
		if size <= ByteBudget {
			env.Set("target", target).Set("rows", rows[:count])
			return env, count
		}
	}
	return redisMetadataFallback("list", target, page, durationMS, 0), 0
}

func redisNextHint(hint, db string) string {
	if db != "" {
		return hint + " Keep --db " + db + "."
	}
	return hint
}

func redisMetadataFallback(command string, target any, r *result.Result, durationMS float64, maxText int) *jsv.Object {
	meta := baseMeta(durationMS, r.Pagesize, nil, float64(redis.TimeoutMS))
	meta.Set("has_more", true).Set("truncated", true).Set("truncation_reason", "metadata_byte_budget").Set("serialized_row_bytes", 2)
	if r.NextPosition != nil {
		meta.Set("next_position", nil)
	}
	if maxText > 0 {
		meta.Set("shortened_values", 0)
	}
	var next []string
	if r.RedisDB != "" {
		next = []string{redisNextHint("Narrow the query or projection.", r.RedisDB)}
	}
	env := Envelope(true, command, target, nil, meta, []string{"Oversized metadata omitted. Narrow the query or projection."}, next)
	if len(jsv.Marshal(env)) > ByteBudget {
		env.Set("target", nil)
	}
	return env
}

// timeoutForMeta is the oversized-metadata form, where 2.0.1 reported 10000 even without a target.
func timeoutForMeta(t *config.Target) any {
	if t != nil && t.Engine == "postgres" {
		return 30000.0
	}
	return float64(input.MaxTimeMS)
}

type capped struct {
	rows      []any
	reason    string
	bytes     int
	shortened int
}

func capRows(rows []any, pagesize, budget int, mongoRows, redisRows bool, sh *ejson.Shortener) capped {
	out := capped{rows: []any{}, bytes: 2}
	for _, raw := range rows {
		if len(out.rows) >= pagesize {
			out.reason = "row_budget"
			break
		}
		var rowSh *ejson.Shortener
		if sh != nil {
			rowSh = &ejson.Shortener{Max: sh.Max}
		}
		row := convertRow(raw, mongoRows, redisRows, rowSh)
		size := len(jsv.Marshal(row))
		if len(out.rows) > 0 {
			size++
		}
		if out.bytes+size > budget {
			if len(out.rows) > 0 {
				out.reason = "byte_budget"
			} else {
				out.reason = "oversized_document"
			}
			break
		}
		out.rows = append(out.rows, row)
		out.bytes += size
		if rowSh != nil {
			out.shortened += rowSh.Count
		}
	}
	return out
}

func convertRow(raw any, mongoRows, redisRows bool, sh *ejson.Shortener) any {
	if redisRows {
		return encodeRedisRow(raw, sh)
	}
	if d, ok := raw.(result.MongoDoc); ok {
		return ejson.Document(d.Raw, d.Promote, sh)
	}
	if mongoRows {
		return ejson.Canonical(raw)
	}
	return shortenStrings(raw, sh)
}

func shortenStrings(v any, sh *ejson.Shortener) any {
	if sh == nil {
		return v
	}
	switch x := v.(type) {
	case string:
		return sh.String(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = shortenStrings(e, sh)
		}
		return out
	case *jsv.Object:
		o := jsv.NewObject()
		for _, k := range x.Keys() {
			e, _ := x.Get(k)
			o.Set(k, shortenStrings(e, sh))
		}
		return o
	}
	return v
}

// ErrorEnvelope is the envelope for a failure inside a command.
func ErrorEnvelope(command any, target *config.Target, err error, durationMS float64, withDetail bool) *jsv.Object {
	return errorEnvelope(command, target, err, durationMS, withDetail, "")
}

func errorEnvelope(command any, target *config.Target, err error, durationMS float64, withDetail bool, db string) *jsv.Object {
	var targetObj any
	if target != nil {
		targetObj = target.Object()
	}
	hint := redisNextHint("Run db-work guide or the command with --help.", db)
	env := Envelope(false, command, targetObj, nil, baseMeta(durationMS, nil, nil, nil), nil, []string{hint})
	env.Set("error", SafeError(err, withDetail))
	if target != nil && target.Engine == "redis" && len(jsv.Marshal(env)) > ByteBudget {
		env.Set("target", nil)
	}
	return env
}

// GetConfig loads the configuration a command runs against.
type GetConfig func() (*config.Base, error)

// InputText reads a request file; "-" means the stdin text the client sent.
type InputText func(flag, name string) (string, error)

var elevated = regexp.MustCompile(`(?i)\b(root|superuser|privileged)\b`)

// Execute runs one investigation command and returns its envelope. withDetail allows error.detail.
func Execute(ctx context.Context, argv []string, getConfig GetConfig, inputText InputText, withDetail bool) *jsv.Object {
	started := time.Now()
	var command any
	name := "guide"
	if len(argv) > 0 {
		name = argv[0]
	}
	if IsCommand(name) {
		command = name
	}
	args, err := ParseArgs(argv)
	if err != nil {
		return ErrorEnvelope(command, nil, err, float64(time.Since(started).Round(time.Millisecond).Milliseconds()), withDetail)
	}
	return execute(ctx, args, getConfig, inputText, withDetail, started)
}

// CheckTarget runs doctor for a dashboard target without parsing command-line arguments.
func CheckTarget(ctx context.Context, base *config.Base, alias string) *jsv.Object {
	args := &Args{Command: "doctor", Positions: []string{alias}}
	return execute(ctx, args, func() (*config.Base, error) { return base, nil }, nil, false, time.Now())
}

func execute(ctx context.Context, args *Args, getConfig GetConfig, inputText InputText, withDetail bool, started time.Time) *jsv.Object {
	elapsed := func() float64 { return float64(time.Since(started).Round(time.Millisecond).Milliseconds()) }
	var target *config.Target
	fail := func(err error) *jsv.Object {
		var db string
		if target == nil || target.Engine == "redis" {
			value, _ := args.flag("db")
			if _, ok := redisuri.DBIndex(value); ok {
				db = value
			}
		}
		return errorEnvelope(args.Command, target, err, elapsed(), withDetail, db)
	}
	var r *result.Result
	var detailedPage *jsv.Object
	maxText := 0
	switch {
	case args.Bools["help"]:
		r = &result.Result{Rows: []any{jsv.Obj("help", Usage(args.Command))}}
	case args.Command == "guide" || args.Command == "help":
		topic, has := "", len(args.Positions) > 0
		if has {
			topic = args.Positions[0]
		}
		text, err := guide(topic, has)
		if err != nil {
			return fail(err)
		}
		r = &result.Result{Rows: []any{jsv.Obj("guide", text)}}
	case args.Command == "version":
		r = &result.Result{Rows: []any{jsv.Obj("version", Version)}}
	case args.Command == "setup":
		row, err := runSetup(args)
		if err != nil {
			return fail(err)
		}
		r = &result.Result{Rows: []any{row}, Next: []string{"Edit the nonsecret target map and fill private .env values. Run db-work targets."}}
	default:
		base, err := getConfig()
		if err != nil {
			return fail(err)
		}
		if args.Command == "targets" {
			r = &result.Result{}
			for _, alias := range jsv.JSOrder(base.Config.Targets.Keys()) {
				t, conn, _ := config.Resolve(base.Config, alias)
				if t.Engine == "redis" {
					if problem := redisListingIndex(base, t, conn.URIEnv); problem != "" {
						r.Warnings = append(r.Warnings, t.Alias+": "+problem)
					}
				}
				row := t.Object()
				entry, _ := base.Config.Targets.Get(alias)
				if notes := entry.(*jsv.Object).Str("notes"); notes != "" {
					row.Set("notes", notes)
				}
				r.Rows = append(r.Rows, row)
			}
			break
		}
		r, maxText, err = investigate(ctx, args, base, inputText, &target, func(t *config.Target, page *result.Result, enrich func(int) error) error {
			target := t.Object()
			const maxInteger = "9223372036854775807"
			const maxDurationMS = float64(time.Duration(1<<63-1) / time.Millisecond)
			maxDetails := func(key any) *jsv.Object {
				return jsv.Obj("key", key, "type", "stream", "ttl_ms", maxInteger, "size", maxInteger, "unit", "entries")
			}
			rows := make([]any, len(page.Rows))
			for i, raw := range page.Rows {
				key, _ := raw.(*jsv.Object).Get("key")
				rows[i] = encodeRedisRow(maxDetails(key), nil)
			}
			// The warning requires at least one smaller row of type "other".
			other := jsv.Obj("key", "", "type", "other", "ttl_ms", maxInteger, "size", nil, "unit", nil)
			warningBytes := len(jsv.Marshal(redis.UnsupportedTypeWarning)) -
				(len(jsv.Marshal(maxDetails(""))) - len(jsv.Marshal(other)))
			if len(page.Warnings) > 0 {
				warningBytes++
			}
			_, count := redisListEnvelope(target, page, rows, maxDurationMS, max(0, warningBytes))
			if count == 0 {
				key, _ := page.Rows[0].(*jsv.Object).Get("key")
				minimum := encodeRedisRow(jsv.Obj("key", key, "type", "none", "ttl_ms", -2, "size", nil, "unit", nil), nil)
				_, count = redisListEnvelope(target, page, []any{minimum}, elapsed(), 0)
			}
			if err := enrich(count); err != nil {
				return err
			}
			for i := range rows[:count] {
				rows[i] = encodeRedisRow(page.Rows[i], nil)
			}
			detailedPage, _ = redisListEnvelope(target, page, rows[:count], elapsed(), 0)
			return nil
		})
		if err != nil {
			return fail(err)
		}
	}
	if detailedPage != nil {
		return detailedPage
	}
	return ResultEnvelope(args.Command, target, r, elapsed(), maxText)
}

func redisListingIndex(base *config.Base, target *config.Target, key string) string {
	configured := target.Database
	var ep redisuri.Endpoint
	if value, supplied := base.RedisIndexes.Get(key); supplied {
		if value == nil {
			return ""
		}
		path, ok := value.(string)
		if _, valid := redisuri.DBIndex(path); !ok || path != "" && !valid {
			target.Database = ""
			return "Invalid private Redis connection URI."
		}
		ep.PathDB = path
	} else {
		raw, err := base.Env.Secret(key)
		if err != nil {
			return ""
		}
		ep, err = redisuri.Parse(raw)
		if err != nil {
			target.Database = ""
			return "Invalid private Redis connection URI."
		}
	}
	if problem := ep.IndexConflict(configured); problem != "" {
		target.Database = ""
		return problem
	}
	index, _ := ep.Database(configured)
	target.Database = index
	return ""
}

func runSetup(args *Args) (*jsv.Object, error) {
	var tmpl []byte
	if path, ok := args.flag("template"); ok {
		abs, _ := filepath.Abs(path)
		data, err := os.ReadFile(abs)
		if err != nil {
			return nil, werr.New("CONFIG_ERROR", "Cannot read valid setup template.")
		}
		tmpl = data
	} else {
		tmpl = assets.ExampleConfig()
	}
	return config.Setup(config.Home(), tmpl)
}

func investigate(ctx context.Context, args *Args, base *config.Base, inputText InputText, target **config.Target, listDetails func(*config.Target, *result.Result, func(int) error) error) (*result.Result, int, error) {
	alias := args.Positions[0]
	t, conn, err := config.Resolve(base.Config, alias)
	if err != nil {
		return nil, 0, err
	}
	*target = t
	file, hasFile := args.flag("file")
	cmd := args.Command
	db, hasDB := args.flag("db")
	if t.Engine == "redis" {
		public := *t
		*target = &public
		if raw, err := base.Env.Secret(conn.URIEnv); err == nil {
			_, public.Database, _ = redis.ParseEndpoint(raw, t.Database)
		}
		if hasDB {
			if _, ok := redisuri.DBIndex(db); !ok {
				return nil, 0, werr.Input(redisuri.IndexMessage)
			}
			public.Database = db
		}
		if err := redisPreflight(args, hasFile); err != nil {
			return nil, 0, err
		}
	} else {
		if hasDB {
			return nil, 0, werr.Input("--db requires a Redis target.")
		}
		if cmd == "read" {
			return nil, 0, werr.Input("This command requires a Redis target.")
		}
		if cmd == "list" && hasFile {
			return nil, 0, werr.New("USAGE", "Unsupported or repeated command flag. Use --help.")
		}
		if (cmd == "inspect" || cmd == "count") && len(args.Positions) != 2 {
			return nil, 0, werr.New("USAGE", "Incorrect positional arguments. Use --help.")
		}
	}
	paramsFile, hasParams := args.flag("params-file")
	if hasFile && file == "-" && hasParams && paramsFile == "-" {
		return nil, 0, werr.Input("Only one input may consume stdin.")
	}
	switch cmd {
	case "find", "aggregate", "count", "sql", "explain", "read":
		if (!hasFile || file == "") && !(cmd == "count" && t.Engine == "redis") {
			return nil, 0, werr.Input("This command requires --file.")
		}
	}
	readInput := func(flag, name string, extended bool) (any, error) {
		text, err := inputText(flag, name)
		if err != nil {
			return nil, err
		}
		if extended {
			return ejson.Parse(text)
		}
		return input.ParseJSON(text)
	}
	opts := result.Options{Command: cmd, Target: t, Connection: conn, Env: base.Env, Params: []any{}, RedisDB: db}
	if len(args.Positions) > 1 {
		opts.Object, opts.HasObject = args.Positions[1], true
	}
	switch t.Engine {
	case "redis":
		if hasFile {
			v, err := readInput("file", file, false)
			if err != nil {
				return nil, 0, err
			}
			opts.Input, opts.HasInput = v, true
		}
	case "mongo":
		if cmd == "sql" || hasParams && paramsFile != "" {
			return nil, 0, werr.Input("SQL and params files require a PostgreSQL target.")
		}
		if cmd == "explain" && len(args.Positions) != 2 {
			return nil, 0, werr.Input("Mongo explain requires a collection.")
		}
		if hasFile && file != "" {
			v, err := readInput("file", file, true)
			if err != nil {
				return nil, 0, err
			}
			opts.Input, opts.HasInput = v, true
		}
		switch cmd {
		case "find", "aggregate", "explain":
			in, _ := opts.Input.(*jsv.Object)
			aggregate := cmd == "aggregate" || cmd == "explain" && in != nil && in.Has("pipeline")
			if _, err := mongo.ParseRequest(opts.Input, aggregate); err != nil {
				return nil, 0, err
			}
		default:
			if opts.HasInput {
				if _, ok := opts.Input.(*jsv.Object); !ok {
					return nil, 0, werr.Input("Mongo filter must be a plain EJSON document.")
				}
				if err := mongo.Guard(opts.Input); err != nil {
					return nil, 0, err
				}
			}
		}
	case "postgres":
		if cmd == "find" || cmd == "aggregate" || cmd == "count" {
			return nil, 0, werr.Input("This command requires a Mongo target.")
		}
		if cmd == "explain" && len(args.Positions) != 1 {
			return nil, 0, werr.Input("PostgreSQL explain does not accept a collection.")
		}
		if hasFile && file != "" {
			if cmd == "inspect" {
				v, err := readInput("file", file, false)
				if err != nil {
					return nil, 0, err
				}
				opts.Input, opts.HasInput = v, true
			} else {
				text, err := inputText("file", file)
				if err != nil {
					return nil, 0, err
				}
				opts.Input, opts.HasInput = text, true
			}
		}
		if cmd == "sql" || cmd == "explain" {
			if _, err := pg.Guard(opts.Input.(string)); err != nil {
				return nil, 0, err
			}
		}
		if hasParams && paramsFile != "" {
			v, err := readInput("params-file", paramsFile, false)
			if err != nil {
				return nil, 0, err
			}
			arr, ok := v.([]any)
			if !ok {
				return nil, 0, werr.Input("Params file must be a JSON array.")
			}
			opts.Params = arr
		}
		if cmd == "sql" {
			var size, no *float64
			if v, ok := args.flag("pagesize"); ok && v != "" {
				f := jsv.ToNumber(v)
				size = &f
			}
			if v, ok := args.flag("page_no"); ok && v != "" {
				f := jsv.ToNumber(v)
				no = &f
			}
			if _, err := input.PageOptions(size, no); err != nil {
				return nil, 0, err
			}
		}
	default:
		return nil, 0, werr.New("CONFIG_ERROR", "Unknown connection engine.")
	}
	if t.Engine != "redis" {
		sample := 2.0
		if v, ok := args.flag("sample"); ok {
			sample = jsv.ToNumber(v)
		}
		if !jsv.IsInteger(sample) || sample < 1 || sample > 20 {
			return nil, 0, werr.Input("sample must be from 1 to 20.")
		}
		opts.Sample = int(sample)
	}
	opts.All = args.Bools["all"]
	if v, ok := args.flag("pagesize"); ok {
		f := jsv.ToNumber(v)
		opts.Pagesize = &f
	}
	if v, ok := args.flag("page_no"); ok {
		f := jsv.ToNumber(v)
		opts.PageNo = &f
	}
	maxText := 0
	if v, ok := args.flag("max-text"); ok {
		f := jsv.ToNumber(v)
		if !jsv.IsInteger(f) || f < 100 || f > 1000000 {
			return nil, 0, werr.Input("max-text must be an integer from 100 to 1000000.")
		}
		maxText = int(f)
	}
	var r *result.Result
	var err2 error
	opts.MaxText = maxText
	entry, _ := base.Config.Targets.Get(alias)
	elevatedTarget := elevated.MatchString(entry.(*jsv.Object).Str("notes"))
	const elevatedWarning = "Target configuration identifies elevated credentials. Use a dedicated read role; the harness is not a privileged-account security boundary."
	detailedPage := false
	switch t.Engine {
	case "mongo":
		r, err2 = mongo.Run(ctx, opts)
	case "postgres":
		r, err2 = pg.Run(ctx, opts)
	case "redis":
		r, err2 = redis.Run(ctx, opts, func(page *result.Result, enrich func(int) error) error {
			detailedPage = true
			if elevatedTarget {
				page.Warnings = append(page.Warnings, elevatedWarning)
			}
			return listDetails(t, page, enrich)
		})
		if err2 == nil {
			*target = t
		}
	}
	if err2 != nil {
		return nil, 0, err2
	}
	if elevatedTarget && !detailedPage {
		r.Warnings = append(r.Warnings, elevatedWarning)
	}
	return r, maxText, nil
}

func redisPreflight(args *Args, hasFile bool) error {
	switch args.Command {
	case "doctor", "read":
	case "list":
		if args.Bools["all"] {
			return werr.Input("Redis list does not accept --all.")
		}
	case "inspect", "count":
		if _, has := args.flag("sample"); has {
			return werr.Input("Redis inspect does not accept --sample.")
		}
		if hasFile && len(args.Positions) == 2 {
			return werr.Input("Provide a Redis key position or --file, one only.")
		}
		if args.Command == "inspect" && !hasFile && len(args.Positions) == 1 {
			return werr.Input("Redis inspect requires a key position or --file.")
		}
	default:
		return werr.Input("This command is not supported on Redis targets.")
	}
	return nil
}
