package engine

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/KingPin-1/db-work/internal/ejson"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/redis"
)

// SafeText escapes terminal control characters for human output (tab and newline are kept).
func SafeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r <= 0x08 || (r >= 0x0b && r <= 0x1f) || (r >= 0x7f && r <= 0x9f) {
			fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// readableDates shows canonical {"$date":{"$numberLong":"N"}} values as ISO text in human output.
func readableDates(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = readableDates(e)
		}
		return out
	case *jsv.Object:
		if x.Len() == 1 {
			if d, ok := x.Get("$date"); ok {
				if inner, ok := d.(*jsv.Object); ok {
					if nl, has := inner.Get("$numberLong"); has {
						if iso, ok := isoString(jsNumber(nl)); ok {
							return jsv.Obj("$date", iso)
						}
					}
				}
			}
		}
		o := jsv.NewObject()
		for _, k := range x.Keys() {
			e, _ := x.Get(k)
			o.Set(k, readableDates(e))
		}
		return o
	}
	return v
}

func jsNumber(v any) float64 {
	switch x := v.(type) {
	case string:
		return jsv.ToNumber(x)
	case float64:
		return x
	case bool:
		if x {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return jsv.NaN
}

// isoString is Date.prototype.toISOString for a time value.
func isoString(ms float64) (string, bool) {
	if math.IsNaN(ms) || math.Abs(ms) > 8.64e15 {
		return "", false
	}
	t := time.UnixMilli(int64(ms)).UTC()
	y := t.Year()
	year := fmt.Sprintf("%04d", y)
	if y < 0 || y > 9999 {
		sign := "+"
		if y < 0 {
			sign, y = "-", -y
		}
		year = sign + fmt.Sprintf("%06d", y)
	}
	return year + t.Format("-01-02T15:04:05.000Z"), true
}

// HumanValue is the indented, control-escaped preview of rows, cut at 12,000 characters.
func HumanValue(v any) string {
	text := string(jsv.MarshalIndent(readableDates(v)))
	if jsv.UTF16Len(text) > 12000 {
		text = jsv.UTF16Prefix(text, 12000) + "\n[human preview shortened; use --json and narrower projection for complete returned rows]"
	}
	return SafeText(text)
}

// PrintResult writes the envelope as one JSON line, or the human summary.
func PrintResult(env *jsv.Object, asJSON bool, stdout, stderr io.Writer) {
	if asJSON {
		stdout.Write(append(jsv.Marshal(env), '\n'))
		return
	}
	if ok, _ := env.Get("ok"); ok != true {
		e, _ := env.Get("error")
		eo, _ := e.(*jsv.Object)
		fmt.Fprintln(stderr, SafeText(eo.Str("code")+": "+eo.Str("message")))
		return
	}
	cmd, _ := env.Get("command")
	count, _ := env.Get("count")
	line := SafeText(display(cmd)) + ": " + display(count) + " row(s)"
	redisOutput := false
	if t, _ := env.Get("target"); t != nil {
		to := t.(*jsv.Object)
		redisOutput = to.Str("engine") == "redis"
		line += " — " + SafeText(to.Str("alias")) + " / " + SafeText(to.Str("database"))
	}
	fmt.Fprintln(stdout, line)
	rows, _ := env.Get("rows")
	if r, _ := rows.([]any); len(r) > 0 {
		fmt.Fprintln(stdout, HumanValue(rows))
	}
	warnings, _ := env.Get("warnings")
	for _, w := range warnings.([]any) {
		fmt.Fprintln(stderr, "Warning: "+SafeText(display(w)))
	}
	metaV, _ := env.Get("meta")
	meta := metaV.(*jsv.Object)
	if tr, _ := meta.Get("truncated"); tr == true {
		reason, _ := meta.Get("truncation_reason")
		if redisOutput {
			fmt.Fprintln(stderr, "Results omitted: "+SafeText(display(reason))+".")
			next, _ := env.Get("next")
			for _, hint := range next.([]any) {
				fmt.Fprintln(stderr, SafeText(display(hint)))
			}
		} else {
			fmt.Fprintln(stderr, "Results omitted: "+SafeText(display(reason))+". Narrow the projection or request the next page.")
		}
	}
	if mc, ok := meta.Get("matched_count"); ok {
		fmt.Fprintln(stdout, "matched_count: "+SafeText(display(mc))+" (exact)")
	}
}

// display is JavaScript's String(v) for envelope values.
func display(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return jsv.NumberString(x)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return "null"
	}
	return string(jsv.Marshal(v))
}

func encodeRedisRow(v any, sh *ejson.Shortener) any {
	switch x := v.(type) {
	case redis.Bytes:
		maxText := 0
		if sh != nil {
			maxText = sh.Max
		}
		encoded, shortened := redis.EncodeBytes(x, maxText)
		if shortened {
			sh.Count++
		}
		return encoded
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = encodeRedisRow(item, sh)
		}
		return out
	case *jsv.Object:
		out := jsv.NewObject()
		for _, k := range x.Keys() {
			item, _ := x.Get(k)
			out.Set(k, encodeRedisRow(item, sh))
		}
		return out
	default:
		return v
	}
}
