package pg

import (
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"

	"github.com/KingPin-1/db-work/internal/jsv"
)

// textOIDs keep precision-sensitive types as the server's text: int8, numeric, date/time types,
// intervals, json/jsonb and their arrays.
var textOIDs = map[uint32]bool{20: true, 1700: true, 1082: true, 1083: true, 1114: true, 1184: true, 1186: true, 1266: true, 114: true, 3802: true, 1016: true, 1231: true, 1182: true, 1183: true, 1115: true, 1185: true, 1187: true, 1270: true, 199: true, 3807: true}

// ParseText converts one text-format value the way pg-types did in 2.0.1. nil means SQL NULL.
func ParseText(oid uint32, text []byte) any {
	if text == nil {
		return nil
	}
	s := string(text)
	if textOIDs[oid] {
		return s
	}
	switch oid {
	case 21, 23, 26:
		return parseInt(s)
	case 700, 701:
		return jsv.ParseFloat(s)
	case 16:
		return parseBool(s)
	case 17:
		return byteaJSON(parseBytea(s))
	case 600:
		return parsePoint(s)
	case 718:
		return parseCircle(s)
	case 1000:
		return parseArray(s, func(e string) any { return parseBool(e) })
	case 1001:
		return parseArray(s, func(e string) any { return byteaJSON(parseBytea(e)) })
	case 1005, 1007, 1028:
		return parseArray(s, func(e string) any { return parseInt(e) })
	case 1017:
		return parseArray(s, func(e string) any { return parsePoint(e) })
	case 1021, 1022:
		return parseArray(s, func(e string) any { return jsv.ParseFloat(e) })
	case 651, 1014, 1015, 1008, 1009, 1040, 1041, 3907, 2951, 791:
		return parseArray(s, func(e string) any { return e })
	}
	return s
}

var intPrefix = regexp.MustCompile(`^[+-]?\d+`)

// parseInt is JavaScript's parseInt(s, 10).
func parseInt(s string) any {
	m := intPrefix.FindString(strings.TrimLeftFunc(s, jsv.IsSpace))
	if m == "" {
		return jsv.NaN
	}
	f, _ := strconv.ParseFloat(m, 64)
	return f
}

func parseBool(s string) bool {
	switch s {
	case "TRUE", "t", "true", "y", "yes", "on", "1":
		return true
	}
	return false
}

// parsePoint is pg-types' parsePoint: "(x,y)" to {x, y}.
func parsePoint(s string) any {
	if !strings.HasPrefix(s, "(") {
		return nil
	}
	inner := ""
	if len(s) >= 2 {
		inner = s[1 : len(s)-1]
	}
	parts := strings.Split(inner, ",")
	y := ""
	if len(parts) > 1 {
		y = parts[1]
	}
	return jsv.Obj("x", jsv.ParseFloat(parts[0]), "y", jsv.ParseFloat(y))
}

// parseCircle is pg-types' parseCircle: "<(x,y),r>" to {x, y, radius}.
func parseCircle(s string) any {
	if len(s) < 2 || (s[0] != '<' && s[1] != '(') {
		return nil
	}
	point, radius := "(", ""
	parsed := false
	for i := 2; i < len(s)-1; i++ {
		if !parsed {
			point += string(s[i])
		}
		if s[i] == ')' {
			parsed = true
			continue
		} else if !parsed {
			continue
		}
		if s[i] == ',' {
			continue
		}
		radius += string(s[i])
	}
	p, ok := parsePoint(point).(*jsv.Object)
	if !ok {
		return nil
	}
	p.Set("radius", jsv.ParseFloat(radius))
	return p
}

// parseBytea is postgres-bytea: hex (\x...) or the escape format.
func parseBytea(s string) []byte {
	if strings.HasPrefix(s, `\x`) {
		b, err := hex.DecodeString(s[2:])
		if err != nil {
			var out []byte
			for i := 2; i+1 < len(s); i += 2 {
				v, err := strconv.ParseUint(s[i:i+2], 16, 8)
				if err != nil {
					break
				}
				out = append(out, byte(v))
			}
			return out
		}
		return b
	}
	var out []byte
	for i := 0; i < len(s); {
		if s[i] != '\\' {
			out = append(out, s[i])
			i++
			continue
		}
		if i+4 <= len(s) && isOctal(s[i+1:i+4]) {
			v, _ := strconv.ParseUint(s[i+1:i+4], 8, 16)
			out = append(out, byte(v))
			i += 4
			continue
		}
		n := 1
		for i+n < len(s) && s[i+n] == '\\' {
			n++
		}
		for k := 0; k < n/2; k++ {
			out = append(out, '\\')
		}
		// A lone backslash makes postgres-bytea loop forever; PostgreSQL never sends one.
		i += max((n/2)*2, 1)
	}
	return out
}

func isOctal(s string) bool {
	if len(s) != 3 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '7' {
			return false
		}
	}
	return true
}

// byteaJSON is how a Node Buffer serializes: {"type":"Buffer","data":[...]}.
func byteaJSON(b []byte) any {
	data := make([]any, len(b))
	for i, c := range b {
		data[i] = float64(c)
	}
	return jsv.Obj("type", "Buffer", "data", data)
}

// parseArray is postgres-array's parser; transform runs on every non-NULL element.
func parseArray(s string, transform func(string) any) any {
	if s == "" {
		return nil
	}
	p := &arrayParser{source: s, transform: transform}
	out, err := p.parse(false)
	if err != nil {
		return s
	}
	return out
}

type arrayParser struct {
	source    string
	transform func(string) any
	position  int
	entries   []any
	recorded  []byte
	dimension int
}

func (p *arrayParser) eof() bool { return p.position >= len(p.source) }

func (p *arrayParser) next() (byte, bool, bool) {
	if p.position >= len(p.source) {
		p.position++
		return 0, false, false
	}
	c := p.source[p.position]
	p.position++
	if c == '\\' {
		if p.position >= len(p.source) {
			p.position++
			return 0, true, false
		}
		v := p.source[p.position]
		p.position++
		return v, true, true
	}
	return c, false, true
}

func (p *arrayParser) newEntry(includeEmpty bool) {
	if len(p.recorded) > 0 || includeEmpty {
		entry := string(p.recorded)
		var v any = entry
		if entry == "NULL" && !includeEmpty {
			v = nil
		} else {
			v = p.transform(entry)
		}
		p.entries = append(p.entries, v)
		p.recorded = p.recorded[:0]
	}
}

func (p *arrayParser) parse(nested bool) ([]any, error) {
	if len(p.source) > 0 && p.source[0] == '[' {
		for !p.eof() {
			c, _, _ := p.next()
			if c == '=' {
				break
			}
		}
	}
	quote := false
	for !p.eof() {
		c, escaped, ok := p.next()
		switch {
		case !ok:
		case c == '{' && !quote:
			p.dimension++
			if p.dimension > 1 {
				child := &arrayParser{source: p.source[p.position-1:], transform: p.transform}
				sub, err := child.parse(true)
				if err != nil {
					return nil, err
				}
				p.entries = append(p.entries, sub)
				p.position += child.position - 2
			}
		case c == '}' && !quote:
			p.dimension--
			if p.dimension == 0 {
				p.newEntry(false)
				if nested {
					return p.entries, nil
				}
			}
		case c == '"' && !escaped:
			if quote {
				p.newEntry(true)
			}
			quote = !quote
		case c == ',' && !quote:
			p.newEntry(false)
		default:
			p.recorded = append(p.recorded, c)
		}
	}
	if p.dimension != 0 {
		return nil, errUnbalanced
	}
	if p.entries == nil {
		p.entries = []any{}
	}
	return p.entries, nil
}

type parseError string

func (e parseError) Error() string { return string(e) }

const errUnbalanced = parseError("array dimension not balanced")

// PrepareParam is node-postgres' prepareValue for a JSON parameter: text sent with an unknown type.
func PrepareParam(v any) []byte {
	if v == nil {
		return nil
	}
	return []byte(prepare(v))
}

func prepare(v any) string {
	switch x := v.(type) {
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return jsv.NumberString(x)
	case string:
		return x
	case []any:
		return arrayString(x)
	}
	return string(jsv.Marshal(v))
}

func arrayString(items []any) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, item := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		switch x := item.(type) {
		case nil:
			b.WriteString("NULL")
		case []any:
			b.WriteString(arrayString(x))
		default:
			e := prepare(item)
			e = strings.ReplaceAll(e, `\`, `\\`)
			e = strings.ReplaceAll(e, `"`, `\"`)
			b.WriteString(`"` + e + `"`)
		}
	}
	b.WriteByte('}')
	return b.String()
}
