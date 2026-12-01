package redis

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func aclFrame(rules string, flags []string, selectors ...string) string {
	fields := []string{
		respBulk("flags"), respStrings(flags...),
		respBulk("passwords"), respStrings("secret-hash-sentinel"),
		respBulk("commands"), respBulk(rules),
		respBulk("keys"), respBulk("secret-pattern-sentinel"),
		respBulk("channels"), respBulk("rediss://secret-uri-sentinel"),
	}
	if selectors != nil {
		fields = append(fields, respBulk("selectors"), respArray(selectors...))
	}
	return respArray(fields...)
}

func selector(rules string) string {
	return respArray(respBulk("commands"), respBulk(rules), respBulk("keys"), respBulk("secret-selectors"), respBulk("channels"), respBulk(""))
}

func aclProbes(self, a, b, c string) []peerStep {
	return []peerStep{
		step(a, "ACL", "DRYRUN", self, "SET", "__db_work_acl_probe__", "0"),
		step(b, "ACL", "DRYRUN", self, "DEL", "__db_work_acl_probe__"),
		step(c, "ACL", "DRYRUN", self, "FLUSHDB"),
	}
}

func TestRedisDoctorACL(t *testing.T) {
	bulkDenied := respBulk("fixture simulation failed secret-hash-sentinel")
	const denied = "-NOPERM protected secret-hash-sentinel\r\n"
	const absent = "-ERR Unknown subcommand or wrong number of arguments for 'DRYRUN'.\r\n"
	const ok = "+OK\r\n"
	common := serverInfo{Product: "Redis", Version: "7.2.5", mode: "standalone", major: 7, NoTouch: true}
	for _, tc := range []struct {
		name, self, acl string
		info            serverInfo
		probes          []peerStep
		want            string
		warnings        []string
	}{
		{"Redis 6.2 default nopass", "default", aclFrame("+@all", []string{"on", "nopass", "allcommands"}),
			serverInfo{Product: "Redis", Version: "6.2.14", mode: "standalone", major: 6}, nil,
			`[{"product":"Redis","version":"6.2.14","mode":"standalone","database":"3","identity":"default","acl_assessment":"write_or_admin","nopass":true,"no_touch":false,"databases":[{"index":"3","keys":12}]}]`,
			[]string{warnDefault, warnPrivileged, warnTouch}},
		{"Redis 7 visible limited", "reader", aclFrame("-@all +@read +acl|getuser +acl|whoami +client|no-touch", []string{"on"}),
			common, aclProbes("reader", denied, absent, bulkDenied),
			`[{"product":"Redis","version":"7.2.5","mode":"standalone","database":"3","identity":"reader","acl_assessment":"limited_rules","nopass":false,"no_touch":true,"databases":[{"index":"3","keys":12}]}]`,
			nil},
		{"visible selector grant", "read", aclFrame("-@all +scan", []string{"on"}, selector("-@all +getrange"), selector("-@all +hset")),
			common, aclProbes("read", denied, denied, bulkDenied),
			`[{"product":"Redis","version":"7.2.5","mode":"standalone","database":"3","identity":"read","acl_assessment":"write_or_admin","nopass":false,"no_touch":true,"databases":[{"index":"3","keys":12}]}]`,
			[]string{warnPrivileged}},
		{"blocked key probe but FLUSHDB allowed", "alias", denied,
			common, aclProbes("alias", bulkDenied, bulkDenied, ok),
			`[{"product":"Redis","version":"7.2.5","mode":"standalone","database":"3","identity":"alias","acl_assessment":"write_or_admin","nopass":null,"no_touch":true,"databases":[{"index":"3","keys":12}]}]`,
			[]string{warnPrivileged}},
		{"Valkey with hidden identity", "bad\x00name", aclFrame("-@all +set -set", []string{"nopass"}, respStrings("unfamiliar"), selector("-@all +@read")),
			serverInfo{Product: "Valkey", Version: "8.1.0", mode: "standalone", major: 8}, aclProbes("bad\x00name", denied, denied, bulkDenied),
			`[{"product":"Valkey","version":"8.1.0","mode":"standalone","database":"3","identity":null,"acl_assessment":"unknown","nopass":true,"no_touch":false,"databases":[{"index":"3","keys":12}]}]`,
			[]string{warnIdentity, warnNopass, warnUnknown, warnTouch}},
		{"changed user", "changed", "$-1\r\n",
			common, aclProbes("changed", bulkDenied, denied, bulkDenied),
			`[{"product":"Redis","version":"7.2.5","mode":"standalone","database":"3","identity":"changed","acl_assessment":"unknown","nopass":null,"no_touch":true,"databases":[{"index":"3","keys":12}]}]`,
			[]string{warnUnknown}},
		{"unknown version can still probe", "user", "*-1\r\n",
			serverInfo{}, aclProbes("user", ok, "-ERR denied fixture\r\n", absent),
			`[{"product":null,"version":null,"mode":null,"database":"3","identity":"user","acl_assessment":"write_or_admin","nopass":null,"no_touch":false,"databases":[{"index":"3","keys":12}]}]`,
			[]string{warnPrivileged, warnTouch}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []peerStep{step(respBulk(tc.self), "ACL", "WHOAMI"), step(tc.acl, "ACL", "GETUSER", tc.self)}
			steps = append(steps, tc.probes...)
			steps = append(steps, step(respBulk("# Keyspace\r\ndb3:keys=12,expires=0,avg_ttl=0\r\n"), "INFO", "KEYSPACE"))
			s := pipeScript(t, steps...)
			s.info = tc.info
			r, err := s.doctor(context.Background(), "3")
			if err != nil || rowsJSON(r) != tc.want || !reflect.DeepEqual(r.Warnings, tc.warnings) {
				t.Fatalf("doctor = %v, %v", r, err)
			}
			if strings.Contains(rowsJSON(r)+strings.Join(r.Warnings, ""), "sentinel") {
				t.Fatal("raw ACL data was retained")
			}
		})
	}
	s := pipeScript(t, step(denied, "ACL", "WHOAMI"), step(denied, "INFO", "KEYSPACE"))
	r, err := s.doctor(context.Background(), "0")
	if err != nil || rowsJSON(r) != `[{"product":null,"version":null,"mode":null,"database":"0","identity":null,"acl_assessment":"unknown","nopass":null,"no_touch":false,"databases":null}]` ||
		!reflect.DeepEqual(r.Warnings, []string{warnUnknown, warnTouch, WarnKeyspace}) {
		t.Fatalf("WHOAMI denied = %v, %v", r, err)
	}
}

func TestRedisACLRuleEvidence(t *testing.T) {
	for _, tc := range []struct {
		rules              string
		flag, priv, narrow bool
	}{
		{"-@all", false, false, true},
		{"-@all +hscan +acl|whoami +@read", false, false, true},
		{"-@all +acl|getuser +acl|dryrun", false, false, true},
		{"-@all +@string", false, false, false},
		{"-@all +vendor.read", false, false, false},
		{"-@all +@all -@write", false, false, false},
		{"-@all +@write -del +rename", false, true, false},
		{"-@all +set -getrange", false, true, false},
		{"-@all +set -set", false, false, false},
		{"-@all +set -@write", false, false, false},
		{"-@all +config -config|set", false, false, false},
		{"-@all +set -@vendor", false, false, false},
		{"-@all +@read +@hash +@bitmap +@geo -hmset +set -hset -hincrbyfloat -setbit -georadius -georadiusbymember -hincrby -geoadd +acl|whoami +acl|getuser -bitop -hsetnx -bitfield -hdel", false, true, false},
		{"-@all +@scripting", false, true, false},
		{"-@all +@keyspace", false, true, false},
		{"-@all +@dangerous", false, true, false},
		{"-@all +@admin", false, true, false},
		{"-@all +persist", false, true, false},
		{"-@all +SET", false, false, false},
		{"-@all  +set", false, false, false},
		{"-@all +set\n", false, false, false},
		{"+getrange", true, true, false},
		{"+getrange -set", true, false, false},
		{strings.Repeat("+getrange ", 450) + "+set", true, false, false},
	} {
		priv, narrow := inspectRules([]byte(tc.rules), tc.flag)
		if priv != tc.priv || narrow != tc.narrow {
			t.Fatalf("rules %q = %v, %v", tc.rules, priv, narrow)
		}
	}
}

func TestRedisDoctorMalformedAndRequiredFailures(t *testing.T) {
	for _, tc := range []struct{ who, acl, reason string }{
		{"+reader\r\n", "", "protocol"}, {respBulk(""), "", "protocol"},
		{respBulk(strings.Repeat("s", 513)), "", "protocol"},
		{"-NOAUTH synthetic\r\n", "", "access"},
		{respBulk("reader"), "-WRONGPASS synthetic\r\n", "access"},
		{respBulk("reader"), respArray(respBulk("flags")), "protocol"},
		{respBulk("reader"), respArray(respBulk("flags"), respBulk("nopass")), "protocol"},
		{respBulk("reader"), respArray(respBulk("selectors"), respBulk("bad")), "protocol"},
		{respBulk("reader"), "$2097153\r\n", "limit"},
	} {
		steps := []peerStep{step(tc.who, "ACL", "WHOAMI")}
		if tc.acl != "" {
			steps = append(steps, step(tc.acl, "ACL", "GETUSER", "reader"))
		}
		s := pipeScript(t, steps...)
		_, err := s.doctor(context.Background(), "0")
		assertFailure(t, err, tc.reason)
	}
	for _, tc := range []struct{ frame, reason string }{
		{"-NOAUTH synthetic\r\n", "access"}, {":1\r\n", "protocol"}, {"$-1\r\n", "protocol"},
		{"-MOVED 1 synthetic\r\n", "topology"},
	} {
		s := pipeScript(t, step(respBulk("reader"), "ACL", "WHOAMI"), step("*-1\r\n", "ACL", "GETUSER", "reader"),
			step(tc.frame, "ACL", "DRYRUN", "reader", "SET", "__db_work_acl_probe__", "0"))
		_, err := s.doctor(context.Background(), "0")
		assertFailure(t, err, tc.reason)
	}
}
