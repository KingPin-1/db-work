package engine

import (
	"context"
	"crypto/x509"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"

	"github.com/KingPin-1/db-work/internal/jsv"
	dbmongo "github.com/KingPin-1/db-work/internal/mongo"
	"github.com/KingPin-1/db-work/internal/netx"
	"github.com/KingPin-1/db-work/internal/redis"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

var (
	driverCodePattern = regexp.MustCompile(`^(?:\d{1,8}|[0-9A-Z]{5})$`)
	codeNamePattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,63}$`)
)

const (
	msgAccess     = "Access denied. Verify private credentials and the selected database permissions."
	msgTimeout    = "Connection or query deadline exceeded. Check connectivity or narrow the query."
	msgConnection = "Cannot reach database. Verify network access and private connection configuration."
	msgDatabase   = "Database operation failed. Check access, query syntax and supported server features. Raw errors are intentionally suppressed."
)

// JSError stands for a JavaScript exception (SyntaxError, TypeError) that 2.0.1 reported as a generic
// DATABASE_ERROR; only the class names Error and DatabaseError were shown.
type JSError struct{ Name string }

func (e *JSError) Error() string { return e.Name }

// classified is a driver failure reduced to 2.0.1's safe fields.
type classified struct {
	code, message, driverCode, codeName, class string
}

// SafeError converts any failure to the envelope's error object without connection or query text.
// withDetail allows error.detail for errors in the caller's own query (never for remote viewers).
func SafeError(err error, withDetail bool) *jsv.Object {
	c := classify(err)
	o := jsv.Obj("code", c.code, "message", c.message)
	if driverCodePattern.MatchString(c.driverCode) {
		o.Set("driver_code", c.driverCode)
	}
	if codeNamePattern.MatchString(c.codeName) {
		o.Set("driver_code_name", c.codeName)
	}
	if c.class != "" {
		o.Set("error_class", c.class)
	}
	if withDetail {
		if d := detail(err, c); d != nil {
			o.Set("detail", d)
		}
	}
	return o
}

func errno(err error) string {
	switch c := netx.Code(err); c {
	case "EADDRINUSE", "EADDRNOTAVAIL", "EACCES":
		return ""
	default:
		return c
	}
}

func classify(err error) classified {
	var redisFailure *redis.Failure
	if errors.As(err, &redisFailure) {
		return classified{code: redisFailure.Code, message: redisFailure.Error(), class: "Error"}
	}
	var we *werr.Error
	if errors.As(err, &we) {
		return classified{code: we.Code, message: we.Message, driverCode: we.Code, class: "Error"}
	}
	var je *JSError
	if errors.As(err, &je) {
		c := classified{code: "DATABASE_ERROR", message: msgDatabase}
		if je.Name == "Error" || je.Name == "DatabaseError" {
			c.class = je.Name
		}
		return c
	}
	// PostgreSQL server errors: node-postgres named them "error", so no error_class.
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return categorize(classified{driverCode: pe.Code})
	}
	var mce mongo.CommandError
	if errors.As(err, &mce) {
		return categorize(classified{driverCode: strconv.Itoa(int(mce.Code)), codeName: mce.Name, class: "MongoServerError"})
	}
	var de driver.Error
	if errors.As(err, &de) && de.Code != 0 {
		return categorize(classified{driverCode: strconv.Itoa(int(de.Code)), codeName: de.Name, class: "MongoServerError"})
	}
	var sse topology.ServerSelectionError
	if errors.As(err, &sse) {
		if strings.Contains(sse.Error(), "wire version") {
			return classified{code: "SERVER_COMPATIBILITY", message: "Server protocol is incompatible with this Mongo driver. Report the server/driver compatibility gap.", class: "MongoCompatibilityError"}
		}
		kind := map[string]string{"Single": "Single", "ReplicaSetNoPrimary": "ReplicaSetNoPrimary", "ReplicaSetWithPrimary": "ReplicaSetWithPrimary", "Sharded": "Sharded", "LoadBalanced": "LoadBalanced", "Unknown": "Unknown"}[sse.Desc.Kind.String()]
		if kind == "" {
			kind = "unavailable"
		}
		return classified{code: "SERVER_SELECTION", message: "Mongo server selection failed (topology: " + kind + "). Verify network access and replica member reachability. For an intentionally exposed single endpoint, review explicit directConnection=true in the private URI; no automatic fallback is performed.", class: "MongoServerSelectionError"}
	}
	var mc *dbmongo.ConnectError
	if errors.As(err, &mc) {
		if code := errno(err); code != "" {
			return categorize(classified{driverCode: code, class: "Error"})
		}
		return classified{code: "CONNECTION_CONFIG", message: "Mongo connection or driver options are invalid. Review the private URI and supported driver settings.", class: "MongoParseError"}
	}
	isMongo := mongo.IsNetworkError(err) || errors.Is(err, mongo.ErrClientDisconnected)
	if mongo.IsTimeout(err) && (isMongo || errors.Is(err, context.DeadlineExceeded)) {
		return classified{code: "TIMEOUT", message: msgTimeout, class: "MongoOperationTimeoutError"}
	}
	if isMongo {
		return categorize(classified{class: "MongoNetworkError"})
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return classified{code: "TIMEOUT", message: msgTimeout, class: "Error"}
	}
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		if code := errno(err); code != "" {
			return categorize(classified{driverCode: code, class: "Error"})
		}
		// node-postgres reported connect timeouts, refused TLS and certificate failures as plain errors.
		return classified{code: "DATABASE_ERROR", message: msgDatabase, class: "Error"}
	}
	if code := errno(err); code != "" {
		return categorize(classified{driverCode: code, class: "Error"})
	}
	var ue x509.UnknownAuthorityError
	if errors.As(err, &ue) {
		return classified{code: "DATABASE_ERROR", message: msgDatabase, class: "Error"}
	}
	return classified{code: "DATABASE_ERROR", message: msgDatabase, class: "Error"}
}

// categorize maps a driver code to 2.0.1's fixed categories.
func categorize(c classified) classified {
	switch c.driverCode {
	case "13", "18", "28000", "28P01", "42501":
		c.code, c.message = "ACCESS_DENIED", msgAccess
	case "50", "262", "57014", "55P03", "ETIMEDOUT":
		c.code, c.message = "TIMEOUT", msgTimeout
	case "ECONNREFUSED", "ENOTFOUND", "EHOSTUNREACH", "ECONNRESET":
		c.code, c.message = "CONNECTION_FAILED", msgConnection
	case "3D000":
		c.code, c.message = "DATABASE_UNAVAILABLE", "The configured database is unavailable; verify its exact name and access."
	default:
		c.code, c.message = "DATABASE_ERROR", msgDatabase
	}
	return c
}

// detail explains an error in the caller's own query (v3 difference 5): PostgreSQL SQLSTATE classes
// 42, 22, 21 and 0A, and Mongo server errors other than auth, network and timeout.
func detail(err error, c classified) *jsv.Object {
	var ce *result.CallerError
	if !errors.As(err, &ce) || c.code != "DATABASE_ERROR" {
		return nil
	}
	var redisFailure *redis.Failure
	if errors.As(ce.Err, &redisFailure) {
		if redisFailure.Reason == "wrongtype" {
			return jsv.Obj("message", "The key has a different type than the requested read.")
		}
		return nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code[:2] {
		case "42", "22", "21", "0A":
		default:
			return nil
		}
		o := jsv.Obj("message", capText(pe.Message))
		if pe.Hint != "" {
			o.Set("hint", capText(pe.Hint))
		}
		if pos := int(pe.Position) - ce.Prefix; pe.Position > 0 && pos > 0 {
			o.Set("position", float64(pos))
		}
		return o
	}
	if c.class == "MongoServerError" {
		var mce mongo.CommandError
		if errors.As(err, &mce) && !mce.HasErrorLabel("NetworkError") {
			return jsv.Obj("message", capText(mce.Message))
		}
	}
	return nil
}

// capText escapes control characters and keeps at most 1,000 characters.
func capText(s string) string {
	s = SafeText(s)
	if jsv.UTF16Len(s) > 1000 {
		s = jsv.UTF16Prefix(s, 1000)
	}
	return s
}
