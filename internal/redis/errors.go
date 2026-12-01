package redis

import "strings"

type Failure struct{ Code, Reason, Found string }

func (e *Failure) Error() string {
	switch e.Reason {
	case "uri":
		return "Invalid private Redis connection URI."
	case "tls":
		return "Cannot verify or establish Redis TLS. Check the host and trusted certificates."
	case "access":
		return "Access denied. Verify private credentials and the selected database permissions."
	case "select_access":
		return "This Redis account needs +select to read other database indexes."
	case "connect":
		return "Cannot reach database. Verify network access and private connection configuration."
	case "timeout":
		return "Connection or query deadline exceeded. Check connectivity or narrow the query."
	case "cancelled":
		return "Redis operation was cancelled."
	case "database":
		return "The configured Redis database index is unavailable."
	case "version":
		const supported = "db-work supports Redis 6.0 or newer and Valkey 7.2 or newer."
		if e.Found != "" {
			return "This Redis server version is not supported. Found " + e.Found + "; " + supported
		}
		return "This Redis server version is not supported. " + supported
	case "topology":
		return "Only a standalone Redis endpoint is supported."
	case "acl":
		return "This server must support Redis ACL identities."
	case "feature":
		return "This Redis feature is not supported."
	case "missing":
		return "Redis key was not found in the selected database."
	case "protocol":
		return "Redis returned an invalid reply."
	case "limit":
		return "Redis reply exceeds a read limit. Request fewer elements, a shorter range or a narrower prefix."
	default:
		return "Database operation failed. Check access, query syntax and supported server features. Raw errors are intentionally suppressed."
	}
}

func failure(reason string) *Failure {
	code := "DATABASE_ERROR"
	switch reason {
	case "uri", "tls":
		code = "CONNECTION_CONFIG"
	case "access", "select_access":
		code = "ACCESS_DENIED"
	case "connect", "cancelled":
		code = "CONNECTION_FAILED"
	case "timeout":
		code = "TIMEOUT"
	case "database":
		code = "DATABASE_UNAVAILABLE"
	case "version", "topology", "acl", "feature":
		code = "SERVER_COMPATIBILITY"
	case "missing":
		code = "OBJECT_NOT_FOUND"
	}
	return &Failure{Code: code, Reason: reason}
}

type errorReply struct {
	failure     *Failure
	optionalACL bool
}

func classifyReply(op operation, line []byte) errorReply {
	code, tail, _ := strings.Cut(string(line), " ")
	switch code {
	case "MOVED", "ASK", "CLUSTERDOWN":
		return errorReply{failure: failure("topology")}
	case "NOAUTH", "WRONGPASS", "DENIED":
		return errorReply{failure: failure("access")}
	case "NOPERM":
		if op == opSelect {
			return errorReply{failure: failure("select_access")}
		}
		return errorReply{failure: failure("access"), optionalACL: true}
	case "WRONGTYPE":
		return errorReply{failure: failure("wrongtype")}
	case "ERR":
		switch {
		case op == opSelect && strings.EqualFold(tail, "SELECT is not allowed in cluster mode"):
			return errorReply{failure: failure("topology")}
		case op == opSelect && strings.EqualFold(tail, "DB index is out of range"):
			return errorReply{failure: failure("database")}
		case op == opAuthDefault || op == opAuthNamed:
			switch {
			case strings.HasPrefix(tail, "wrong number of arguments for 'auth' command"):
				return errorReply{failure: failure("acl")}
			case tail == "invalid password",
				strings.HasPrefix(tail, "AUTH <password> called without any password configured"),
				strings.HasPrefix(tail, "Client sent AUTH, but no password is set"),
				strings.HasPrefix(tail, "AUTH called without any password configured"):
				return errorReply{failure: failure("access")}
			}
		}
		if strings.HasPrefix(tail, "unknown command ") || strings.HasPrefix(tail, "unknown subcommand ") ||
			strings.HasPrefix(tail, "Unknown subcommand or wrong number of arguments for ") {
			return errorReply{failure: failure("feature"), optionalACL: true}
		}
	}
	return errorReply{failure: failure("server")}
}
