package redis

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/KingPin-1/db-work/internal/redisuri"
)

const (
	maxKey           = 1 << 20
	maxPrefix        = 128
	maxFields        = 100
	maxScanItems     = 4096
	defaultPage      = 20
	maxPage          = 200
	defaultLength    = 65536
	maxLength        = 524288
	maxOffset        = 536870911
	maxIndex         = 10000
	continuationHint = "Keep the request and replace position with meta.next_position."
)

type operation uint8

const (
	opAuthDefault operation = iota + 1
	opAuthNamed
	opInfoServer
	opInfoKeyspace
	opWhoami
	opSelect
	opNoTouch
	opGetuser
	opDryrun
	opDBSize
	opType
	opPTTL
	opStrlen
	opHlen
	opLlen
	opScard
	opZcard
	opXlen
	opScan
	opHscan
	opSscan
	opGetrange
	opLrange
	opZrange
	opZrevrange
	opXrange
	opXrevrange
	opHmget
)

var keyCommands = map[operation]string{
	opType: "TYPE", opPTTL: "PTTL", opStrlen: "STRLEN", opHlen: "HLEN",
	opLlen: "LLEN", opScard: "SCARD", opZcard: "ZCARD", opXlen: "XLEN",
}

func wireArgs(op operation, self []byte, args ...[]byte) ([][]byte, error) {
	bad := failure("protocol")
	switch op {
	case opAuthDefault:
		if len(args) == 1 && len(args[0]) > 0 && len(args[0]) <= 8192 {
			return withArgs("AUTH", args), nil
		}
	case opAuthNamed:
		if len(args) == 2 && len(args[0]) > 0 && len(args[0]) <= 512 && len(args[1]) > 0 && len(args[1]) <= 8192 {
			return withArgs("AUTH", args), nil
		}
	case opInfoServer, opInfoKeyspace, opWhoami, opNoTouch, opDBSize:
		if len(args) == 0 {
			switch op {
			case opInfoServer:
				return tokens("INFO", "SERVER"), nil
			case opInfoKeyspace:
				return tokens("INFO", "KEYSPACE"), nil
			case opWhoami:
				return tokens("ACL", "WHOAMI"), nil
			case opNoTouch:
				return tokens("CLIENT", "NO-TOUCH", "ON"), nil
			case opDBSize:
				return tokens("DBSIZE"), nil
			}
		}
	case opSelect:
		if len(args) == 1 {
			if n, ok := redisuri.DBIndex(string(args[0])); ok && n != 0 {
				return withArgs("SELECT", args), nil
			}
		}
	case opGetuser:
		if len(args) == 1 && matchesSelf(self, args[0]) {
			return append(tokens("ACL", "GETUSER"), self), nil
		}
	case opDryrun:
		if len(args) == 2 && matchesSelf(self, args[0]) {
			head := append(tokens("ACL", "DRYRUN"), self)
			switch string(args[1]) {
			case "SET":
				return append(head, tokens("SET", "__db_work_acl_probe__", "0")...), nil
			case "DEL":
				return append(head, tokens("DEL", "__db_work_acl_probe__")...), nil
			case "FLUSHDB":
				return append(head, []byte("FLUSHDB")), nil
			}
		}
	case opScan, opHscan, opSscan:
		return scanArgs(op, args)
	case opGetrange, opLrange, opZrange, opZrevrange:
		return rangeArgs(op, args)
	case opXrange, opXrevrange:
		if len(args) == 3 && len(args[0]) <= maxKey {
			n, valid := unsigned(string(args[2]))
			bound, terminal, verb, other := string(args[1]), "-", "XRANGE", "+"
			if op == opXrevrange {
				terminal, verb, other = "+", "XREVRANGE", "-"
			}
			if valid && n >= 2 && n <= maxPage+1 && validBound(bound, terminal) {
				return [][]byte{[]byte(verb), args[0], args[1], []byte(other), []byte("COUNT"), args[2]}, nil
			}
		}
	case opHmget:
		if len(args) >= 2 && len(args) <= 1+maxFields && len(args[0]) <= maxKey {
			total := len(args[0])
			for _, field := range args[1:] {
				if len(field) > maxRequestBytes-total {
					return nil, bad
				}
				total += len(field)
			}
			return withArgs("HMGET", args), nil
		}
	default:
		if verb, ok := keyCommands[op]; ok && len(args) == 1 && len(args[0]) <= maxKey {
			return withArgs(verb, args), nil
		}
	}
	return nil, bad
}

func matchesSelf(self, arg []byte) bool {
	return len(self) != 0 && len(self) <= 512 && bytes.Equal(self, arg)
}

func tokens(s ...string) [][]byte {
	out := make([][]byte, len(s))
	for i, v := range s {
		out[i] = []byte(v)
	}
	return out
}

func withArgs(verb string, args [][]byte) [][]byte {
	return append(tokens(verb), args...)
}

func scanArgs(op operation, args [][]byte) ([][]byte, error) {
	bad := failure("protocol")
	verb := "SCAN"
	start, maxArgs := 0, 3
	if op != opScan {
		verb = "HSCAN"
		if op == opSscan {
			verb = "SSCAN"
		}
		start = 1
	}
	if len(args) <= start || len(args) > maxArgs || (start != 0 && len(args[0]) > maxKey) {
		return nil, bad
	}
	if _, ok := unsigned(string(args[start])); !ok {
		return nil, bad
	}
	out := withArgs(verb, args[:start+1])
	var typ []byte
	for _, a := range args[start+1:] {
		switch {
		case validMatch(a) && typ == nil && len(out) == start+2:
			out = append(out, []byte("MATCH"), a)
		case op == opScan && typ == nil && knownType(string(a)):
			typ = a
		default:
			return nil, bad
		}
	}
	out = append(out, tokens("COUNT", "100")...)
	if typ != nil {
		out = append(out, []byte("TYPE"), typ)
	}
	return out, nil
}

func rangeArgs(op operation, args [][]byte) ([][]byte, error) {
	bad := failure("protocol")
	if len(args) != 3 || len(args[0]) > maxKey {
		return nil, bad
	}
	start, okStart := indexNumber(string(args[1]))
	end, okEnd := indexNumber(string(args[2]))
	if !okStart || !okEnd || end < start {
		return nil, bad
	}
	verb := ""
	switch op {
	case opGetrange:
		if start < 0 || start > maxOffset || end > maxOffset+1 || end-start > maxLength {
			return nil, bad
		}
		verb = "GETRANGE"
	case opLrange, opZrange, opZrevrange:
		if start < 0 && op == opLrange {
			if start < -(maxIndex+2) || end > -1 || end < -(maxIndex+1) {
				return nil, bad
			}
		} else if start < 0 || start > maxIndex || end > maxIndex+1 {
			return nil, bad
		}
		if end-start > maxPage {
			return nil, bad
		}
		verb = "LRANGE"
		if op == opZrange {
			verb = "ZRANGE"
		} else if op == opZrevrange {
			verb = "ZREVRANGE"
		}
	}
	out := withArgs(verb, args)
	if op == opZrange || op == opZrevrange {
		out = append(out, []byte("WITHSCORES"))
	}
	return out, nil
}

func indexNumber(s string) (int64, bool) {
	digits := strings.TrimPrefix(s, "-")
	n, ok := unsigned(digits)
	if !ok || n > maxOffset+1 || (n == 0 && s != digits) {
		return 0, false
	}
	if s != digits {
		return -int64(n), true
	}
	return int64(n), true
}

func unsigned(s string) (uint64, bool) {
	if len(s) == 0 || len(s) > 20 || (s[0] == '0' && len(s) > 1) {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

type streamID struct{ ms, seq uint64 }

func parseID(s string) (streamID, bool) {
	ms, seq, _ := strings.Cut(s, "-")
	m, okM := unsigned(ms)
	n, okN := unsigned(seq)
	return streamID{m, n}, okM && okN
}

func (a streamID) before(b streamID) bool {
	return a.ms < b.ms || a.ms == b.ms && a.seq < b.seq
}

func validBound(s, terminal string) bool {
	if s == terminal {
		return true
	}
	_, valid := parseID(s)
	return valid
}

func globMeta(b byte) bool {
	return strings.ContainsRune("\\*?[]", rune(b))
}

func escapePrefix(prefix []byte) []byte {
	if len(prefix) == 0 {
		return nil
	}
	pattern := make([]byte, 0, 2*len(prefix)+1)
	for _, b := range prefix {
		if globMeta(b) {
			pattern = append(pattern, '\\')
		}
		pattern = append(pattern, b)
	}
	return append(pattern, '*')
}

func validMatch(pattern []byte) bool {
	if len(pattern) < 2 || len(pattern) > 2*maxPrefix+1 || pattern[len(pattern)-1] != '*' {
		return false
	}
	prefix := pattern[:len(pattern)-1]
	length := 0
	for i := 0; i < len(prefix); i++ {
		length++
		if prefix[i] == '\\' {
			i++
			if i == len(prefix) || !globMeta(prefix[i]) {
				return false
			}
		} else if globMeta(prefix[i]) {
			return false
		}
	}
	return length <= maxPrefix
}
