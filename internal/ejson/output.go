package ejson

import (
	"encoding/base64"
	"encoding/hex"
	"math"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/x/bsonx/bsoncore"

	"github.com/KingPin-1/db-work/internal/jsv"
)

// Shortener applies --max-text while rows are converted; nil leaves every value whole.
type Shortener struct {
	Max   int
	Count int
}

// String returns s, or its shortened form when it is longer than Max UTF-16 code units.
func (s *Shortener) String(v string) any {
	if s == nil || s.Max <= 0 {
		return v
	}
	n := jsv.UTF16Len(v)
	if n <= s.Max {
		return v
	}
	s.Count++
	return jsv.Obj("db_work_shortened", jsv.Obj("prefix", jsv.UTF16Prefix(v, s.Max), "length", float64(n)))
}

func (s *Shortener) binary(data []byte) (any, bool) {
	if s == nil || s.Max <= 0 || len(data) <= s.Max {
		return nil, false
	}
	s.Count++
	return jsv.Obj("db_work_shortened", jsv.Obj("type", "binary", "length", float64(len(data)))), true
}

// Leaf is a server value kept raw inside a row built in Go (inspect), converted at the end.
type Leaf struct {
	V       bson.RawValue
	Promote bool
}

// Document converts a raw server document to canonical Extended JSON.
// promote follows the driver's default deserialization (metadata commands); find and aggregate
// rows are read without promotion.
func Document(raw bson.Raw, promote bool, sh *Shortener) any {
	return Value(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: raw}, promote, sh)
}

// Value converts one raw value.
func Value(rv bson.RawValue, promote bool, sh *Shortener) any {
	switch rv.Type {
	case bson.TypeDouble:
		f := rv.Double()
		if promote {
			return Number(f)
		}
		return DoubleWrapper(f)
	case bson.TypeString:
		return sh.String(rv.StringValue())
	case bson.TypeEmbeddedDocument:
		doc := rv.Document()
		if ref, ok := dbrefOf(doc); ok {
			return dbrefOut(ref.coll, ref.id, ref.db, ref.hasDB, ref.fields, promote, sh)
		}
		return documentOut(doc, promote, sh)
	case bson.TypeArray:
		vals, _ := rv.Array().Values()
		out := make([]any, len(vals))
		for i, e := range vals {
			out[i] = Value(e, promote, sh)
		}
		return out
	case bson.TypeBinary:
		sub, data := rv.Binary()
		if short, ok := sh.binary(data); ok {
			return short
		}
		return jsv.Obj("$binary", jsv.Obj("base64", base64.StdEncoding.EncodeToString(data), "subType", subTypeHex(sub)))
	case bson.TypeUndefined, bson.TypeNull:
		return nil
	case bson.TypeObjectID:
		id := rv.ObjectID()
		return jsv.Obj("$oid", hex.EncodeToString(id[:]))
	case bson.TypeBoolean:
		return rv.Boolean()
	case bson.TypeDateTime:
		return DateWrapper(float64(rv.DateTime()))
	case bson.TypeRegex:
		pattern, options := rv.Regex()
		return jsv.Obj("$regularExpression", jsv.Obj("pattern", pattern, "options", options))
	case bson.TypeDBPointer:
		ns, id := rv.DBPointer()
		coll, db, hasDB := ns, any(nil), false
		if parts := strings.Split(ns, "."); len(parts) == 2 {
			db, hasDB, coll = parts[0], true, parts[1]
		}
		return dbrefOut(coll, jsv.Obj("$oid", hex.EncodeToString(id[:])), db, hasDB, nil, promote, sh)
	case bson.TypeJavaScript:
		return jsv.Obj("$code", rv.JavaScript())
	case bson.TypeSymbol:
		if promote {
			return rv.Symbol()
		}
		return jsv.Obj("$symbol", rv.Symbol())
	case bson.TypeCodeWithScope:
		code, scope := rv.CodeWithScope()
		return jsv.Obj("$code", code, "$scope", Document(scope, promote, sh))
	case bson.TypeInt32:
		return jsv.Obj("$numberInt", strconv.Itoa(int(rv.Int32())))
	case bson.TypeTimestamp:
		t, i := rv.Timestamp()
		return jsv.Obj("$timestamp", jsv.Obj("t", float64(t), "i", float64(i)))
	case bson.TypeInt64:
		n := rv.Int64()
		if promote && n >= -(1<<53) && n <= 1<<53 {
			return Number(float64(n))
		}
		return jsv.Obj("$numberLong", strconv.FormatInt(n, 10))
	case bson.TypeDecimal128:
		return jsv.Obj("$numberDecimal", DecimalString(rv.Decimal128()))
	case bson.TypeMinKey:
		return jsv.Obj("$minKey", 1.0)
	case bson.TypeMaxKey:
		return jsv.Obj("$maxKey", 1.0)
	}
	return nil
}

func subTypeHex(sub byte) string {
	s := strconv.FormatInt(int64(sub), 16)
	if len(s) == 1 {
		s = "0" + s
	}
	return s
}

// Number is js-bson's canonical form of a JavaScript number.
func Number(f float64) any {
	neg0 := f == 0 && math.Signbit(f)
	if jsv.IsInteger(f) && !neg0 {
		if f >= math.MinInt32 && f <= math.MaxInt32 {
			return jsv.Obj("$numberInt", jsv.NumberString(f))
		}
		if f >= -9223372036854775808 && f <= 9223372036854775808 {
			return jsv.Obj("$numberLong", jsv.NumberString(f))
		}
	}
	if neg0 {
		return jsv.Obj("$numberDouble", "-0.0")
	}
	return jsv.Obj("$numberDouble", jsv.NumberString(f))
}

// DoubleWrapper is js-bson's Double.toExtendedJSON in canonical mode.
func DoubleWrapper(f float64) any {
	switch {
	case f == 0 && math.Signbit(f):
		return jsv.Obj("$numberDouble", "-0.0")
	case jsv.IsInteger(f):
		return jsv.Obj("$numberDouble", jsv.ToFixed1(f))
	}
	return jsv.Obj("$numberDouble", jsv.NumberString(f))
}

// DateWrapper renders a BSON date; values outside JavaScript's date range print as NaN.
func DateWrapper(ms float64) any {
	s := "NaN"
	if math.Abs(ms) <= 8.64e15 {
		s = strconv.FormatInt(int64(ms), 10)
	}
	return jsv.Obj("$date", jsv.Obj("$numberLong", s))
}

type dbref struct {
	coll   string
	id     bson.RawValue
	db     any
	hasDB  bool
	fields []bsoncore.Element
}

// dbrefOf applies js-bson's rule: a document whose $-keys are only $ref, $id and $db, with a string
// $ref, a non-null $id and (if present) a string $db, is read back as a DBRef.
func dbrefOf(doc bson.Raw) (dbref, bool) {
	elems, err := doc.Elements()
	if err != nil {
		return dbref{}, false
	}
	var r dbref
	var hasRef, hasID bool
	for _, e := range elems {
		k := e.Key()
		if strings.HasPrefix(k, "$") && k != "$ref" && k != "$id" && k != "$db" {
			return dbref{}, false
		}
	}
	seen := map[string]bool{}
	for i := len(elems) - 1; i >= 0; i-- {
		e := elems[i]
		k := e.Key()
		if seen[k] {
			continue
		}
		seen[k] = true
		v := e.Value()
		switch k {
		case "$ref":
			if v.Type != bson.TypeString {
				return dbref{}, false
			}
			r.coll, hasRef = v.StringValue(), true
		case "$id":
			if v.Type == bson.TypeNull || v.Type == bson.TypeUndefined {
				return dbref{}, false
			}
			r.id, hasID = v, true
		case "$db":
			if v.Type != bson.TypeString {
				return dbref{}, false
			}
			r.db, r.hasDB = v.StringValue(), true
		}
	}
	if !hasRef || !hasID {
		return dbref{}, false
	}
	for _, e := range elems {
		if k := e.Key(); k != "$ref" && k != "$id" && k != "$db" {
			r.fields = append(r.fields, bsoncore.Element(e))
		}
	}
	if parts := strings.Split(r.coll, "."); len(parts) == 2 {
		r.db, r.hasDB, r.coll = parts[0], true, parts[1]
	}
	return r, true
}

func dbrefOut(coll string, id any, db any, hasDB bool, fields []bsoncore.Element, promote bool, sh *Shortener) any {
	o := jsv.NewObject()
	o.Set("$ref", coll)
	if rv, ok := id.(bson.RawValue); ok {
		o.Set("$id", Value(rv, promote, sh))
	} else {
		o.Set("$id", id)
	}
	if s, _ := db.(string); hasDB && s != "" {
		o.Set("$db", s)
	}
	for _, e := range fields {
		v := e.Value()
		o.Set(e.Key(), Value(bson.RawValue{Type: bson.Type(v.Type), Value: v.Data}, promote, sh))
	}
	return o
}

func documentOut(doc bson.Raw, promote bool, sh *Shortener) any {
	o := jsv.NewObject()
	elems, _ := doc.Elements()
	for _, e := range elems {
		o.Set(e.Key(), Value(e.Value(), promote, sh))
	}
	return o
}

// Canonical converts a row assembled in Go: float64 is a JavaScript number, Leaf a server value.
func Canonical(v any) any {
	switch x := v.(type) {
	case float64:
		return Number(x)
	case int:
		return Number(float64(x))
	case Leaf:
		return Value(x.V, x.Promote, nil)
	case *jsv.Object:
		o := jsv.NewObject()
		for _, k := range x.Keys() {
			e, _ := x.Get(k)
			o.Set(k, Canonical(e))
		}
		return o
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = Canonical(e)
		}
		return out
	}
	return v
}
