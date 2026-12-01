package redis

import (
	"context"
	"regexp"
	"slices"
	"strconv"

	"github.com/KingPin-1/db-work/internal/redisuri"
	"strings"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
)

const (
	warnIdentity   = "The account name is unavailable for display."
	warnDefault    = "The default Redis account accepts connections without a password. Use a dedicated account with a password."
	warnNopass     = "This Redis account accepts any password. Use a dedicated account with a password."
	warnPrivileged = "Privileged account detected. Redis ACLs allow a write or administrative command. Use a dedicated read account."
	warnUnknown    = "Redis write permissions could not be determined. Check this account's ACL rules with the database owner."
	warnTouch      = "Reads may update Redis eviction metadata because CLIENT NO-TOUCH is unavailable to this connection."
)

const WarnKeyspace = "The list of database indexes with keys is not available for this account."

var keyspaceLine = regexp.MustCompile(`^db([0-9]+):keys=([0-9]+),expires=([0-9]+)(?:,[a-z_]+=[0-9]+)*$`)

var identityPattern = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,128}$`)

func (s *session) doctor(ctx context.Context, db string) (*result.Result, error) {
	who, denied, err := s.optional(ctx, opWhoami)
	if err != nil {
		return nil, err
	}
	var evidence aclEvidence
	var identity any
	var warnings []string
	if !denied {
		if !who.is('$') || len(who.data) == 0 || len(who.data) > 512 {
			return nil, failure("protocol")
		}
		s.self = who.data
		if identityPattern.Match(s.self) {
			identity = string(s.self)
		} else {
			warnings = append(warnings, warnIdentity)
		}
		evidence, err = s.checkACL(ctx)
		if err != nil {
			return nil, err
		}
	}
	if evidence.nopass == true {
		if string(s.self) == "default" {
			warnings = append(warnings, warnDefault)
		} else {
			warnings = append(warnings, warnNopass)
		}
	}
	assessment := "unknown"
	switch {
	case evidence.privileged:
		assessment = "write_or_admin"
		warnings = append(warnings, warnPrivileged)
	case evidence.limited:
		assessment = "limited_rules"
	default:
		warnings = append(warnings, warnUnknown)
	}
	if !s.info.NoTouch {
		warnings = append(warnings, warnTouch)
	}
	keyspace, denied, err := s.optional(ctx, opInfoKeyspace)
	if err != nil {
		return nil, err
	}
	var databases any
	switch {
	case denied:
		warnings = append(warnings, WarnKeyspace)
	case !keyspace.is('$'):
		return nil, failure("protocol")
	default:
		databases = parseKeyspace(string(keyspace.data))
	}
	row := jsv.Obj("product", nullableText(s.info.Product), "version", nullableText(s.info.Version),
		"mode", nullableText(s.info.mode), "database", db, "identity", identity,
		"acl_assessment", assessment, "nopass", evidence.nopass, "no_touch", s.info.NoTouch, "databases", databases)
	return &result.Result{Rows: []any{row}, Warnings: warnings}, nil
}

func parseKeyspace(info string) []any {
	counts := make(map[int32]int64)
	for line := range strings.SplitSeq(info, "\n") {
		fields := keyspaceLine.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if fields == nil {
			continue
		}
		index, valid := redisuri.DBIndex(fields[1])
		keys, keyErr := strconv.ParseInt(fields[2], 10, 64)
		expires, expireErr := strconv.ParseInt(fields[3], 10, 64)
		if valid && keyErr == nil && expireErr == nil && keys > 0 && expires <= keys {
			counts[index] = keys
		}
	}
	indexes := make([]int32, 0, len(counts))
	for index := range counts {
		indexes = append(indexes, index)
	}
	slices.Sort(indexes)
	databases := make([]any, 0, len(indexes))
	for _, index := range indexes {
		databases = append(databases, jsv.Obj("index", strconv.FormatInt(int64(index), 10), "keys", counts[index]))
	}
	return databases
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

type aclEvidence struct {
	nopass              any
	privileged, limited bool
}

func (s *session) checkACL(ctx context.Context) (aclEvidence, error) {
	r, denied, err := s.optional(ctx, opGetuser, s.self)
	if err != nil {
		return aclEvidence{}, err
	}
	var evidence aclEvidence
	if !denied {
		evidence, err = readACL(r)
		if err != nil {
			return aclEvidence{}, err
		}
	}
	if s.info.Product != "Valkey" && s.info.major != 0 && s.info.major < 7 {
		return evidence, nil
	}
	for _, probe := range tokens("SET", "DEL", "FLUSHDB") {
		r, denied, err := s.optional(ctx, opDryrun, s.self, probe)
		if err != nil {
			return aclEvidence{}, err
		}
		if denied || r.is('$') {
			continue
		}
		if !r.ok() {
			return aclEvidence{}, failure("protocol")
		}
		evidence.privileged = true
	}
	return evidence, nil
}

func readACL(r reply) (aclEvidence, error) {
	var e aclEvidence
	if r.null && (r.kind == '*' || r.kind == '$') {
		return e, nil
	}
	fields, ok := aclFields(r)
	if !ok || len(r.items) == 0 {
		return e, failure("protocol")
	}
	allCommands := false
	if flags, ok := fields["flags"]; ok {
		if !flags.is('*') || !allBulks(flags.items) {
			return e, failure("protocol")
		}
		nopass := false
		for _, flag := range flags.items {
			switch string(flag.data) {
			case "nopass":
				nopass = true
			case "allcommands":
				allCommands = true
			}
		}
		e.nopass = nopass
	}
	if root, ok := fields["commands"]; ok {
		if !root.is('$') {
			return e, failure("protocol")
		}
		e.privileged, e.limited = inspectRules(root.data, allCommands)
	} else {
		e.privileged = allCommands
	}
	if selectors, ok := fields["selectors"]; ok {
		if !selectors.is('*') {
			return e, failure("protocol")
		}
		for _, selector := range selectors.items {
			rules, ok := aclFields(selector)
			cmd := rules["commands"]
			if !ok || !cmd.is('$') {
				e.limited = false
				continue
			}
			positive, narrow := inspectRules(cmd.data, false)
			e.privileged = e.privileged || positive
			e.limited = e.limited && narrow
		}
	}
	return e, nil
}

func aclFields(r reply) (map[string]reply, bool) {
	if !r.is('*') || len(r.items)%2 != 0 {
		return nil, false
	}
	fields := make(map[string]reply)
	for i := 0; i < len(r.items); i += 2 {
		name := r.items[i]
		if !name.is('$') {
			return nil, false
		}
		switch string(name.data) {
		case "flags", "commands", "selectors":
			key := string(name.data)
			if _, duplicate := fields[key]; duplicate {
				return nil, false
			}
			fields[key] = r.items[i+1]
		}
	}
	return fields, true
}

var aclToken = regexp.MustCompile(`^[+-]@?[a-z0-9_.:-]+(?:\|[a-z0-9_.:-]+)*$`)
var dangerousRules = setOfRules("+@all +@write +@admin +@dangerous +@keyspace +@scripting " +
	"+set +del +unlink +flushdb +flushall +config +eval +evalsha +fcall +function +script +module +debug " +
	"+shutdown +rename +renamenx +restore +move +copy +swapdb +expire +persist +migrate " +
	"+append +decr +decrby +getdel +getex +getset +incr +incrby +incrbyfloat +mset +msetnx +psetex +setbit +setex +setnx +setrange " +
	"+hdel +hincrby +hincrbyfloat +hmset +hset +hsetnx +hexpire +hpexpire +hexpireat +hpexpireat +hpersist " +
	"+blmove +blpop +brpop +brpoplpush +lmove +linsert +lpop +lpush +lpushx +lrem +lset +ltrim +rpop +rpoplpush +rpush +rpushx " +
	"+sadd +sdiffstore +sinterstore +smove +spop +srem +sunionstore +zadd +zdiffstore +zincrby +zinterstore " +
	"+bzpopmax +bzpopmin +zpopmax +zpopmin +zrangestore +zrem +zremrangebylex +zremrangebyrank +zremrangebyscore +zunionstore " +
	"+xack +xadd +xautoclaim +xclaim +xdel +xgroup +xsetid +xtrim +lmpop +blmpop +zmpop +bzmpop " +
	"+bitfield +bitop +geoadd +geosearchstore +pfadd +pfmerge +pexpire +expireat +pexpireat +sort " +
	"+acl +client +cluster +replicaof +slaveof +failover +save +bgsave +bgrewriteaof +monitor")
var narrowRules = setOfRules("+@read +auth +info +select +client|no-touch +acl|whoami +acl|getuser +acl|dryrun " +
	"+dbsize +type +pttl +strlen +hlen +llen +scard +zcard +xlen +scan +hscan +sscan " +
	"+getrange +lrange +zrange +zrevrange +xrange +xrevrange +hmget")

func setOfRules(text string) map[string]bool {
	rules := make(map[string]bool)
	for token := range strings.SplitSeq(text, " ") {
		rules[token] = true
	}
	return rules
}

func inspectRules(data []byte, allCommands bool) (privileged, limited bool) {
	if len(data) > 4096 {
		return false, false
	}
	tokens := strings.Split(string(data), " ")
	limited = tokens[0] == "-@all"
	laterDenials := make(map[string]bool)
	laterCategoryDenial := false
	for i := len(tokens) - 1; i >= 0; i-- {
		token := tokens[i]
		if !aclToken.MatchString(token) {
			return false, false
		}
		if token[0] == '-' {
			command, _, _ := strings.Cut(token[1:], "|")
			laterDenials[command] = true
			laterCategoryDenial = laterCategoryDenial || strings.HasPrefix(command, "@")
		} else if dangerousRules[token] && !laterCategoryDenial && !laterDenials[token[1:]] {
			// Category membership can vary by server version and installed modules.
			privileged = privileged || token[1] != '@' || len(laterDenials) == 0
		}
		if i > 0 && !narrowRules[token] {
			limited = false
		}
	}
	return privileged || allCommands && len(laterDenials) == 0, limited
}
