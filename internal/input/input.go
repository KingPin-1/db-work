// Package input reads request files and stdin with 2.0.1's limits and decoding rules.
package input

import (
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

const MaxInput = 4 * 1024 * 1024

var (
	ErrFile     = werr.New("INPUT_FILE", "Cannot read input file. Check the path and permissions.")
	ErrTooLarge = werr.Input("Input exceeds 4 MiB.")
)

// MaxTimeMS is the Mongo per-operation deadline, also reported as meta.query_timeout_ms.
const MaxTimeMS = 10000

// DecodeText decodes bytes by BOM: UTF-16 LE/BE (as written by Windows PowerShell 5.1) or UTF-8.
// Malformed sequences become U+FFFD the way the WHATWG decoders in Node do it.
func DecodeText(data []byte) string {
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xfe {
		return decodeUTF16(data[2:], false)
	}
	if len(data) >= 2 && data[0] == 0xfe && data[1] == 0xff {
		return decodeUTF16(data[2:], true)
	}
	return DecodeUTF8(data)
}

func decodeUTF16(b []byte, big bool) string {
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if big {
			units = append(units, uint16(b[i])<<8|uint16(b[i+1]))
		} else {
			units = append(units, uint16(b[i+1])<<8|uint16(b[i]))
		}
	}
	s := jsv.DecodeUTF16(units)
	if len(b)%2 == 1 {
		s += "�"
	}
	return s
}

// DecodeUTF8 replaces each maximal ill-formed subsequence with one U+FFFD (WHATWG Encoding).
func DecodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			sb.WriteByte(c)
			i++
			continue
		}
		need, lo, hi := 0, byte(0x80), byte(0xbf)
		switch {
		case c >= 0xc2 && c <= 0xdf:
			need = 1
		case c == 0xe0:
			need, lo = 2, 0xa0
		case c == 0xed:
			need, hi = 2, 0x9f
		case c >= 0xe1 && c <= 0xef:
			need = 2
		case c == 0xf0:
			need, lo = 3, 0x90
		case c == 0xf4:
			need, hi = 3, 0x8f
		case c >= 0xf1 && c <= 0xf3:
			need = 3
		default:
			sb.WriteString("�")
			i++
			continue
		}
		j := i + 1
		ok := true
		for k := 0; k < need; k++ {
			if j >= len(b) || b[j] < lo || b[j] > hi {
				ok = false
				break
			}
			lo, hi = 0x80, 0xbf
			j++
		}
		if ok {
			sb.Write(b[i:j])
		} else {
			sb.WriteString("�")
		}
		i = j
	}
	return sb.String()
}

// StripBOM removes one leading U+FEFF.
func StripBOM(s string) string { return strings.TrimPrefix(s, "\uFEFF") }

// ReadText reads a request file, or stdin for "-", up to 4 MiB.
func ReadText(file string, stdin io.Reader) (string, error) {
	data, err := ReadBytes(file, stdin)
	if err != nil {
		return "", err
	}
	return Text(data)
}

func ReadBytes(file string, stdin io.Reader) ([]byte, error) {
	if file == "" {
		return nil, werr.Input("Provide --file PATH (or - for stdin).")
	}
	var data []byte
	var err error
	if file == "-" {
		data, err = io.ReadAll(io.LimitReader(stdin, MaxInput+1))
	} else {
		var f *os.File
		if f, err = os.Open(file); err == nil {
			data, err = io.ReadAll(io.LimitReader(f, MaxInput+1))
			f.Close()
		}
	}
	if err != nil {
		return nil, ErrFile
	}
	return data, nil
}

func Text(data []byte) (string, error) {
	if len(data) > MaxInput {
		return "", ErrTooLarge
	}
	return StripBOM(DecodeText(data)), nil
}

// ParseJSON is 2.0.1's parseInput(text, false): the number check first, then JSON.parse
// (with JavaScript key order).
func ParseJSON(text string) (any, error) {
	if err := NumberCheck(text); err != nil {
		return nil, err
	}
	v, err := jsv.Parse(text)
	if err != nil {
		return nil, werr.Input("Invalid JSON/Extended JSON input.")
	}
	return jsv.Reorder(v), nil
}

// NumberCheck maps jsv.CheckNumbers to 2.0.1's messages.
func NumberCheck(text string) error {
	switch err := jsv.CheckNumbers(text); {
	case errors.Is(err, jsv.ErrNonFinite):
		return werr.Input("Nonfinite numeric literal; use explicit Extended JSON for Mongo values.")
	case errors.Is(err, jsv.ErrUnsafeInteger):
		return werr.Input("Unsafe JSON integer literal. Use $numberLong in Mongo EJSON or a string parameter in PostgreSQL.")
	case err != nil:
		return werr.Input("Invalid JSON/Extended JSON input.")
	}
	return nil
}

// IsDocument reports a plain JSON object.
func IsDocument(v any) bool { o, ok := v.(*jsv.Object); return ok && o != nil }

// KeysOnly rejects objects with keys outside allowed.
func KeysOnly(v any, allowed []string, label string) error {
	o, ok := v.(*jsv.Object)
	if !ok || o == nil {
		return werr.Input(label + " must be an object.")
	}
	for _, k := range o.Keys() {
		found := false
		for _, a := range allowed {
			if a == k {
				found = true
				break
			}
		}
		if !found {
			return werr.Input(label + " has unsupported keys. Allowed: " + strings.Join(allowed, ", ") + ".")
		}
	}
	return nil
}

// Page is a validated pagesize/page_no pair.
type Page struct {
	Size, No, Offset int
}

// PageOptions is 2.0.1's pageOptions over already-converted numbers; absent values are NaN-free defaults.
func PageOptions(pagesize, pageNo *float64) (Page, error) {
	size, no := 20.0, 1.0
	if pagesize != nil {
		size = *pagesize
	}
	if pageNo != nil {
		no = *pageNo
	}
	if !jsv.IsSafeInteger(size) || size < 1 || size > 200 {
		return Page{}, werr.Input("pagesize must be an integer from 1 to 200.")
	}
	if !jsv.IsSafeInteger(no) || no < 1 || (no-1)*size > 10000 {
		return Page{}, werr.Input("page_no must be positive and skip at most 10000 records.")
	}
	return Page{Size: int(size), No: int(no), Offset: int((no - 1) * size)}, nil
}
