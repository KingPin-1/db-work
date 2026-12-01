package redis

import (
	"math"
	"testing"

	"github.com/KingPin-1/db-work/internal/jsv"
)

func TestEncodeRedisBytes(t *testing.T) {
	for _, tc := range []struct {
		value string
		max   int
		json  string
		short bool
	}{
		{"", 0, `""`, false}, {"\x00", 0, `"\u0000"`, false}, {"001", 0, `"001"`, false},
		{`{"k":3}`, 0, `"{\"k\":3}"`, false},
		{"\xff\x00", 0, `{"base64":"/wA="}`, false}, {"\xc0\xaf", 0, `{"base64":"wK8="}`, false},
		{"é", 0, `"é"`, false}, {"é"[:1], 0, `{"base64":"ww=="}`, false},
		{"😀", 2, `"😀"`, false}, {"a😀b", 2, `{"db_work_shortened":{"prefix":"a","length":4}}`, true},
		{"\xff\x00", 1, `{"db_work_shortened":{"type":"binary","length":2}}`, true},
		{"\xff\x00", 2, `{"base64":"/wA="}`, false},
	} {
		got, short := EncodeBytes(Bytes(tc.value), tc.max)
		if string(jsv.Marshal(got)) != tc.json || short != tc.short {
			t.Fatalf("%q, %d = %s, %v", tc.value, tc.max, jsv.Marshal(got), short)
		}
	}
}

func TestRedisExactMetadata(t *testing.T) {
	if got := jsv.Marshal(observedInteger(math.MaxInt64)); string(got) != `"9223372036854775807"` {
		t.Fatalf("large size = %s", got)
	}
	if got := jsv.Marshal(observedInteger(maxSafeInteger)); string(got) != `9007199254740991` {
		t.Fatalf("safe size = %s", got)
	}
	for _, valid := range []string{"0", "-0", "1.25", "+1.", "-.5", "1.7976931348623157e+308", "-5e-324", "+inf", "-inf", "inf"} {
		if !scorePattern.MatchString(valid) {
			t.Errorf("rejected score %q", valid)
		}
	}
	for _, invalid := range []string{"", "NaN", "-NaN", "Infinity", "0x2p1", "1_000", " 1", "2\n", "1e", "1+2"} {
		if scorePattern.MatchString(invalid) {
			t.Errorf("accepted score %q", invalid)
		}
	}
	a, ok := parseID("18446744073709551615-18446744073709551614")
	b, okB := parseID("18446744073709551615-18446744073709551615")
	if !ok || !okB || !a.before(b) || b.before(a) || b.before(b) {
		t.Fatal("large stream IDs lost ordering")
	}
}
