package redis

import (
	"encoding/base64"
	"unicode/utf8"

	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

const maxRequestBytes = input.MaxInput

type request struct {
	key, pattern                   []byte
	hasKey                         bool
	typ                            string
	fields                         [][]byte
	pagesize, length, offset, skip int
	cursor, streamBound            string
	reverse, details               bool
}

func Validate(o result.Options) error {
	_, err := parseRequest(o)
	return err
}

func parseRequest(o result.Options) (request, error) {
	r := request{pagesize: defaultPage, length: defaultLength, cursor: "0"}
	if len(o.Params) > 0 || o.Pagesize != nil || o.PageNo != nil {
		return r, werr.Input("Redis requires paging options in the request file.")
	}
	if o.All {
		return r, werr.Input("Redis list does not accept --all.")
	}
	if o.Sample != 0 {
		return r, werr.Input("Redis inspect does not accept --sample.")
	}
	if o.MaxText != 0 && (o.Command != "read" || o.MaxText < 100 || o.MaxText > 1000000) {
		return r, werr.Input("max-text must be an integer from 100 to 1000000.")
	}
	switch o.Command {
	case "doctor":
		if o.HasInput || o.HasObject {
			return r, werr.Input("Redis doctor accepts only a target.")
		}
	case "list":
		if o.HasObject {
			return r, werr.Input("Redis list accepts only a target and an optional request file.")
		}
		if o.HasInput {
			if err := input.KeysOnly(o.Input, []string{"prefix", "type", "pagesize", "position", "details"}, "Redis list request"); err != nil {
				return r, err
			}
			in := o.Input.(*jsv.Object)
			if v, has := in.Get("details"); has {
				var ok bool
				if r.details, ok = v.(bool); !ok {
					return r, werr.Input("details must be true or false.")
				}
			}
			if in.Has("type") {
				r.typ = in.Str("type")
				if !knownType(r.typ) {
					return r, badType()
				}
			}
			err := parseScan(&r, in)
			return r, err
		}
	case "inspect", "count":
		switch {
		case o.HasObject && o.HasInput:
			return r, werr.Input("Provide a Redis key position or --file, one only.")
		case o.HasObject:
			if o.Object == "" || len(o.Object) > maxKey || !utf8.ValidString(o.Object) {
				return r, werr.Input("Use --file for an empty or binary Redis key. Keys must fit within 1 MiB.")
			}
			r.key, r.hasKey = []byte(o.Object), true
		case o.HasInput:
			if err := input.KeysOnly(o.Input, []string{"key"}, "Redis key request"); err != nil {
				return r, err
			}
			err := parseKey(&r, o.Input.(*jsv.Object))
			return r, err
		case o.Command == "inspect":
			return r, werr.Input("Redis inspect requires a key position or --file.")
		}
	case "read":
		if !o.HasInput {
			return r, werr.Input("This command requires --file.")
		}
		if o.HasObject {
			return r, werr.Input("Redis read requires the key in its request file.")
		}
		err := parseRead(&r, o.Input)
		return r, err
	default:
		return r, werr.Input("This command is not supported on Redis targets.")
	}
	return r, nil
}

func parseRead(r *request, v any) error {
	in, ok := v.(*jsv.Object)
	if !ok || in == nil {
		return werr.Input("Redis read request must be an object.")
	}
	r.typ = in.Str("type")
	keys := []string{"key", "type"}
	switch r.typ {
	case "string":
		keys = append(keys, "length", "position")
	case "hash":
		if in.Has("fields") {
			keys = append(keys, "fields")
			break
		}
		fallthrough
	case "set":
		keys = append(keys, "pagesize", "prefix", "position")
	case "list", "zset", "stream":
		keys = append(keys, "pagesize", "reverse", "position")
	default:
		return badType()
	}
	if err := input.KeysOnly(in, keys, "Redis read request"); err != nil {
		return err
	}
	if err := parseKey(r, in); err != nil {
		return err
	}
	if fields, has := in.Get("fields"); has {
		items, ok := fields.([]any)
		if !ok || len(items) == 0 || len(items) > maxFields {
			return werr.Input("fields must be an array of 1 to 100 byte strings.")
		}
		remaining := maxRequestBytes - len(r.key)
		for _, v := range items {
			field, ok := parseBytes(v, remaining)
			if !ok {
				return werr.Input("Redis fields must be byte strings within the input limit.")
			}
			r.fields = append(r.fields, field)
			remaining -= len(field)
		}
		return nil
	}
	if r.typ == "hash" || r.typ == "set" {
		return parseScan(r, in)
	}
	if v, has := in.Get("reverse"); has {
		if r.reverse, ok = v.(bool); !ok {
			return werr.Input("reverse must be true or false.")
		}
	}
	pos, hasPosition := in.Get("position")
	switch r.typ {
	case "string":
		r.pagesize = 1
		if v, has := in.Get("length"); has {
			if r.length, ok = integer(v, 1, maxLength); !ok {
				return werr.Input("length must be an integer from 1 to 524288.")
			}
		}
		if hasPosition {
			return parseOffset(r, pos, maxOffset)
		}
	case "list", "zset", "stream":
		if err := parsePagesize(r, in); err != nil {
			return err
		}
		if !hasPosition {
			return nil
		}
		if r.typ != "stream" {
			return parseOffset(r, pos, maxIndex)
		}
		field := "after"
		if r.reverse {
			field = "before"
		}
		if err := input.KeysOnly(pos, []string{field}, "Redis stream position"); err != nil {
			return err
		}
		id := pos.(*jsv.Object).Str(field)
		if _, ok := parseID(id); !ok {
			return werr.Input("Redis stream position requires a canonical stream ID.")
		}
		r.streamBound = id
	}
	return nil
}

func parseKey(r *request, in *jsv.Object) error {
	v, _ := in.Get("key")
	b, ok := parseBytes(v, maxKey)
	if !ok {
		return werr.Input("Redis key must be a byte string of at most 1 MiB.")
	}
	r.key, r.hasKey = b, true
	return nil
}

func parseScan(r *request, in *jsv.Object) error {
	if err := parsePagesize(r, in); err != nil {
		return err
	}
	if v, has := in.Get("prefix"); has {
		prefix, ok := parseBytes(v, maxPrefix)
		if !ok {
			return werr.Input("Redis prefix must be a byte string of at most 128 bytes.")
		}
		r.pattern = escapePrefix(prefix)
	}
	if v, has := in.Get("position"); has {
		if err := input.KeysOnly(v, []string{"cursor", "skip"}, "Redis scan position"); err != nil {
			return err
		}
		pos := v.(*jsv.Object)
		r.cursor = pos.Str("cursor")
		if _, ok := unsigned(r.cursor); !ok {
			return werr.Input("cursor must be a canonical unsigned 64-bit decimal string.")
		}
		skip, _ := pos.Get("skip")
		var ok bool
		if r.skip, ok = integer(skip, 0, maxScanItems); !ok {
			return werr.Input("skip must be an integer from 0 to 4096.")
		}
	}
	return nil
}

func parsePagesize(r *request, in *jsv.Object) error {
	if v, has := in.Get("pagesize"); has {
		var ok bool
		if r.pagesize, ok = integer(v, 1, maxPage); !ok {
			return werr.Input("pagesize must be an integer from 1 to 200.")
		}
	}
	return nil
}

func parseOffset(r *request, v any, max int) error {
	if err := input.KeysOnly(v, []string{"offset"}, "Redis range position"); err != nil {
		return err
	}
	offset, _ := v.(*jsv.Object).Get("offset")
	var ok bool
	if r.offset, ok = integer(offset, 0, max); !ok {
		if max == maxOffset {
			return werr.Input("offset must be an integer from 0 to 536870911.")
		}
		return werr.Input("offset must be an integer from 0 to 10000.")
	}
	return nil
}

func integer(v any, min, max int) (int, bool) {
	n, ok := v.(float64)
	if !ok || !jsv.IsInteger(n) || n < float64(min) || n > float64(max) {
		return 0, false
	}
	return int(n), true
}

func parseBytes(v any, max int) ([]byte, bool) {
	switch x := v.(type) {
	case string:
		if len(x) <= max && utf8.ValidString(x) {
			return []byte(x), true
		}
	case *jsv.Object:
		s, ok := x.Get("base64")
		encoded, text := s.(string)
		if !ok || !text || x.Len() != 1 || len(encoded) > base64.StdEncoding.EncodedLen(max) {
			return nil, false
		}
		b, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err == nil && len(b) <= max && base64.StdEncoding.EncodeToString(b) == encoded {
			return b, true
		}
	}
	return nil, false
}

func badType() error {
	return werr.Input("Redis type must be string, list, hash, set, zset or stream.")
}

type keyType struct {
	size operation
	unit string
}

var keyTypes = map[string]keyType{
	"string": {opStrlen, "bytes"},
	"list":   {opLlen, "elements"},
	"hash":   {opHlen, "fields"},
	"set":    {opScard, "members"},
	"zset":   {opZcard, "members"},
	"stream": {opXlen, "entries"},
}

func knownType(typ string) bool { _, ok := keyTypes[typ]; return ok }
