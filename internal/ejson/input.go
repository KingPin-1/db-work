// Package ejson converts Mongo requests and results the way 2.0.1 did through js-bson: canonical
// Extended JSON in, canonical Extended JSON out, with the same typing of plain numbers.
package ejson

import (
	"encoding/hex"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

// Request values after decoding. Plain documents are *jsv.Object, arrays []any.
type (
	Int32     int32
	Long      int64
	Double    float64
	Symbol    string
	Date      float64 // JavaScript time value in ms; NaN when invalid
	MinKey    struct{}
	MaxKey    struct{}
	ObjectID  [12]byte
	Decimal   bson.Decimal128
	Binary    struct {
		Subtype byte
		Data    []byte
	}
	Regex struct{ Pattern, Options string }
	Timestamp struct{ T, I uint32 }
	Code      struct {
		Code  string
		Scope any
	}
	DBRef struct {
		Collection string
		ID         any
		DB         any // string, or nil when absent
		HasDB      bool
		Fields     *jsv.Object
	}
)

var errInput = werr.Input("Invalid JSON/Extended JSON input.")

// Parse is 2.0.1's parseInput(text, true): the number check, then EJSON.parse(text, {relaxed: false}).
// Keys stay in the written order (v3 difference 8).
func Parse(text string) (any, error) {
	if err := input.NumberCheck(text); err != nil {
		return nil, err
	}
	tree, err := jsv.Parse(text)
	if err != nil {
		return nil, errInput
	}
	v, err := revive(tree)
	if err != nil {
		return nil, errInput
	}
	return v, nil
}

// revive mirrors js-bson's JSON.parse reviver: children first, then the value itself.
func revive(v any) (any, error) {
	switch x := v.(type) {
	case float64:
		return typeNumber(x), nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			r, err := revive(e)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case *jsv.Object:
		o := jsv.NewObject()
		for _, k := range x.Keys() {
			if strings.ContainsRune(k, 0) {
				return nil, errInput
			}
			e, _ := x.Get(k)
			r, err := revive(e)
			if err != nil {
				return nil, err
			}
			o.Set(k, r)
		}
		return deserializeValue(o)
	}
	return v, nil
}

// typeNumber gives a plain JSON number the smallest BSON integer type that holds it, else Double.
func typeNumber(f float64) any {
	if jsv.IsInteger(f) && !(f == 0 && math.Signbit(f)) {
		if f >= math.MinInt32 && f <= math.MaxInt32 {
			return Int32(f)
		}
		if f >= -9223372036854775808 && f <= 9223372036854775808 {
			return Long(f)
		}
	}
	return Double(f)
}

func present(o *jsv.Object, k string) (any, bool) {
	v, ok := o.Get(k)
	return v, ok && v != nil
}

// truthy is JavaScript truthiness for revived values; BSON wrapper objects are always true.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	}
	return true
}

var codecKeys = map[string]bool{"$oid": true, "$binary": true, "$uuid": true, "$symbol": true, "$numberInt": true, "$numberDecimal": true, "$numberDouble": true, "$numberLong": true, "$minKey": true, "$maxKey": true, "$regex": true, "$regularExpression": true, "$timestamp": true}

func deserializeValue(o *jsv.Object) (any, error) {
	if u, _ := o.Get("$undefined"); truthy(u) {
		return nil, nil
	}
	for _, k := range o.Keys() {
		if _, ok := present(o, k); !ok || !strings.HasPrefix(k, "$") || !codecKeys[k] {
			continue
		}
		return codec(k, o)
	}
	if d, ok := present(o, "$date"); ok {
		switch x := d.(type) {
		case string:
			ms, err := parseDate(x)
			if err != nil {
				return nil, err
			}
			return Date(timeClip(ms)), nil
		case Long:
			return Date(timeClip(float64(x))), nil
		}
		return nil, errInput
	}
	if c, ok := present(o, "$code"); ok {
		scope, _ := o.Get("$scope")
		return Code{Code: jsString(c), Scope: scope}, nil
	}
	ref, hasRef := o.Get("$ref")
	ptr, _ := o.Get("$dbPointer")
	if isDBRefLike(o) || truthy(ptr) {
		var v any = o
		if !(hasRef && truthy(ref)) {
			v = ptr
		}
		if r, ok := v.(DBRef); ok {
			return r, nil
		}
		vo, ok := v.(*jsv.Object)
		if !ok {
			return nil, errInput
		}
		for _, k := range vo.Keys() {
			if strings.HasPrefix(k, "$") && k != "$ref" && k != "$id" && k != "$db" {
				return o, nil
			}
		}
		return dbrefFrom(vo)
	}
	return o, nil
}

func isDBRefLike(o *jsv.Object) bool {
	id, hasID := o.Get("$id")
	ref, _ := o.Get("$ref")
	_, refStr := ref.(string)
	if !hasID || id == nil || !refStr {
		return false
	}
	if db, has := o.Get("$db"); has {
		_, ok := db.(string)
		return ok
	}
	return true
}

func dbrefFrom(o *jsv.Object) (any, error) {
	refV, _ := o.Get("$ref")
	coll, ok := refV.(string)
	if !ok {
		return nil, errInput
	}
	r := DBRef{Fields: jsv.NewObject()}
	r.ID, _ = o.Get("$id")
	r.DB, r.HasDB = o.Get("$db")
	for _, k := range o.Keys() {
		if k != "$ref" && k != "$id" && k != "$db" {
			v, _ := o.Get(k)
			r.Fields.Set(k, v)
		}
	}
	// js-bson's DBRef constructor reads "db.collection" as a database and a collection.
	if parts := strings.Split(coll, "."); len(parts) == 2 {
		r.DB, r.HasDB, coll = parts[0], true, parts[1]
	}
	r.Collection = coll
	return r, nil
}

func codec(k string, o *jsv.Object) (any, error) {
	v, _ := o.Get(k)
	switch k {
	case "$oid":
		s, ok := v.(string)
		if !ok || len(s) != 24 {
			return nil, errInput
		}
		b, err := hex.DecodeString(s)
		if err != nil {
			return nil, errInput
		}
		var id ObjectID
		copy(id[:], b)
		return id, nil
	case "$binary", "$uuid":
		if _, isBin := o.Get("$binary"); isBin {
			bin, _ := o.Get("$binary")
			bo, ok := bin.(*jsv.Object)
			if !ok {
				return nil, errInput
			}
			sub := 0.0
			if st, _ := bo.Get("subType"); truthy(st) {
				sub = jsParseInt(jsString(st), 16)
			}
			b64, ok := bo.Get("base64")
			s, isStr := b64.(string)
			if !ok || !isStr {
				return nil, errInput
			}
			data := DecodeBase64(s)
			subtype := byte(jsv.ToInt32(sub))
			if math.IsNaN(sub) {
				subtype = 0
			}
			if sub == 4 && len(data) != 16 {
				return nil, errInput
			}
			return Binary{Subtype: subtype, Data: data}, nil
		}
		s, ok := v.(string)
		if !ok || !uuidPattern.MatchString(s) {
			return nil, errInput
		}
		data, _ := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
		return Binary{Subtype: 4, Data: data}, nil
	case "$symbol":
		s, ok := v.(string)
		if !ok {
			return nil, errInput
		}
		return Symbol(s), nil
	case "$numberInt":
		return Int32(jsv.ToInt32(toNumberValue(v))), nil
	case "$numberDouble":
		return Double(jsv.ParseFloat(jsString(v))), nil
	case "$numberLong":
		s, ok := v.(string)
		if !ok || len(s) > 20 || !decimalLong.MatchString(s) {
			return nil, errInput
		}
		return Long(longFromString(s)), nil
	case "$numberDecimal":
		s, ok := v.(string)
		if !ok {
			return nil, errInput
		}
		d, err := ParseDecimal(s)
		if err != nil {
			return nil, errInput
		}
		return Decimal(d), nil
	case "$minKey":
		return MinKey{}, nil
	case "$maxKey":
		return MaxKey{}, nil
	case "$regex", "$regularExpression":
		if rv, has := o.Get("$regex"); has {
			if s, ok := rv.(string); ok {
				opts, err := regexOptions(o)
				if err != nil {
					return nil, err
				}
				return newRegex(s, opts)
			}
			if _, ok := rv.(Regex); ok {
				return o, nil
			}
		}
		if re, has := o.Get("$regularExpression"); has {
			ro, ok := re.(*jsv.Object)
			if !ok {
				return nil, errInput
			}
			p, _ := ro.Get("pattern")
			ps, ok := p.(string)
			if !ok {
				return nil, errInput
			}
			opts := ""
			if ov, _ := ro.Get("options"); truthy(ov) {
				s, ok := ov.(string)
				if !ok {
					return nil, errInput
				}
				opts = s
			}
			return newRegex(ps, opts)
		}
		return nil, errInput
	case "$timestamp":
		to, ok := v.(*jsv.Object)
		if !ok || !to.Has("t") || !to.Has("i") {
			return nil, errInput
		}
		part := func(name string) (uint32, error) {
			pv, _ := to.Get(name)
			switch n := pv.(type) {
			case Int32:
				if n < 0 {
					return 0, errInput
				}
				return uint32(n), nil
			case Long:
				return uint32(uint64(n)), nil
			}
			return 0, errInput
		}
		t, err := part("t")
		if err != nil {
			return nil, err
		}
		i, err := part("i")
		if err != nil {
			return nil, err
		}
		return Timestamp{T: t, I: i}, nil
	}
	return nil, errInput
}

var (
	uuidPattern = regexp.MustCompile(`^(?i:[0-9a-f]{32}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)
	decimalLong = regexp.MustCompile(`^(\+?0|(\+|-)?[1-9][0-9]*)$`)
)

func regexOptions(o *jsv.Object) (string, error) {
	ov, _ := o.Get("$options")
	if !truthy(ov) {
		return "", nil
	}
	s, ok := ov.(string)
	if !ok {
		return "", errInput
	}
	return s, nil
}

// newRegex is BSONRegExp's constructor: options sorted, limited to imxlsu, no NUL anywhere.
func newRegex(pattern, options string) (any, error) {
	chars := strings.Split(options, "")
	sort.Strings(chars)
	options = strings.Join(chars, "")
	if strings.ContainsRune(pattern, 0) || strings.ContainsRune(options, 0) {
		return nil, errInput
	}
	for _, c := range options {
		if !strings.ContainsRune("imxlsu", c) {
			return nil, errInput
		}
	}
	return Regex{Pattern: pattern, Options: options}, nil
}

// longFromString is js-bson's non-strict Long.fromString for a validated decimal: 64-bit wraparound.
func longFromString(s string) int64 {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimLeft(s, "+-")
	var r uint64
	for _, c := range s {
		r = r*10 + uint64(c-'0')
	}
	if neg {
		return -int64(r)
	}
	return int64(r)
}

// jsString is String(v) for revived values.
func jsString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case Int32:
		return strconv.Itoa(int(x))
	case Long:
		return strconv.FormatInt(int64(x), 10)
	case Double:
		return jsv.NumberString(float64(x))
	case bool:
		if x {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	case Decimal:
		return bson.Decimal128(x).String()
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// toNumberValue is Number(v) for revived values.
func toNumberValue(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case Int32:
		return float64(x)
	case Double:
		return float64(x)
	case Date:
		return float64(x)
	}
	return jsv.ToNumber(jsString(v))
}

// ToNumber is Number(v) for request values (pagesize, page_no and sort directions).
func ToNumber(v any) float64 { return toNumberValue(v) }

func jsParseInt(s string, radix int) float64 {
	t := strings.TrimLeftFunc(s, jsv.IsSpace)
	neg := false
	if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "+") {
		neg = t[0] == '-'
		t = t[1:]
	}
	if radix == 16 && (strings.HasPrefix(t, "0x") || strings.HasPrefix(t, "0X")) {
		t = t[2:]
	}
	var f float64
	n := 0
	for _, c := range t {
		d := strings.IndexRune("0123456789abcdef", c|0x20)
		if c >= 'A' && c <= 'F' {
			d = int(c-'A') + 10
		}
		if d < 0 || d >= radix {
			break
		}
		f = f*float64(radix) + float64(d)
		n++
	}
	if n == 0 {
		return jsv.NaN
	}
	if neg {
		f = -f
	}
	return f
}

// DecodeBase64 is Node's lenient Buffer.from(s, "base64"): both alphabets, other characters skipped,
// stopping at the first "=".
func DecodeBase64(s string) []byte {
	var out []byte
	var acc uint32
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		var v int
		switch {
		case c >= 'A' && c <= 'Z':
			v = int(c - 'A')
		case c >= 'a' && c <= 'z':
			v = int(c-'a') + 26
		case c >= '0' && c <= '9':
			v = int(c-'0') + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		case c == '=':
			i = len(s)
			continue
		default:
			continue
		}
		acc = acc<<6 | uint32(v)
		n++
		if n == 4 {
			out = append(out, byte(acc>>16), byte(acc>>8), byte(acc))
			acc, n = 0, 0
		}
	}
	switch n {
	case 2:
		out = append(out, byte(acc>>4))
	case 3:
		out = append(out, byte(acc>>10), byte(acc>>2))
	}
	if out == nil {
		out = []byte{}
	}
	return out
}

func timeClip(ms float64) float64 {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || math.Abs(ms) > 8.64e15 {
		return jsv.NaN
	}
	return math.Trunc(ms) + 0
}

var isoDate = regexp.MustCompile(`^([+-]\d{6}|\d{4})(?:-(\d{2})(?:-(\d{2}))?)?(?:[Tt ](\d{2}):(\d{2})(?::(\d{2})(?:[.,](\d+))?)?)?\s*([Zz]|[+-]\d{2}:?\d{2})?$`)

// parseDate is Date.parse for the ISO 8601 forms. Date-only forms are UTC, date-time forms without
// an offset use local time. Other strings are refused rather than guessed.
func parseDate(s string) (float64, error) {
	m := isoDate.FindStringSubmatch(s)
	if m == nil || (m[4] == "" && m[8] != "" && m[2] == "") {
		return 0, errInput
	}
	if m[1] == "-000000" {
		return jsv.NaN, nil
	}
	num := func(x string, def int) int {
		if x == "" {
			return def
		}
		n, _ := strconv.Atoi(x)
		return n
	}
	year := num(strings.TrimPrefix(m[1], "+"), 0)
	month, day := num(m[2], 1), num(m[3], 1)
	hour, minute, sec := num(m[4], 0), num(m[5], 0), num(m[6], 0)
	ms := 0
	if m[7] != "" {
		frac := (m[7] + "00")[:3]
		ms, _ = strconv.Atoi(frac)
	}
	// V8 accepts any day up to 31 and rolls over into the next month.
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 24 || minute > 59 || sec > 59 || (hour == 24 && (minute != 0 || sec != 0 || ms != 0)) {
		return jsv.NaN, nil
	}
	loc := time.UTC
	if m[4] != "" && m[8] == "" {
		loc = time.Local
	}
	t := time.Date(year, time.Month(month), day, hour, minute, sec, ms*1e6, loc)
	if off := m[8]; off != "" && off != "Z" && off != "z" {
		digits := strings.ReplaceAll(off[1:], ":", "")
		oh, _ := strconv.Atoi(digits[:2])
		om, _ := strconv.Atoi(digits[2:])
		if oh > 23 || om > 59 {
			return jsv.NaN, nil
		}
		d := time.Duration(oh)*time.Hour + time.Duration(om)*time.Minute
		if off[0] == '+' {
			d = -d
		}
		t = time.Date(year, time.Month(month), day, hour, minute, sec, ms*1e6, time.UTC).Add(d)
	}
	return float64(t.UnixMilli()), nil
}

// ToBSON turns a request value into driver values. jsOrder writes object keys in JavaScript order,
// which only the unit tests use to compare bytes with js-bson.
func ToBSON(v any, jsOrder bool) any {
	switch x := v.(type) {
	case *jsv.Object:
		keys := x.Keys()
		if jsOrder {
			keys = jsv.JSOrder(keys)
		}
		d := bson.D{}
		for _, k := range keys {
			e, _ := x.Get(k)
			d = append(d, bson.E{Key: k, Value: ToBSON(e, jsOrder)})
		}
		return d
	case []any:
		a := bson.A{}
		for _, e := range x {
			a = append(a, ToBSON(e, jsOrder))
		}
		return a
	case Int32:
		return int32(x)
	case Long:
		return int64(x)
	case Double:
		return float64(x)
	case Symbol:
		return bson.Symbol(x)
	case Date:
		if math.IsNaN(float64(x)) {
			return bson.DateTime(0)
		}
		return bson.DateTime(int64(x))
	case MinKey:
		return bson.MinKey{}
	case MaxKey:
		return bson.MaxKey{}
	case ObjectID:
		return bson.ObjectID(x)
	case Decimal:
		return bson.Decimal128(x)
	case Binary:
		return bson.Binary{Subtype: x.Subtype, Data: x.Data}
	case Regex:
		return bson.Regex{Pattern: x.Pattern, Options: x.Options}
	case Timestamp:
		return bson.Timestamp{T: x.T, I: x.I}
	case Code:
		if x.Scope != nil {
			return bson.CodeWithScope{Code: bson.JavaScript(x.Code), Scope: ToBSON(x.Scope, jsOrder)}
		}
		return bson.JavaScript(x.Code)
	case DBRef:
		d := bson.D{{Key: "$ref", Value: x.Collection}, {Key: "$id", Value: ToBSON(x.ID, jsOrder)}}
		if x.HasDB && x.DB != nil {
			d = append(d, bson.E{Key: "$db", Value: ToBSON(x.DB, jsOrder)})
		}
		if f, ok := ToBSON(x.Fields, jsOrder).(bson.D); ok {
			d = append(d, f...)
		}
		return d
	}
	return v
}
