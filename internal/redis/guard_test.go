package redis

import (
	"context"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGuardAllowsFixedTemplates(t *testing.T) {
	for _, tc := range []struct {
		op   operation
		args []string
		wire []string
	}{
		{opAuthDefault, []string{"\x00secret"}, []string{"AUTH", "\x00secret"}},
		{opAuthNamed, []string{"user", "\r\np"}, []string{"AUTH", "user", "\r\np"}},
		{opInfoServer, nil, []string{"INFO", "SERVER"}},
		{opInfoKeyspace, nil, []string{"INFO", "KEYSPACE"}},
		{opWhoami, nil, []string{"ACL", "WHOAMI"}},
		{opSelect, []string{"2147483647"}, []string{"SELECT", "2147483647"}},
		{opNoTouch, nil, []string{"CLIENT", "NO-TOUCH", "ON"}},
		{opGetuser, []string{"self"}, []string{"ACL", "GETUSER", "self"}},
		{opDryrun, []string{"self", "SET"}, []string{"ACL", "DRYRUN", "self", "SET", "__db_work_acl_probe__", "0"}},
		{opDryrun, []string{"self", "DEL"}, []string{"ACL", "DRYRUN", "self", "DEL", "__db_work_acl_probe__"}},
		{opDryrun, []string{"self", "FLUSHDB"}, []string{"ACL", "DRYRUN", "self", "FLUSHDB"}},
		{opDBSize, nil, []string{"DBSIZE"}},
		{opType, []string{"key"}, []string{"TYPE", "key"}},
		{opPTTL, []string{"key"}, []string{"PTTL", "key"}},
		{opStrlen, []string{"key"}, []string{"STRLEN", "key"}},
		{opHlen, []string{"key"}, []string{"HLEN", "key"}},
		{opLlen, []string{"key"}, []string{"LLEN", "key"}},
		{opScard, []string{"key"}, []string{"SCARD", "key"}},
		{opZcard, []string{"key"}, []string{"ZCARD", "key"}},
		{opXlen, []string{"key"}, []string{"XLEN", "key"}},
		{opScan, []string{"0"}, []string{"SCAN", "0", "COUNT", "100"}},
		{opScan, []string{"0", "string"}, []string{"SCAN", "0", "COUNT", "100", "TYPE", "string"}},
		{opScan, []string{"18446744073709551615", `\**`, "zset"}, []string{"SCAN", "18446744073709551615", "MATCH", `\**`, "COUNT", "100", "TYPE", "zset"}},
		{opHscan, []string{"", "0", `a\?*`}, []string{"HSCAN", "", "0", "MATCH", `a\?*`, "COUNT", "100"}},
		{opSscan, []string{"k", "1"}, []string{"SSCAN", "k", "1", "COUNT", "100"}},
		{opGetrange, []string{"k", "0", "524288"}, []string{"GETRANGE", "k", "0", "524288"}},
		{opLrange, []string{"k", "0", "200"}, []string{"LRANGE", "k", "0", "200"}},
		{opLrange, []string{"k", "-10002", "-10001"}, []string{"LRANGE", "k", "-10002", "-10001"}},
		{opZrange, []string{"k", "0", "200"}, []string{"ZRANGE", "k", "0", "200", "WITHSCORES"}},
		{opZrevrange, []string{"k", "0", "200"}, []string{"ZREVRANGE", "k", "0", "200", "WITHSCORES"}},
		{opXrange, []string{"k", "-", "201"}, []string{"XRANGE", "k", "-", "+", "COUNT", "201"}},
		{opXrange, []string{"k", "9-1", "2"}, []string{"XRANGE", "k", "9-1", "+", "COUNT", "2"}},
		{opXrevrange, []string{"k", "+", "2"}, []string{"XREVRANGE", "k", "+", "-", "COUNT", "2"}},
		{opXrevrange, []string{"k", "9-1", "2"}, []string{"XREVRANGE", "k", "9-1", "-", "COUNT", "2"}},
		{opHmget, []string{"k", "", "DEL"}, []string{"HMGET", "k", "", "DEL"}},
	} {
		got, err := wireArgs(tc.op, []byte("self"), tokens(tc.args...)...)
		if err != nil || !reflect.DeepEqual(got, tokens(tc.wire...)) {
			t.Fatalf("%v %v wire = %q, %v, want %q", tc.op, tc.args, got, err, tc.wire)
		}
	}
}

func TestGuardRejectsBeforeWrite(t *testing.T) {
	client, peer := net.Pipe()
	t.Cleanup(func() { peer.Close() })
	s := newSession(context.Background(), client, 25*time.Millisecond)
	t.Cleanup(s.close)
	s.self = []byte("self")
	for _, tc := range []struct {
		op   operation
		args []string
	}{
		{0, nil}, {255, nil},
		{opAuthDefault, []string{""}}, {opAuthNamed, []string{"", "p"}},
		{opSelect, []string{"0"}}, {opSelect, []string{"01"}}, {opSelect, []string{"3", "4"}},
		{opGetuser, []string{"other"}}, {opDryrun, []string{"other", "SET"}},
		{opDryrun, []string{"self", "CONFIG"}}, {opDryrun, []string{"self", "SET", "other"}},
		{opGetrange, []string{"k", "-1", "1"}}, {opGetrange, []string{"k", "1", "0"}},
		{opGetrange, []string{"k", "0", "524289"}}, {opGetrange, []string{"k", "536870912", "536870912"}},
		{opLrange, []string{"k", "0", "201"}}, {opLrange, []string{"k", "-200", "0"}},
		{opLrange, []string{"k", "0", "-1"}}, {opLrange, []string{"k", "-10003", "-10001"}},
		{opZrange, []string{"k", "-2", "-1"}}, {opZrevrange, []string{"k", "4", "3"}},
		{opZrange, []string{"k", "0", "1", "WITHSCORES"}}, {opZrange, []string{"k", "10000", "10002"}},
		{opXrange, []string{"k", "(0-1", "2"}}, {opXrange, []string{"k", "+", "2"}},
		{opXrange, []string{"k", "(01-1", "2"}}, {opXrange, []string{"k", "-", "202"}},
		{opXrevrange, []string{"k", "-", "2"}}, {opXrevrange, []string{"k", "+", "1"}},
		{opScan, []string{"0", "*"}}, {opScan, []string{"0", `bad\x*`}},
		{opScan, []string{"0", `bad\*`}}, {opScan, []string{"0", "a[bc]*"}},
		{opScan, []string{"0", "a**"}}, {opScan, []string{"01"}},
		{opScan, []string{"0", "set", "a*"}}, {opScan, []string{"0", "a*", "b*"}},
		{opHscan, []string{"k", "0", "set"}}, {opSscan, []string{"k", "0", strings.Repeat("p", 129) + "*"}},
		{opHmget, []string{"k"}}, {opHmget, make([]string, 102)},
		{opType, []string{strings.Repeat("k", maxKey+1)}},
	} {
		_, err := s.do(context.Background(), tc.op, tokens(tc.args...)...)
		assertFailure(t, err, "protocol")
	}
	for _, excluded := range strings.Fields("KEYS SUBSCRIBE MONITOR EVAL FCALL FUNCTION SCRIPT MODULE CONFIG DEBUG GETEX GETDEL SORT DEL ACL CLIENT HGETALL SMEMBERS") {
		_, err := s.do(context.Background(), 0, []byte(excluded))
		assertFailure(t, err, "protocol")
	}
	peer.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	var b [1]byte
	n, err := peer.Read(b[:])
	if e, ok := err.(net.Error); n != 0 || !ok || !e.Timeout() {
		t.Fatalf("rejected command touched socket, read %d, %v", n, err)
	}
}
