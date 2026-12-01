package redis

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"
)

type shortWriter struct{ bytes.Buffer }

func (w *shortWriter) Write(data []byte) (int, error) {
	return w.Buffer.Write(data[:min(2, len(data))])
}

type shortReader struct{ io.Reader }

func (r shortReader) Read(data []byte) (int, error) {
	return r.Reader.Read(data[:min(2, len(data))])
}

func TestRESPEncoding(t *testing.T) {
	var w shortWriter
	if err := writeRequest(&w, tokens("GETRANGE", "", "\x00\xff\r\n")); err != nil {
		t.Fatal(err)
	}
	want := "*3\r\n$8\r\nGETRANGE\r\n$0\r\n\r\n$4\r\n\x00\xff\r\n\r\n"
	if w.String() != want {
		t.Fatalf("wire = %q, want %q", w.String(), want)
	}
	v, denied, n, err := readReply(bufio.NewReaderSize(shortReader{&w}, maxLine), opGetrange, maxReply)
	if err != nil || denied != nil || n != len(want) || !v.is('*') || len(v.items) != 3 ||
		string(v.items[1].data) != "" || string(v.items[2].data) != "\x00\xff\r\n" {
		t.Fatalf("decoded %+v, %v, %d, %v", v, denied, n, err)
	}
}

func readFrame(frame string, limit int) (reply, *errorReply, int, error) {
	return readReply(bufio.NewReaderSize(strings.NewReader(frame), maxLine), opScan, limit)
}

func TestRESPScalars(t *testing.T) {
	frame := "*8\r\n+OK\r\n:+9223372036854775807\r\n:-9223372036854775808\r\n$-1\r\n$0\r\n\r\n*-1\r\n*0\r\n*1\r\n+\r\n"
	got, rejected, n, err := readFrame(frame, maxReply)
	if err != nil || rejected != nil || n != len(frame) || len(got.items) != 8 {
		t.Fatalf("decoded %v, %v, %d, %v", got, rejected, n, err)
	}
	a := got.items
	if !a[0].ok() || a[1].integer != math.MaxInt64 || a[2].integer != math.MinInt64 ||
		a[3].kind != '$' || !a[3].null || !a[4].is('$') || len(a[4].data) != 0 ||
		a[5].kind != '*' || !a[5].null || !a[6].is('*') || len(a[6].items) != 0 ||
		!a[7].items[0].is('+') {
		t.Fatalf("wrong scalar semantics: %+v", a)
	}
}

func respBulk(s string) string {
	return "$" + strconv.Itoa(len(s)) + "\r\n" + s + "\r\n"
}

func respArray(frames ...string) string {
	return "*" + strconv.Itoa(len(frames)) + "\r\n" + strings.Join(frames, "")
}

func respStrings(strings ...string) string {
	frames := make([]string, 0, len(strings))
	for _, s := range strings {
		frames = append(frames, respBulk(s))
	}
	return respArray(frames...)
}

func assertFailure(t *testing.T, err error, reason string) {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) || f.Reason != reason {
		t.Fatalf("error = %v, want %s", err, reason)
	}
}

func TestRESPBudgets(t *testing.T) {
	bulk := respBulk(strings.Repeat("b", maxBulk))
	total := respArray(bulk, respBulk(strings.Repeat("c", maxReply-len(bulk)-len("*2\r\n")-len("$2097100\r\n\r\n"))))
	if len(total) != maxReply {
		t.Fatalf("bad fixture size: %d", len(total))
	}
	array := func(n int) string {
		return "*" + strconv.Itoa(n) + "\r\n" + strings.Repeat("+\r\n", n)
	}
	for _, tc := range []struct {
		name, frame string
		limit       int
	}{
		{"line", "+" + strings.Repeat("a", maxLine-3) + "\r\n", maxReply},
		{"bulk", bulk, maxReply},
		{"array", array(maxArray), maxReply},
		{"nodes", respArray(array(8190), array(8191)), maxReply},
		{"depth", strings.Repeat("*1\r\n", maxDepth-1) + "*0\r\n", maxReply},
		{"reply", total, maxReply},
		{"remaining", "+OK\r\n", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, n, err := readFrame(tc.frame, tc.limit); err != nil || n != len(tc.frame) {
				t.Fatalf("at boundary got %d bytes, %v", n, err)
			}
		})
	}
	for _, frame := range []string{
		"+" + strings.Repeat("a", maxLine-2) + "\r\n",
		"$2097153\r\n", "*8193\r\n", "$9223372036854775807\r\n",
		respArray(array(8191), array(8191)), strings.Repeat("*1\r\n", maxDepth) + "+\r\n",
		respArray(bulk, respBulk(strings.Repeat("c", maxReply-len(bulk)-len("*2\r\n")-len("$2097100\r\n\r\n")+1))),
	} {
		_, _, _, err := readFrame(frame, maxReply)
		assertFailure(t, err, "limit")
	}
	_, _, n, err := readFrame("+OK\r\n", 4)
	assertFailure(t, err, "limit")
	if n != 4 {
		t.Fatalf("read %d bytes for a 4-byte budget", n)
	}
}

func TestRESPRejectMalformed(t *testing.T) {
	for _, frame := range []string{
		"+OK\n", "+bad\rline\r\n", "+truncated", "+OK\r\n+x\r\n", "\r\n",
		":9223372036854775808\r\n", ":-9223372036854775809\r\n", ":+-1\r\n", ":01a\r\n", ":\r\n",
		"$-2\r\n", "$-0\r\n", "*-01\r\n", "$+1\r\n", "$9223372036854775808\r\n",
		"$4\r\nx", "$1\r\nX\r!", "$1\r\nX\r", "*2\r\n+\r\n", "*1\r\n-ERR secret\r\n",
		"-\r\n", "_\r\n", "%0\r\n", "~0\r\n", ",1.0\r\n", "#t\r\n", "PING\r\n",
	} {
		_, _, _, err := readFrame(frame, maxReply)
		assertFailure(t, err, "protocol")
	}
	_, _, _, err := readFrame("", maxReply)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("before frame: %v", err)
	}
}

func FuzzRESP(f *testing.F) {
	for _, s := range []string{"+OK\r\n", "*-1\r\n", respStrings("0", "\x00\xff"), "*8193\r\n", "$99999999999999999\r\n", "$1\r\nx\n", "_\r\n", "+OK\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, frame string) {
		if len(frame) > 8192 {
			return
		}
		_, _, n, err := readFrame(frame, 8192)
		if err == nil && n < maxLine && n != len(frame) {
			t.Fatalf("accepted a frame with surplus input")
		}
		if n > len(frame) || n > 8192 {
			t.Fatalf("invalid byte count %d", n)
		}
	})
}
