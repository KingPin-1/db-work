package redisuri

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

type Endpoint struct {
	Host, Port, Username, Password string
	TLS, HasAuth                   bool
	PathDB                         string // Canonical decimal, empty if omitted.
}

var invalidURI = errors.New("Invalid private Redis connection URI.")

const IndexMessage = "Redis database index must be a decimal string from 0 to 2147483647 without leading zeroes."

func (ep Endpoint) IndexConflict(configured string) string {
	if _, ok := DBIndex(configured); !ok || ep.PathDB == "" || ep.PathDB == configured {
		return ""
	}
	return fmt.Sprintf("Redis target database index %s differs from private URI index %s.", configured, ep.PathDB)
}

func (ep Endpoint) Database(configured string) (string, error) {
	if configured != "" {
		if _, ok := DBIndex(configured); !ok {
			return "", errors.New(IndexMessage)
		}
		if ep.PathDB != "" && ep.PathDB != configured {
			return "", errors.New("Redis target database differs from the database index in its private URI.")
		}
		return configured, nil
	}
	if ep.PathDB != "" {
		return ep.PathDB, nil
	}
	return "0", nil
}

func DBIndex(s string) (int32, bool) {
	if len(s) == 0 || len(s) > 10 || (len(s) > 1 && s[0] == '0') || !digits(s) {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 31)
	if err != nil {
		return 0, false
	}
	return int32(n), true
}

func Parse(raw string) (Endpoint, error) {
	var ep Endpoint
	if len(raw) > 16<<10 || strings.ContainsAny(raw, "?#\\;") {
		return Endpoint{}, invalidURI
	}
	for i := range len(raw) {
		if raw[i] <= ' ' || raw[i] == 127 {
			return Endpoint{}, invalidURI
		}
	}
	scheme, rest, _ := strings.Cut(raw, "://")
	switch scheme {
	case "redis":
	case "rediss":
		ep.TLS = true
	default:
		return Endpoint{}, invalidURI
	}
	authority, path, _ := strings.Cut(rest, "/")
	if path != "" {
		if _, ok := DBIndex(path); !ok {
			return Endpoint{}, invalidURI
		}
		ep.PathDB = path
	}
	if userinfo, host, ok := strings.Cut(authority, "@"); ok {
		user, password, hasPassword := strings.Cut(userinfo, ":")
		var valid bool
		ep.Username, valid = credential(user, 512)
		if !valid || (!hasPassword && ep.Username == "") {
			return Endpoint{}, invalidURI
		}
		if hasPassword {
			ep.Password, valid = credential(password, 8192)
			if !valid || ep.Password == "" {
				return Endpoint{}, invalidURI
			}
			ep.HasAuth = true
		}
		authority = host
	}
	host, port, ok := parseAuthority(authority)
	if !ok {
		return Endpoint{}, invalidURI
	}
	ep.Host, ep.Port = host, port
	return ep, nil
}

func parseAuthority(authority string) (string, string, bool) {
	var host, port string
	var explicitPort bool
	if strings.HasPrefix(authority, "[") {
		ip, tail, ok := strings.Cut(authority[1:], "]")
		addr, err := netip.ParseAddr(ip)
		if !ok || err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", "", false
		}
		host = ip
		if tail != "" {
			if tail[0] != ':' {
				return "", "", false
			}
			port, explicitPort = tail[1:], true
		}
	} else {
		host, port, explicitPort = strings.Cut(authority, ":")
		ip, err := netip.ParseAddr(host)
		if (err != nil || !ip.Is4()) && !dnsName(host) {
			return "", "", false
		}
	}
	if !explicitPort {
		port = "6379"
	} else {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || !digits(port) {
			return "", "", false
		}
	}
	return host, port, true
}

func dnsName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	if strings.Contains(host, ".") && digits(strings.ReplaceAll(host, ".", "")) {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			if !alnum(label[i]) && label[i] != '-' {
				return false
			}
		}
	}
	return true
}

func credential(s string, max int) (string, bool) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '%':
			if len(s)-i < 3 {
				return "", false
			}
			i += 2
		case alnum(c), strings.ContainsRune("-._~+", rune(c)):
		default:
			return "", false
		}
	}
	decoded, err := url.PathUnescape(s)
	return decoded, err == nil && len(decoded) <= max
}

func digits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func alnum(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}
