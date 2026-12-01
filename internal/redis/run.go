package redis

import (
	"context"
	"strconv"
	"time"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/redisuri"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

const UnsupportedTypeWarning = "This key type has no supported value reader."

const topologyWarning = "Could not confirm a standalone server because this account may not run INFO. On a Redis Cluster node, key lists and counts cover that node only."

func Run(ctx context.Context, o result.Options, listDetails func(*result.Result, func(int) error) error) (*result.Result, error) {
	r, err := parseRequest(o)
	if err != nil {
		return nil, err
	}
	if o.Target == nil || o.Connection == nil || o.Env == nil {
		return nil, werr.New("CONFIG_ERROR", "Redis requires a configured target and private connection.")
	}
	raw, err := o.Env.Secret(o.Connection.URIEnv)
	if err != nil {
		o.Target.Database = ""
		return nil, err
	}
	ep, index, err := ParseEndpoint(raw, o.Target.Database)
	if err != nil {
		o.Target.Database = ""
		return nil, err
	}
	if o.RedisDB != "" {
		index = o.RedisDB
	}
	db, ok := redisuri.DBIndex(index)
	if !ok {
		return nil, werr.Input(redisuri.IndexMessage)
	}
	o.Target.Database = index
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, TimeoutMS*time.Millisecond)
	defer cancel()
	s, err := openSession(ctx, ep, db)
	if err != nil {
		return nil, err
	}
	defer s.close()
	out, err := s.run(ctx, o.Command, r, o.Target.Database, started)
	if err == nil {
		out.RedisDB = o.RedisDB
		if (o.Command == "list" || o.Command == "count" && !r.hasKey) && s.info.mode == "" {
			out.Warnings = append(out.Warnings, topologyWarning)
		}
		if r.details && len(out.Rows) > 0 {
			if err := listDetails(out, func(n int) error { return s.scanDetails(ctx, out, n) }); err != nil {
				return nil, err
			}
		}
	}
	return out, err
}

func ParseEndpoint(raw, database string) (redisuri.Endpoint, string, error) {
	ep, err := redisuri.Parse(raw)
	if err != nil {
		return redisuri.Endpoint{}, "", failure("uri")
	}
	index, err := ep.Database(database)
	if err != nil {
		return redisuri.Endpoint{}, "", werr.New("CONFIG_ERROR", err.Error())
	}
	return ep, index, nil
}

func (s *session) run(ctx context.Context, command string, r request, db string, started time.Time) (*result.Result, error) {
	switch command {
	case "doctor":
		return s.doctor(ctx, db)
	case "list":
		return s.scan(ctx, opScan, r, started)
	case "count":
		if !r.hasKey {
			n, err := s.counter(ctx, opDBSize)
			return counted(n, "keys", err)
		}
	}
	typ, err := s.keyType(ctx, r.key)
	if err != nil {
		return nil, err
	}
	switch command {
	case "inspect", "count":
		return s.metadata(ctx, command, r.key, typ)
	case "read":
		if typ != r.typ {
			return nil, &result.CallerError{Err: failure("wrongtype")}
		}
		return s.read(ctx, r, started)
	}
	return nil, failure("protocol")
}

func (s *session) keyType(ctx context.Context, key []byte) (string, error) {
	v, err := s.do(ctx, opType, key)
	if err != nil {
		return "", err
	}
	typ, err := typeReply(v)
	if typ == "none" {
		return "", failure("missing")
	}
	return typ, err
}

func typeReply(v reply) (string, error) {
	if !v.is('+') || len(v.data) == 0 {
		return "", failure("protocol")
	}
	for _, b := range v.data {
		if b <= ' ' || b > '~' {
			return "", failure("protocol")
		}
	}
	return string(v.data), nil
}

func (s *session) ttl(ctx context.Context, key []byte) (int64, error) {
	v, err := s.do(ctx, opPTTL, key)
	if err != nil {
		return 0, err
	}
	n, err := ttlReply(v)
	if n == -2 {
		return 0, failure("missing")
	}
	return n, err
}

func ttlReply(v reply) (int64, error) {
	if !v.is(':') || v.integer < -2 {
		return 0, failure("protocol")
	}
	return v.integer, nil
}

func (s *session) counter(ctx context.Context, op operation, args ...[]byte) (int64, error) {
	v, err := s.do(ctx, op, args...)
	if err != nil {
		return 0, err
	}
	return counterReply(v)
}

func counterReply(v reply) (int64, error) {
	if !v.is(':') || v.integer < 0 {
		return 0, failure("protocol")
	}
	return v.integer, nil
}

func (s *session) metadata(ctx context.Context, command string, key []byte, typ string) (*result.Result, error) {
	kt, supported := keyTypes[typ]
	var ttl int64
	var err error
	if command == "inspect" {
		ttl, err = s.ttl(ctx, key)
		if err != nil {
			return nil, err
		}
	}
	if !supported {
		if command == "count" {
			return nil, failure("feature")
		}
		return &result.Result{
			Rows:     []any{jsv.Obj("type", "other", "ttl_ms", observedInteger(ttl), "size", nil, "unit", nil)},
			Warnings: []string{UnsupportedTypeWarning},
		}, nil
	}
	size, err := s.counter(ctx, kt.size, key)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		ttl, err = s.ttl(ctx, key)
		if err != nil {
			return nil, err
		}
	}
	if command == "count" {
		return counted(size, kt.unit, nil)
	}
	return &result.Result{Rows: []any{jsv.Obj("type", typ, "ttl_ms", observedInteger(ttl), "size", observedInteger(size), "unit", kt.unit)}}, nil
}

func counted(n int64, unit string, err error) (*result.Result, error) {
	if err != nil {
		return nil, err
	}
	if n > maxSafeInteger {
		return nil, werr.Input("Count exceeds safe JSON integer precision.")
	}
	return &result.Result{Meta: jsv.Obj("matched_count", float64(n), "exact", true, "unit", unit)}, nil
}

func (s *session) read(ctx context.Context, r request, started time.Time) (*result.Result, error) {
	switch r.typ {
	case "string":
		return s.readString(ctx, r)
	case "list", "zset":
		return s.readIndexed(ctx, r)
	case "hash":
		if len(r.fields) > 0 {
			return s.readFields(ctx, r)
		}
		return s.scan(ctx, opHscan, r, started)
	case "set":
		return s.scan(ctx, opSscan, r, started)
	case "stream":
		return s.readStream(ctx, r)
	}
	return nil, failure("protocol")
}

func paged(rows []any, size int, reason, hint string, next func(int) (*jsv.Object, bool)) *result.Result {
	r := &result.Result{Rows: rows, Pagesize: result.Int(size), NextPosition: next, Meta: jsv.NewObject()}
	position, more := next(len(rows))
	r.Meta.Set("next_position", position).Set("has_more", more).Set("truncated", more)
	if more {
		r.Meta.Set("truncation_reason", reason)
		if hint == "" {
			hint = continuationHint
		}
		r.Next = []string{hint}
	}
	return r
}

func withOffset(emitted, rows, offset, max int, more bool) (*jsv.Object, bool) {
	if emitted == 0 && rows > 0 {
		return nil, true
	}
	if emitted == rows && !more {
		return nil, false
	}
	if offset > max {
		return nil, true
	}
	return jsv.Obj("offset", offset), true
}

func (s *session) readString(ctx context.Context, r request) (*result.Result, error) {
	length := min(r.length, maxOffset+1-r.offset)
	v, err := s.do(ctx, opGetrange, r.key, decimal(r.offset), decimal(r.offset+length))
	if err != nil {
		return nil, err
	}
	if !v.is('$') || len(v.data) > length+1 {
		return nil, failure("protocol")
	}
	if len(v.data) == 0 {
		if _, err := s.ttl(ctx, r.key); err != nil {
			return nil, err
		}
	}
	more := len(v.data) > length
	data := v.data[:min(len(v.data), length)]
	var rows []any
	if len(data) != 0 || r.offset == 0 {
		rows = []any{jsv.Obj("offset", r.offset, "value", Bytes(data))}
	}
	reason, hint := "byte_range", ""
	if r.offset+len(data) > maxOffset && more {
		reason, hint = "index_limit", "The byte offset limit is 536870911."
	}
	next := func(emitted int) (*jsv.Object, bool) {
		offset := r.offset
		if emitted > 0 {
			offset += len(data)
		}
		return withOffset(emitted, len(rows), offset, maxOffset, more)
	}
	return paged(rows, 1, reason, hint, next), nil
}

func (s *session) readIndexed(ctx context.Context, r request) (*result.Result, error) {
	last := min(r.offset+r.pagesize, maxIndex+1)
	start, end := r.offset, last
	op, stride := opLrange, 1
	if r.typ == "zset" {
		op, stride = opZrange, 2
		if r.reverse {
			op = opZrevrange
		}
	} else if r.reverse {
		start, end = -(last + 1), -(r.offset + 1)
	}
	v, err := s.do(ctx, op, r.key, decimal(start), decimal(end))
	if err != nil {
		return nil, err
	}
	n := len(v.items) / stride
	if !v.is('*') || len(v.items)%stride != 0 || n > last-r.offset+1 {
		return nil, failure("protocol")
	}
	if n == 0 {
		if _, err := s.ttl(ctx, r.key); err != nil {
			return nil, err
		}
	}
	for i, item := range v.items {
		if !item.is('$') || stride == 2 && i%stride == 1 && !scorePattern.Match(item.data) {
			return nil, failure("protocol")
		}
	}
	rowCount := min(n, r.pagesize, maxIndex+1-r.offset)
	rows := make([]any, 0, rowCount)
	for i := range rowCount {
		index := r.offset + i
		switch {
		case stride == 2:
			rows = append(rows, jsv.Obj("rank", index, "member", Bytes(v.items[i*2].data), "score", string(v.items[i*2+1].data)))
		case r.reverse:
			rows = append(rows, jsv.Obj("index", -(index+1), "value", Bytes(v.items[n-1-i].data)))
		default:
			rows = append(rows, jsv.Obj("index", index, "value", Bytes(v.items[i].data)))
		}
	}
	more := n > len(rows)
	reason, hint := "row_budget", ""
	if r.offset+len(rows) > maxIndex && more {
		reason, hint = "index_limit", "The index limit is 10000."
	}
	next := func(emitted int) (*jsv.Object, bool) {
		return withOffset(emitted, len(rows), r.offset+emitted, maxIndex, more)
	}
	return paged(rows, r.pagesize, reason, hint, next), nil
}

func (s *session) readFields(ctx context.Context, r request) (*result.Result, error) {
	args := append([][]byte{r.key}, r.fields...)
	v, err := s.do(ctx, opHmget, args...)
	if err != nil {
		return nil, err
	}
	if !v.is('*') || len(v.items) != len(r.fields) {
		return nil, failure("protocol")
	}
	rows := make([]any, 0, len(v.items))
	allMissing := true
	for i, item := range v.items {
		if item.kind != '$' {
			return nil, failure("protocol")
		}
		var value any
		if !item.null {
			value = Bytes(item.data)
			allMissing = false
		}
		rows = append(rows, jsv.Obj("field", Bytes(r.fields[i]), "value", value))
	}
	if allMissing {
		if _, err := s.ttl(ctx, r.key); err != nil {
			return nil, err
		}
	}
	return &result.Result{Rows: rows}, nil
}

func adjacentStreamBound(id streamID, reverse bool) string {
	const max = ^uint64(0)
	switch {
	case reverse && id.seq > 0:
		id.seq--
	case reverse && id.ms > 0:
		id.ms--
		id.seq = max
	case !reverse && id.seq < max:
		id.seq++
	case !reverse && id.ms < max:
		id.ms++
		id.seq = 0
	default:
		return ""
	}
	return strconv.FormatUint(id.ms, 10) + "-" + strconv.FormatUint(id.seq, 10)
}

func (s *session) readStream(ctx context.Context, r request) (*result.Result, error) {
	op, bound, field := opXrange, "-", "after"
	if r.reverse {
		op, bound, field = opXrevrange, "+", "before"
	}
	var previous streamID
	if r.streamBound != "" {
		previous, _ = parseID(r.streamBound)
		bound = adjacentStreamBound(previous, r.reverse)
	}
	v := reply{kind: '*'}
	if bound != "" {
		var err error
		v, err = s.do(ctx, op, r.key, []byte(bound), decimal(r.pagesize+1))
		if err != nil {
			return nil, err
		}
	}
	if !v.is('*') || len(v.items) > r.pagesize+1 {
		return nil, failure("protocol")
	}
	if len(v.items) == 0 {
		if _, err := s.ttl(ctx, r.key); err != nil {
			return nil, err
		}
	}
	total := len(v.items)
	n := min(total, r.pagesize)
	rows := make([]any, 0, n)
	ids := make([]string, 0, n)
	for i, item := range v.items {
		if !item.is('*') || len(item.items) != 2 || !item.items[0].is('$') || !item.items[1].is('*') {
			return nil, failure("protocol")
		}
		id := string(item.items[0].data)
		current, ok := parseID(id)
		if !ok || ((i > 0 || r.streamBound != "") &&
			(r.reverse && !current.before(previous) || !r.reverse && !previous.before(current))) {
			return nil, failure("protocol")
		}
		previous = current
		pairs := item.items[1].items
		if len(pairs) > 2*256 {
			return nil, failure("limit")
		}
		if len(pairs) == 0 || len(pairs)%2 != 0 || !allBulks(pairs) {
			return nil, failure("protocol")
		}
		if i < n {
			fields := make([]any, 0, len(pairs)/2)
			for j := 0; j < len(pairs); j += 2 {
				fields = append(fields, pair(pairs[j], pairs[j+1]))
			}
			ids = append(ids, id)
			rows = append(rows, jsv.Obj("id", id, "fields", fields))
		}
	}
	next := func(emitted int) (*jsv.Object, bool) {
		if emitted == total {
			return nil, false
		}
		if emitted == 0 {
			return nil, true
		}
		return jsv.Obj(field, ids[emitted-1]), true
	}
	return paged(rows, r.pagesize, "row_budget", "", next), nil
}

func allBulks(items []reply) bool {
	for _, item := range items {
		if !item.is('$') {
			return false
		}
	}
	return true
}

func pair(field, value reply) *jsv.Object {
	return jsv.Obj("field", Bytes(field.data), "value", Bytes(value.data))
}

func decimal(n int) []byte {
	return strconv.AppendInt(nil, int64(n), 10)
}
