// Package pg runs read-only PostgreSQL commands: the SQL guard, connection settings that ignore
// every ambient libpq variable, and the result conversion 2.0.1 had through pg-types.
package pg

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

// StartupOptions are sent in the startup packet, after any options a URI might carry.
const StartupOptions = "-c default_transaction_read_only=on -c statement_timeout=30000 -c lock_timeout=3000 -c timezone=UTC -c search_path=pg_catalog,public -c standard_conforming_strings=on"

type endpoint struct {
	host     string
	port     int
	user     string
	password string
	tls      bool
}

var errURI = werr.New("CONFIG_ERROR", "Invalid private PostgreSQL connection URI.")

// parseURI reads a postgres:// URI as WHATWG URL parsing plus decodeURIComponent did in 2.0.1.
// Only host, port, user, password and sslmode are used; other settings are ignored on purpose.
func parseURI(raw string) (endpoint, string, bool, error) {
	s := strings.TrimFunc(raw, func(r rune) bool { return r <= 0x20 })
	s = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(s)
	colon := strings.IndexByte(s, ':')
	if colon < 0 {
		return endpoint{}, "", false, errURI
	}
	scheme := strings.ToLower(s[:colon])
	for i, c := range scheme {
		if !(c >= 'a' && c <= 'z' || i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.')) {
			return endpoint{}, "", false, errURI
		}
	}
	if scheme != "postgres" && scheme != "postgresql" {
		return endpoint{}, "", false, werr.New("CONFIG_ERROR", "Invalid private PostgreSQL URI.")
	}
	rest := s[colon+1:]
	var ep endpoint
	ep.port = 5432
	if strings.HasPrefix(rest, "//") {
		rest = rest[2:]
		end := strings.IndexAny(rest, "/?#")
		authority := rest
		if end >= 0 {
			authority, rest = rest[:end], rest[end:]
		} else {
			rest = ""
		}
		hostport := authority
		if at := strings.LastIndexByte(authority, '@'); at >= 0 {
			userinfo := authority[:at]
			hostport = authority[at+1:]
			user, pass, _ := strings.Cut(userinfo, ":")
			var err error
			if ep.user, err = decodeURIComponent(user); err != nil {
				return endpoint{}, "", false, errURI
			}
			if ep.password, err = decodeURIComponent(pass); err != nil {
				return endpoint{}, "", false, errURI
			}
		}
		host, port := hostport, ""
		if strings.HasPrefix(hostport, "[") {
			close := strings.IndexByte(hostport, ']')
			if close < 0 {
				return endpoint{}, "", false, errURI
			}
			host = hostport[1:close]
			after := hostport[close+1:]
			if after != "" {
				if after[0] != ':' {
					return endpoint{}, "", false, errURI
				}
				port = after[1:]
			}
			if net.ParseIP(host) == nil || !strings.Contains(host, ":") {
				return endpoint{}, "", false, errURI
			}
		} else {
			if i := strings.LastIndexByte(hostport, ':'); i >= 0 {
				host, port = hostport[:i], hostport[i+1:]
			}
			if strings.ContainsAny(host, "\x00 #/:<>?@[\\]^|") {
				return endpoint{}, "", false, errURI
			}
		}
		if port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n > 65535 || strings.TrimLeft(port, "0123456789") != "" {
				return endpoint{}, "", false, errURI
			}
			ep.port = n
			// WHATWG drops a port that is the scheme default; postgres has none, so 0 stays 0.
		}
		ep.host = host
	}
	sslmode, hasMode := "", false
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		query := rest[q+1:]
		if h := strings.IndexByte(query, '#'); h >= 0 {
			query = query[:h]
		}
		for _, pair := range strings.Split(query, "&") {
			if pair == "" {
				continue
			}
			name, value, _ := strings.Cut(pair, "=")
			if formDecode(name) == "sslmode" {
				sslmode, hasMode = formDecode(value), true
				break
			}
		}
	}
	return ep, sslmode, hasMode, nil
}

func decodeURIComponent(s string) (string, error) {
	v, ok := jsv.DecodeURIComponent(s)
	if !ok {
		return "", errURI
	}
	return v, nil
}

// formDecode is application/x-www-form-urlencoded value decoding, as URLSearchParams does it.
func formDecode(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b = append(b, byte(v))
				i += 2
				continue
			}
		}
		b = append(b, s[i])
	}
	return strings.ToValidUTF8(string(b), "�")
}

// endpointFor builds connection details from the target's configuration; the database always comes
// from the target, and TLS is on only through "ssl" or a URI sslmode other than disable.
func endpointFor(conn *config.Connection, env *config.Env) (endpoint, error) {
	if conn.URIEnv != "" {
		uri, err := env.Secret(conn.URIEnv)
		if err != nil {
			return endpoint{}, err
		}
		ep, mode, hasMode, err := parseURI(uri)
		if err != nil {
			return endpoint{}, err
		}
		if hasMode && mode != "" {
			switch mode {
			case "disable", "require", "verify-ca", "verify-full":
			default:
				return endpoint{}, werr.New("CONFIG_ERROR", "Unsupported PostgreSQL URI sslmode; configure ssl explicitly.")
			}
		}
		ep.tls = mode != "" && mode != "disable"
		if conn.SSL != nil {
			ep.tls = *conn.SSL
		}
		return ep, nil
	}
	user, err := env.Secret(conn.UserEnv)
	if err != nil {
		return endpoint{}, err
	}
	pass, err := env.Secret(conn.PasswordEnv)
	if err != nil {
		return endpoint{}, err
	}
	port := conn.Port
	if port == 0 {
		port = 5432
	}
	ep := endpoint{host: conn.Host, port: port, user: user, password: pass}
	if conn.SSL != nil {
		ep.tls = *conn.SSL
	}
	return ep, nil
}

// IsolateEnvironment removes libpq variables (PGHOST, PGSERVICE, PGSSLMODE and the rest) from this
// process, so the driver cannot read them. The service calls it once at start, after keeping a copy
// of its environment for credential lookups.
func IsolateEnvironment() {
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "PG") {
			os.Unsetenv(k)
		}
	}
}

func connect(ctx context.Context, conn *config.Connection, target *config.Target, env *config.Env) (*pgconn.PgConn, error) {
	ep, err := endpointFor(conn, env)
	if err != nil {
		return nil, err
	}
	IsolateEnvironment()
	cfg, err := pgconn.ParseConfig("sslmode=disable connect_timeout=10 target_session_attrs=any sslcertmode=disable")
	if err != nil {
		return nil, err
	}
	host := ep.host
	if host == "" {
		host = "localhost"
	}
	cfg.Host = host
	cfg.Port = uint16(ep.port)
	cfg.User = ep.user
	cfg.Password = ep.password
	cfg.Database = target.Database
	cfg.Fallbacks = nil
	cfg.ValidateConnect = nil
	cfg.ConnectTimeout = 10 * time.Second
	cfg.TLSConfig = nil
	if ep.tls {
		cfg.TLSConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	// client_encoding is pinned like node-postgres did: with a server default such as SJIS the server
	// would decode the text differently from the guard's lexer.
	cfg.RuntimeParams = map[string]string{
		"client_encoding":   "UTF8",
		"application_name":  "db-work",
		"statement_timeout": "30000",
		"lock_timeout":      "3000",
		"options":           StartupOptions,
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pc, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// The guard reads strings as UTF-8 with standard_conforming_strings on. A pooler that drops the
	// startup options could leave either different, so the connection is refused then.
	if pc.ParameterStatus("client_encoding") != "UTF8" || pc.ParameterStatus("standard_conforming_strings") != "on" {
		pc.Close(context.Background())
		return nil, werr.New("CONFIG_ERROR", "The server did not accept the required session settings (UTF8 encoding and standard_conforming_strings).")
	}
	return pc, nil
}
