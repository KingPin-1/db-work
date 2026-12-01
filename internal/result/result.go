// Package result is what the engine-specific runners hand back to the envelope builder.
package result

import (
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/jsv"
)

// Result is one command's rows and metadata before budgets are applied.
type Result struct {
	// Rows hold jsv values; Mongo runners may also return MongoDoc rows.
	Rows         []any
	Pagesize     *int
	PageNo       *int
	Meta         *jsv.Object
	Warnings     []string
	Next         []string
	RedisDB      string
	NextPosition func(emitted int) (position *jsv.Object, more bool)
}

// MongoDoc is a server document converted to canonical Extended JSON when the envelope is built,
// so --max-text applies before the byte budget.
type MongoDoc struct {
	Raw     bson.Raw
	Promote bool
}

// Options describe one investigation command for a runner.
type Options struct {
	Command    string
	Target     *config.Target
	Connection *config.Connection
	Env        *config.Env
	Object     string
	HasObject  bool
	Input      any
	HasInput   bool
	Params     []any
	Sample     int
	All        bool
	Pagesize   *float64
	PageNo     *float64
	MaxText    int
	RedisDB    string
}

func Int(n int) *int { return &n }

// CallerError marks a database error raised by the agent's own query, which may get error.detail.
// Prefix is the length of text db-work put in front of the query, so positions can be corrected.
type CallerError struct {
	Err    error
	Prefix int
}

func (e *CallerError) Error() string { return e.Err.Error() }

func (e *CallerError) Unwrap() error { return e.Err }
