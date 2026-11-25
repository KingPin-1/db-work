package ejson

import (
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/KingPin-1/db-work/internal/jsv"
)

const (
	sampleDepth   = 5
	arrayPreview  = 3
	maxFields     = 500
	maxPreviewLen = 2048
)

// TypeName is the js-bson type label 2.0.1 reported for a value read without promotion.
func TypeName(rv bson.RawValue) string {
	switch rv.Type {
	case bson.TypeNull:
		return "null"
	case bson.TypeUndefined:
		return "undefined"
	case bson.TypeArray:
		return "array"
	case bson.TypeDateTime:
		return "date"
	case bson.TypeDouble:
		return "Double"
	case bson.TypeInt32:
		return "Int32"
	case bson.TypeInt64:
		return "Long"
	case bson.TypeDecimal128:
		return "Decimal128"
	case bson.TypeObjectID:
		return "ObjectId"
	case bson.TypeBinary:
		return "Binary"
	case bson.TypeTimestamp:
		return "Timestamp"
	case bson.TypeMinKey:
		return "MinKey"
	case bson.TypeMaxKey:
		return "MaxKey"
	case bson.TypeSymbol:
		return "BSONSymbol"
	case bson.TypeJavaScript, bson.TypeCodeWithScope:
		return "Code"
	case bson.TypeDBPointer:
		return "DBRef"
	case bson.TypeRegex:
		return "BSONRegExp"
	case bson.TypeString:
		return "string"
	case bson.TypeBoolean:
		return "boolean"
	case bson.TypeEmbeddedDocument:
		if _, ok := dbrefOf(rv.Document()); ok {
			return "DBRef"
		}
	}
	return "object"
}

// isPlainDocument is 2.0.1's isDocument for a value read from the server.
func isPlainDocument(rv bson.RawValue) bool {
	if rv.Type != bson.TypeEmbeddedDocument {
		return false
	}
	_, ref := dbrefOf(rv.Document())
	return !ref
}

type orderedSet struct {
	keys []string
	has  map[string]bool
}

func (s *orderedSet) add(k string) {
	if s.has == nil {
		s.has = map[string]bool{}
	}
	if !s.has[k] {
		s.has[k] = true
		s.keys = append(s.keys, k)
	}
}

type fieldStat struct {
	path                  string
	types                 *jsv.Object
	presentCount, nullCnt float64
}

// docEntries lists a document's fields the way a JavaScript object built from it would hold them:
// one entry per key, the last value winning.
func docEntries(doc bson.Raw) ([]string, map[string]bson.RawValue) {
	elems, _ := doc.Elements()
	var keys []string
	vals := map[string]bson.RawValue{}
	for _, e := range elems {
		k := e.Key()
		if _, ok := vals[k]; !ok {
			keys = append(keys, k)
		}
		vals[k] = e.Value()
	}
	return keys, vals
}

// SampleFields is 2.0.1's sampleFields: per-path type unions and missing/null counts.
func SampleFields(docs []bson.Raw) *jsv.Object {
	var order []string
	fields := map[string]*fieldStat{}
	truncated := false
	for _, doc := range docs {
		var presentOrder []string
		present := map[string]*orderedSet{}
		var visit func(rv bson.RawValue, path string, level int)
		visit = func(rv bson.RawValue, path string, level int) {
			if path != "" {
				if present[path] == nil {
					present[path] = &orderedSet{}
					presentOrder = append(presentOrder, path)
				}
				present[path].add(TypeName(rv))
			}
			if level >= sampleDepth {
				if rv.Type == bson.TypeArray || isPlainDocument(rv) {
					truncated = true
				}
				return
			}
			if rv.Type == bson.TypeArray {
				vals, _ := rv.Array().Values()
				if len(vals) > arrayPreview {
					truncated = true
				}
				for i, child := range vals {
					if i >= arrayPreview {
						break
					}
					visit(child, path+"[]", level+1)
				}
			} else if isPlainDocument(rv) {
				keys, vals := docEntries(rv.Document())
				for _, k := range keys {
					if len(present) >= maxFields {
						truncated = true
						break
					}
					p := k
					if path != "" {
						p = path + "." + k
					}
					visit(vals[k], p, level+1)
				}
			}
		}
		visit(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: doc}, "", 0)
		for _, path := range presentOrder {
			types := present[path]
			f := fields[path]
			if f == nil {
				if len(fields) >= maxFields {
					truncated = true
					continue
				}
				f = &fieldStat{path: path, types: jsv.NewObject()}
				fields[path] = f
				order = append(order, path)
			}
			f.presentCount++
			for _, t := range types.keys {
				n, _ := f.types.Get(t)
				c, _ := n.(float64)
				f.types.Set(t, c+1)
			}
			if types.has["null"] {
				f.nullCnt++
			}
		}
	}
	list := make([]any, 0, len(order))
	for _, path := range order {
		f := fields[path]
		list = append(list, jsv.Obj("path", f.path, "types", f.types, "present_count", f.presentCount, "null_count", f.nullCnt, "missing_count", float64(len(docs))-f.presentCount))
	}
	return jsv.Obj("fields", list, "sample_count", float64(len(docs)),
		"sample_limits", jsv.Obj("depth", float64(sampleDepth), "array_preview", float64(arrayPreview), "max_fields", float64(maxFields)),
		"sampling_truncated", truncated,
		"caveat", "Observed sample only; missing/type counts are per sampled document, not a schema or full collection census. Array elements are previewed.")
}

// SamplePreview is 2.0.1's samplePreview: a structural preview that labels what it leaves out.
func SamplePreview(doc bson.Raw) *jsv.Object {
	var omissions []any
	fieldCount := 0
	var preview func(rv bson.RawValue, path string, level int) any
	preview = func(rv bson.RawValue, path string, level int) any {
		if rv.Type == bson.TypeString {
			if n := jsv.UTF16Len(rv.StringValue()); n > maxPreviewLen {
				omissions = append(omissions, jsv.Obj("path", path, "reason", "string_length", "length", float64(n)))
				return jsv.Obj("db_work_omitted", jsv.Obj("type", "string", "length", float64(n)))
			}
		}
		if rv.Type == bson.TypeArray {
			vals, _ := rv.Array().Values()
			if level >= sampleDepth {
				omissions = append(omissions, jsv.Obj("path", path, "reason", "depth"))
				return jsv.Obj("db_work_omitted", jsv.Obj("type", "array", "length", float64(len(vals))))
			}
			items := []any{}
			for i, child := range vals {
				if i >= arrayPreview {
					break
				}
				items = append(items, preview(child, path+"["+itoa(i)+"]", level+1))
			}
			if len(vals) > arrayPreview {
				omissions = append(omissions, jsv.Obj("path", path, "reason", "array_preview", "length", float64(len(vals))))
				return jsv.Obj("db_work_array_preview", items, "array_length", float64(len(vals)))
			}
			return items
		}
		if isPlainDocument(rv) {
			if level >= sampleDepth {
				omissions = append(omissions, jsv.Obj("path", path, "reason", "depth"))
				return jsv.Obj("db_work_omitted", jsv.Obj("type", "object"))
			}
			result := jsv.NewObject()
			keys, vals := docEntries(rv.Document())
			for _, k := range keys {
				if fieldCount >= maxFields {
					omissions = append(omissions, jsv.Obj("path", path, "reason", "field_budget"))
					break
				}
				fieldCount++
				p := k
				if path != "" {
					p = path + "." + k
				}
				result.Set(k, preview(vals[k], p, level+1))
			}
			return result
		}
		if rv.Type == bson.TypeBinary {
			if _, data := rv.Binary(); len(data) > maxPreviewLen {
				omissions = append(omissions, jsv.Obj("path", path, "reason", "binary_length"))
				return jsv.Obj("db_work_omitted", jsv.Obj("type", "binary"))
			}
		}
		return Leaf{V: rv}
	}
	value := preview(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: doc}, "", 0)
	guidance := "Bounded sample preview; observed types are not a full schema."
	if len(omissions) > 0 {
		guidance = "Use find with a narrow projection for complete values; this is a structural preview only."
	}
	if omissions == nil {
		omissions = []any{}
	}
	return jsv.Obj("value", value, "preview_truncated", len(omissions) > 0, "omissions", omissions, "guidance", guidance)
}

func itoa(i int) string { return jsv.NumberString(float64(i)) }
