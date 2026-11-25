// Package jsv holds JSON values with the semantics 2.0.1 had in JavaScript: ordered objects,
// float64 numbers printed like Number.prototype.toString, and JSON.stringify escaping.
// Values are nil, bool, string, float64, *Object, []any or Raw.
package jsv

import (
	"bytes"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// NaN is JavaScript's canonical NaN bit pattern, which js-bson writes into BSON doubles.
var NaN = math.Float64frombits(0x7ff8000000000000)

// Raw is already-encoded JSON, written as is.
type Raw []byte

// Object keeps keys in insertion order. Setting an existing key replaces its value in place.
type Object struct {
	keys []string
	vals map[string]any
}

func NewObject() *Object { return &Object{vals: map[string]any{}} }

// Obj builds an object from alternating keys and values.
func Obj(kv ...any) *Object {
	o := NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func (o *Object) Set(k string, v any) *Object {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
	return o
}

func (o *Object) Get(k string) (any, bool) {
	if o == nil {
		return nil, false
	}
	v, ok := o.vals[k]
	return v, ok
}

// Str returns a string field or "".
func (o *Object) Str(k string) string { v, _ := o.Get(k); s, _ := v.(string); return s }

func (o *Object) Has(k string) bool { _, ok := o.Get(k); return ok }

func (o *Object) Delete(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	return append([]string(nil), o.keys...)
}

func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Clone copies the top level only.
func (o *Object) Clone() *Object {
	c := NewObject()
	for _, k := range o.Keys() {
		c.Set(k, o.vals[k])
	}
	return c
}

// IsArrayIndex reports whether JavaScript treats k as an integer index, which ordinary objects list
// first in ascending order.
func IsArrayIndex(k string) bool {
	if k == "" || len(k) > 10 || (len(k) > 1 && k[0] == '0') {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < '0' || k[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(k, 10, 64)
	return err == nil && n < math.MaxUint32
}

// JSOrder returns the keys in JavaScript property order: integer indexes ascending, then the rest as inserted.
func JSOrder(keys []string) []string {
	var idx, rest []string
	for _, k := range keys {
		if IsArrayIndex(k) {
			idx = append(idx, k)
		} else {
			rest = append(rest, k)
		}
	}
	sort.Slice(idx, func(i, j int) bool {
		a, _ := strconv.ParseUint(idx[i], 10, 64)
		b, _ := strconv.ParseUint(idx[j], 10, 64)
		return a < b
	})
	return append(idx, rest...)
}

// Reorder rewrites every object in v into JavaScript property order, as JSON.parse would create it.
func Reorder(v any) any {
	switch x := v.(type) {
	case *Object:
		o := NewObject()
		for _, k := range JSOrder(x.keys) {
			o.Set(k, Reorder(x.vals[k]))
		}
		return o
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = Reorder(e)
		}
		return out
	}
	return v
}

// NumberString formats f like JavaScript's Number.prototype.toString().
func NumberString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	e := strconv.FormatFloat(f, 'e', -1, 64)
	mant, exp, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	x, _ := strconv.Atoi(exp)
	k, n := len(digits), x+1
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	es := "+"
	if n-1 < 0 {
		es = "-"
	}
	ev := strconv.Itoa(abs(n - 1))
	if k == 1 {
		return sign + digits + "e" + es + ev
	}
	return sign + digits[:1] + "." + digits[1:] + "e" + es + ev
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// ToFixed1 is (f).toFixed(1) for finite f.
func ToFixed1(f float64) string {
	if math.Abs(f) >= 1e21 {
		return NumberString(f)
	}
	s := strconv.FormatFloat(f, 'f', 1, 64)
	if s == "-0.0" {
		return "0.0"
	}
	return s
}

func IsInteger(f float64) bool { return !math.IsInf(f, 0) && !math.IsNaN(f) && f == math.Trunc(f) }

func IsSafeInteger(f float64) bool { return IsInteger(f) && math.Abs(f) <= 1<<53-1 }

// UTF16Len is JavaScript's String.prototype.length.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// UTF16Prefix returns the first n UTF-16 code units of s, never splitting a surrogate pair.
func UTF16Prefix(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// Marshal encodes v like JSON.stringify(v).
func Marshal(v any) []byte {
	var b bytes.Buffer
	write(&b, v, "", "")
	return b.Bytes()
}

// MarshalIndent encodes v like JSON.stringify(v, null, 2).
func MarshalIndent(v any) []byte {
	var b bytes.Buffer
	write(&b, v, "  ", "\n")
	return b.Bytes()
}

func write(b *bytes.Buffer, v any, indent, prefix string) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		WriteString(b, x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			b.WriteString("null")
		} else {
			b.WriteString(NumberString(x))
		}
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case Raw:
		b.Write(x)
	case *Object:
		if x == nil {
			b.WriteString("null")
			return
		}
		if len(x.keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteByte('{')
		inner := prefix + indent
		for i, k := range x.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if indent != "" {
				b.WriteString(inner)
			}
			WriteString(b, k)
			b.WriteByte(':')
			if indent != "" {
				b.WriteByte(' ')
			}
			write(b, x.vals[k], indent, inner)
		}
		if indent != "" {
			b.WriteString(prefix)
		}
		b.WriteByte('}')
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteByte('[')
		inner := prefix + indent
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if indent != "" {
				b.WriteString(inner)
			}
			write(b, e, indent, inner)
		}
		if indent != "" {
			b.WriteString(prefix)
		}
		b.WriteByte(']')
	case []string:
		arr := make([]any, len(x))
		for i, s := range x {
			arr[i] = s
		}
		write(b, arr, indent, prefix)
	default:
		panic("jsv: unsupported value type")
	}
}

const hexDigits = "0123456789abcdef"

// WriteString writes s quoted the way JSON.stringify does; invalid UTF-8 becomes U+FFFD.
func WriteString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch c {
			case '"':
				b.WriteString(`\"`)
			case '\\':
				b.WriteString(`\\`)
			case '\b':
				b.WriteString(`\b`)
			case '\f':
				b.WriteString(`\f`)
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				if c < 0x20 {
					b.WriteString(`\u00`)
					b.WriteByte(hexDigits[c>>4])
					b.WriteByte(hexDigits[c&15])
				} else {
					b.WriteByte(c)
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteString("�")
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	b.WriteByte('"')
}

// Quote returns s as a JSON.stringify string literal.
func Quote(s string) string {
	var b bytes.Buffer
	WriteString(&b, s)
	return b.String()
}

// IsSpace is JavaScript's \s and String.prototype.trim whitespace set.
func IsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// Trim is String.prototype.trim.
func Trim(s string) string { return strings.TrimFunc(s, IsSpace) }

// ToNumber is JavaScript's Number(string).
func ToNumber(s string) float64 {
	t := Trim(s)
	if t == "" {
		return 0
	}
	if len(t) > 2 && t[0] == '0' {
		base := 0
		switch t[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			var f float64
			for _, c := range t[2:] {
				d := digitValue(c)
				if d < 0 || d >= base {
					return NaN
				}
				f = f*float64(base) + float64(d)
			}
			return f
		}
	}
	switch t {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if !isDecimalLiteral(t) {
		return NaN
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return f
		}
		return NaN
	}
	return f
}

func digitValue(c rune) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 10
	}
	return -1
}

// isDecimalLiteral matches StrDecimalLiteral: [+-] (digits [. digits] | . digits) [e [+-] digits].
func isDecimalLiteral(s string) bool {
	return decimalPrefix(s) == len(s) && len(s) > 0
}

// decimalPrefix returns the length of the longest StrDecimalLiteral prefix of s, or 0.
func decimalPrefix(s string) int {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	intDigits := i - start
	frac := 0
	if i < len(s) && s[i] == '.' {
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		frac = j - i - 1
		if intDigits > 0 || frac > 0 {
			i = j
		}
	}
	if intDigits == 0 && frac == 0 {
		return 0
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		k := j
		for k < len(s) && s[k] >= '0' && s[k] <= '9' {
			k++
		}
		if k > j {
			i = k
		}
	}
	return i
}

// ParseFloat is JavaScript's global parseFloat.
func ParseFloat(s string) float64 {
	t := strings.TrimLeftFunc(s, IsSpace)
	for _, inf := range []string{"Infinity", "+Infinity"} {
		if strings.HasPrefix(t, inf) {
			return math.Inf(1)
		}
	}
	if strings.HasPrefix(t, "-Infinity") {
		return math.Inf(-1)
	}
	n := decimalPrefix(t)
	if n == 0 {
		return NaN
	}
	f, err := strconv.ParseFloat(t[:n], 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return f
		}
		return NaN
	}
	return f
}

// ToInt32 is JavaScript's ToInt32 (x | 0).
func ToInt32(f float64) int32 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	t := math.Trunc(f)
	m := math.Mod(t, 4294967296)
	if m < 0 {
		m += 4294967296
	}
	return int32(uint32(m))
}

// DecodeUTF16 turns UTF-16 code units into a string, replacing unpaired surrogates with U+FFFD.
func DecodeUTF16(units []uint16) string { return string(utf16.Decode(units)) }

// DecodeURIComponent follows ECMAScript's Decode: every escape must be well formed and each
// multi-byte group must be one valid UTF-8 character; ok is false where JavaScript throws URIError.
func DecodeURIComponent(s string) (string, bool) {
	hexByte := func(i int) (byte, bool) {
		if i+2 >= len(s) {
			return 0, false
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		return byte(v), err == nil
	}
	var b []byte
	for k := 0; k < len(s); k++ {
		if s[k] != '%' {
			b = append(b, s[k])
			continue
		}
		first, ok := hexByte(k)
		if !ok {
			return "", false
		}
		k += 2
		if first < 0x80 {
			b = append(b, first)
			continue
		}
		n := 0
		for mask := byte(0x80); first&mask != 0; mask >>= 1 {
			n++
		}
		if n == 1 || n > 4 {
			return "", false
		}
		octets := []byte{first}
		for j := 1; j < n; j++ {
			k++
			if k >= len(s) || s[k] != '%' {
				return "", false
			}
			v, ok := hexByte(k)
			if !ok {
				return "", false
			}
			k += 2
			octets = append(octets, v)
		}
		if !utf8.Valid(octets) || utf8.RuneCount(octets) != 1 {
			return "", false
		}
		b = append(b, octets...)
	}
	return string(b), true
}
