// Package engine is the investigation command layer: strict arguments, dispatch to the PostgreSQL or
// Mongo runner, and the one-envelope output contract with its byte budget.
package engine

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/KingPin-1/db-work/assets"
	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/ejson"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/mongo"
	"github.com/KingPin-1/db-work/internal/pg"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

// Version is set at build time with -ldflags "-X db-work/internal/engine.Version=3.0.0".
var Version = "3.0.0"

const ByteBudget = 1024 * 1024

type commandSpec struct {
	min, max int
	flags    []string
}

var commands = map[string]commandSpec{
	"guide": {0, 1, nil}, "help": {0, 1, nil}, "version": {0, 0, nil},
	"setup": {0, 0, []string{"template"}}, "targets": {0, 0, nil}, "doctor": {1, 1, nil},
	"list": {1, 1, []string{"all"}}, "inspect": {2, 2, []string{"sample", "file"}},
	"find": {2, 2, []string{"file", "max-text"}}, "aggregate": {2, 2, []string{"file", "max-text"}}, "count": {2, 2, []string{"file"}},
	"sql": {1, 1, []string{"file", "params-file", "pagesize", "page_no", "max-text"}}, "explain": {1, 2, []string{"file", "params-file"}},
}

var topics = []string{"setup", "mongo", "postgres", "output", "safety", "recipes", "shells", "starter", "agents"}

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
	"guide": "guide [setup|mongo|postgres|output|safety|recipes|shells|starter|agents]", "help": "help [TOPIC]", "version": "version",
	"setup": "setup [--template PATH]", "targets": "targets [--json]", "doctor": "doctor TARGET [--json]", "list": "list TARGET [--all] [--json]",
	"inspect":   "inspect TARGET OBJECT [--sample 2] [--file filter-or-projection.json] [--json]",
	"find":      "find TARGET COLLECTION --file query.json [--max-text N] [--json]",
	"aggregate": "aggregate TARGET COLLECTION --file pipeline.json [--max-text N] [--json]",
	"count":     "count TARGET COLLECTION --file filter.json [--json]",
	"sql":       "sql TARGET --file query.sql [--params-file params.json] [--pagesize 20] [--page_no 1] [--max-text N] [--json]",
	"explain":   "explain TARGET [COLLECTION] --file FILE [--params-file FILE] [--json]",
}

// Usage is the --help text for an investigation command.
func Usage(command string) string {
	return "db-work " + usageLines[command] + "\nAll commands support --help and --json. Input files may be - for stdin (only one stdin file per invocation). Run db-work guide for the workflow."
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
	return "", werr.New("USAGE", "Unknown guide topic. Use setup, mongo, postgres, output, safety, recipes, shells, starter or agents.")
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
	meta := baseMeta(durationMS, r.Pagesize, r.PageNo, timeoutFor(target))
	if r.Meta != nil {
		for _, k := range r.Meta.Keys() {
			v, _ := r.Meta.Get(k)
			meta.Set(k, v)
		}
	}
	warnings := append([]string{}, r.Warnings...)
	next := append([]string{}, r.Next...)
	env := Envelope(true, command, targetObj, nil, meta, warnings, next)
	overhead := len(jsv.Marshal(env)) + 512
	if overhead >= ByteBudget {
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
	capped := capRows(r.Rows, pagesize, ByteBudget-overhead, target != nil && target.Engine == "mongo", sh)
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

func capRows(rows []any, pagesize, budget int, mongoRows bool, sh *ejson.Shortener) capped {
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
		row := convertRow(raw, mongoRows, rowSh)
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

func convertRow(raw any, mongoRows bool, sh *ejson.Shortener) any {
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
	var targetObj any
	if target != nil {
		targetObj = target.Object()
	}
	env := Envelope(false, command, targetObj, nil, baseMeta(durationMS, nil, nil, nil), nil, []string{"Run db-work guide or the command with --help."})
	env.Set("error", SafeError(err, withDetail))
	return env
}

// GetConfig loads the configuration a command runs against.
type GetConfig func() (*config.Base, error)

// InputText reads a request file; "-" means the stdin text the client sent.
type InputText func(name string) (string, error)

var elevated = regexp.MustCompile(`(?i)\b(root|superuser|privileged)\b`)

// Execute runs one investigation command and returns its envelope. withDetail allows error.detail.
func Execute(ctx context.Context, argv []string, getConfig GetConfig, inputText InputText, withDetail bool) *jsv.Object {
	started := time.Now()
	elapsed := func() float64 { return float64(time.Since(started).Round(time.Millisecond).Milliseconds()) }
	var command any
	name := "guide"
	if len(argv) > 0 {
		name = argv[0]
	}
	if IsCommand(name) {
		command = name
	}
	var target *config.Target
	fail := func(err error) *jsv.Object { return ErrorEnvelope(command, target, err, elapsed(), withDetail) }
	args, err := ParseArgs(argv)
	if err != nil {
		return fail(err)
	}
	command = args.Command
	var r *result.Result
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
			var rows []any
			for _, alias := range jsv.JSOrder(base.Config.Targets.Keys()) {
				t, _, _ := config.Resolve(base.Config, alias)
				row := t.Object()
				entry, _ := base.Config.Targets.Get(alias)
				if notes := entry.(*jsv.Object).Str("notes"); notes != "" {
					row.Set("notes", notes)
				}
				rows = append(rows, row)
			}
			r = &result.Result{Rows: rows}
			break
		}
		r, maxText, err = investigate(ctx, args, base, inputText, &target)
		if err != nil {
			return fail(err)
		}
	}
	return ResultEnvelope(args.Command, target, r, elapsed(), maxText)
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

func investigate(ctx context.Context, args *Args, base *config.Base, inputText InputText, target **config.Target) (*result.Result, int, error) {
	alias := args.Positions[0]
	t, conn, err := config.Resolve(base.Config, alias)
	if err != nil {
		return nil, 0, err
	}
	*target = t
	file, hasFile := args.flag("file")
	paramsFile, hasParams := args.flag("params-file")
	if hasFile && file == "-" && hasParams && paramsFile == "-" {
		return nil, 0, werr.Input("Only one input may consume stdin.")
	}
	cmd := args.Command
	switch cmd {
	case "find", "aggregate", "count", "sql", "explain":
		if !hasFile || file == "" {
			return nil, 0, werr.Input("This command requires --file.")
		}
	}
	readInput := func(name string, extended bool) (any, error) {
		text, err := inputText(name)
		if err != nil {
			return nil, err
		}
		if extended {
			return ejson.Parse(text)
		}
		return input.ParseJSON(text)
	}
	opts := result.Options{Command: cmd, Target: t, Connection: conn, Env: base.Env, Params: []any{}}
	if len(args.Positions) > 1 {
		opts.Object, opts.HasObject = args.Positions[1], true
	}
	if t.Engine == "mongo" {
		if cmd == "sql" || hasParams && paramsFile != "" {
			return nil, 0, werr.Input("SQL and params files require a PostgreSQL target.")
		}
		if cmd == "explain" && len(args.Positions) != 2 {
			return nil, 0, werr.Input("Mongo explain requires a collection.")
		}
		if hasFile && file != "" {
			v, err := readInput(file, true)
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
	} else {
		if cmd == "find" || cmd == "aggregate" || cmd == "count" {
			return nil, 0, werr.Input("This command requires a Mongo target.")
		}
		if cmd == "explain" && len(args.Positions) != 1 {
			return nil, 0, werr.Input("PostgreSQL explain does not accept a collection.")
		}
		if hasFile && file != "" {
			if cmd == "inspect" {
				v, err := readInput(file, false)
				if err != nil {
					return nil, 0, err
				}
				opts.Input, opts.HasInput = v, true
			} else {
				text, err := inputText(file)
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
			v, err := readInput(paramsFile, false)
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
	}
	sample := 2.0
	if v, ok := args.flag("sample"); ok {
		sample = jsv.ToNumber(v)
	}
	if !jsv.IsInteger(sample) || sample < 1 || sample > 20 {
		return nil, 0, werr.Input("sample must be from 1 to 20.")
	}
	opts.Sample = int(sample)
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
	if t.Engine == "mongo" {
		r, err2 = mongo.Run(ctx, opts)
	} else {
		r, err2 = pg.Run(ctx, opts)
	}
	if err2 != nil {
		return nil, 0, err2
	}
	entry, _ := base.Config.Targets.Get(alias)
	if elevated.MatchString(entry.(*jsv.Object).Str("notes")) {
		r.Warnings = append(r.Warnings, "Target configuration identifies elevated credentials. Use a dedicated read role; the harness is not a privileged-account security boundary.")
	}
	return r, maxText, nil
}
