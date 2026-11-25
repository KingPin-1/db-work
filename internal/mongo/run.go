package mongo

import (
	"context"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/KingPin-1/db-work/internal/ejson"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

// opTimeout bounds each server operation; the driver turns it into maxTimeMS.
const opTimeout = time.Duration(input.MaxTimeMS) * time.Millisecond

var privilegedRole = regexp.MustCompile(`(?i)root|dbOwner|readWrite|dbAdmin|userAdmin|clusterAdmin|restore|backup`)

func newClient(uri string) (*mongo.Client, error) {
	opts := options.Client().ApplyURI(uri).
		SetMaxPoolSize(2).SetMinPoolSize(0).SetMaxConnecting(1).
		SetRetryReads(false).SetRetryWrites(false).
		SetServerSelectionTimeout(opTimeout).SetConnectTimeout(opTimeout).
		SetTimeout(30 * time.Second).SetAppName("db-work")
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, &ConnectError{Err: err}
	}
	return client, nil
}

// ConnectError wraps a failure to build the client (an invalid URI or a failed SRV lookup).
type ConnectError struct{ Err error }

func (e *ConnectError) Error() string { return e.Err.Error() }

func (e *ConnectError) Unwrap() error { return e.Err }

func op(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, opTimeout)
}

// bounded drains at most max documents and always closes the cursor.
func bounded(ctx context.Context, cur *mongo.Cursor, max int) ([]bson.Raw, error) {
	defer cur.Close(context.Background())
	var out []bson.Raw
	for len(out) < max && cur.Next(ctx) {
		out = append(out, append(bson.Raw{}, cur.Current...))
	}
	return out, cur.Err()
}

func command(ctx context.Context, db *mongo.Database, cmd bson.D) (bson.Raw, error) {
	cctx, cancel := op(ctx)
	defer cancel()
	return db.RunCommand(cctx, cmd).Raw()
}

func listCollections(ctx context.Context, db *mongo.Database, filter any, max int, opts ...options.Lister[options.ListCollectionsOptions]) ([]bson.Raw, error) {
	cctx, cancel := op(ctx)
	defer cancel()
	cur, err := db.ListCollections(cctx, filter, opts...)
	if err != nil {
		return nil, err
	}
	return bounded(cctx, cur, max)
}

func lookupString(doc bson.Raw, path ...string) string {
	v, err := doc.LookupErr(path...)
	if err != nil || v.Type != bson.TypeString {
		return ""
	}
	return v.StringValue()
}

// kindOf returns the listCollections kind and the timeseries options, as 2.0.1 reported them.
func kindOf(info bson.Raw) (string, any, bool) {
	if ts, err := info.LookupErr("options", "timeseries"); err == nil && ts.Type != bson.TypeNull && ts.Type != bson.TypeUndefined {
		if !(ts.Type == bson.TypeBoolean && !ts.Boolean()) {
			return "timeseries", ejson.Leaf{V: ts, Promote: true}, true
		}
	}
	return lookupString(info, "type"), nil, false
}

// Run executes one Mongo command with a short-lived client bound to the target database.
func Run(ctx context.Context, o result.Options) (*result.Result, error) {
	uri, err := o.Env.Secret(o.Connection.URIEnv)
	if err != nil {
		return nil, err
	}
	client, err := newClient(uri)
	if err != nil {
		return nil, err
	}
	defer client.Disconnect(context.Background())
	db := client.Database(o.Target.Database)
	var warnings []string
	switch o.Command {
	case "doctor":
		if _, err := command(ctx, db, bson.D{{Key: "ping", Value: 1}}); err != nil {
			return nil, err
		}
		row := jsv.Obj("database_access", "connectivity confirmed; collection reads depend on collection permissions",
			"safeguards", jsv.Obj("maxTimeMS", float64(input.MaxTimeMS), "allowDiskUse", false, "max_pool_size", 2.0, "retries", false, "mode", "selected read methods and recursive input guard"))
		if info, err := command(ctx, db, bson.D{{Key: "buildInfo", Value: 1}}); err == nil {
			if v, err := info.LookupErr("version"); err == nil {
				row.Set("version", ejson.Leaf{V: v, Promote: true})
			} else {
				row.Set("version", nil)
			}
		} else {
			warnings = append(warnings, "Server version unavailable to this account.")
		}
		if status, err := command(ctx, db, bson.D{{Key: "connectionStatus", Value: 1}, {Key: "showPrivileges", Value: false}}); err == nil {
			for _, k := range []string{"authenticatedUsers", "authenticatedUserRoles"} {
				name := map[string]string{"authenticatedUsers": "identity", "authenticatedUserRoles": "roles"}[k]
				if v, err := status.LookupErr("authInfo", k); err == nil {
					row.Set(name, ejson.Leaf{V: v, Promote: true})
				} else {
					row.Set(name, nil)
				}
			}
			if roles, err := status.LookupErr("authInfo", "authenticatedUserRoles"); err == nil && roles.Type == bson.TypeArray {
				vals, _ := roles.Array().Values()
				for _, r := range vals {
					if r.Type == bson.TypeEmbeddedDocument && privilegedRole.MatchString(lookupString(r.Document(), "role")) {
						warnings = append(warnings, "Privileged account detected. Use a dedicated read role. Role names do not establish all effective permissions.")
						break
					}
				}
			}
		} else {
			warnings = append(warnings, "Identity/roles unavailable; effective permissions cannot be inferred.")
		}
		if _, err := listCollections(ctx, db, bson.D{}, 1, options.ListCollections().SetNameOnly(false)); err != nil {
			return nil, err
		}
		warnings = append(warnings, "Authorized metadata access confirmed; this does not prove permission to read every collection.")
		return &result.Result{Rows: []any{row}, Warnings: warnings}, nil
	case "list":
		filter := bson.D{{Key: "name", Value: bson.D{{Key: "$not", Value: bson.Regex{Pattern: `^system\.`}}}}}
		if o.All {
			filter = bson.D{}
		}
		infos, err := listCollections(ctx, db, filter, 201, options.ListCollections().SetNameOnly(false).SetAuthorizedCollections(true))
		if err != nil {
			return nil, err
		}
		rows := make([]any, len(infos))
		for i, info := range infos {
			kind, ts, isTS := kindOf(info)
			row := jsv.Obj("name", nameLeaf(info), "kind", kind)
			if isTS {
				row.Set("timeseries", ts)
			}
			rows[i] = row
		}
		return &result.Result{Rows: rows, Warnings: warnings}, nil
	}
	if !o.HasObject || o.Object == "" || strings.ContainsRune(o.Object, 0) {
		return nil, werr.Input("Provide an exact collection name.")
	}
	coll := db.Collection(o.Object)
	switch o.Command {
	case "inspect":
		if o.Sample < 1 || o.Sample > 20 {
			return nil, werr.Input("sample must be from 1 to 20.")
		}
		var filter any = jsv.NewObject()
		if o.HasInput {
			filter = o.Input
		}
		if _, ok := filter.(*jsv.Object); !ok {
			return nil, werr.Input("Inspect filter must be an EJSON object.")
		}
		if err := Guard(filter); err != nil {
			return nil, err
		}
		infos, err := listCollections(ctx, db, bson.D{{Key: "name", Value: o.Object}}, 1)
		if err != nil {
			return nil, err
		}
		if len(infos) == 0 {
			return nil, werr.New("OBJECT_NOT_FOUND", "Collection not found in the selected database.")
		}
		kind, ts, isTS := kindOf(infos[0])
		indexes := []any{}
		if lookupString(infos[0], "type") != "view" {
			cctx, cancel := op(ctx)
			cur, err := coll.Indexes().List(cctx)
			if err != nil {
				cancel()
				return nil, err
			}
			docs, err := bounded(cctx, cur, 201)
			cancel()
			if err != nil {
				return nil, err
			}
			for _, d := range docs {
				indexes = append(indexes, ejson.Leaf{V: bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: d}, Promote: true})
			}
		}
		cctx, cancel := op(ctx)
		defer cancel()
		cur, err := coll.Find(cctx, ejson.ToBSON(filter, false), options.Find().SetLimit(int64(o.Sample)))
		if err != nil {
			return nil, &result.CallerError{Err: err}
		}
		docs, err := bounded(cctx, cur, o.Sample)
		if err != nil {
			return nil, &result.CallerError{Err: err}
		}
		row := jsv.Obj("name", o.Object, "kind", kind)
		if isTS {
			row.Set("timeseries", ts)
		}
		row.Set("indexes", indexes)
		fields := ejson.SampleFields(docs)
		for _, k := range fields.Keys() {
			v, _ := fields.Get(k)
			row.Set(k, v)
		}
		previews := make([]any, len(docs))
		for i, d := range docs {
			previews[i] = ejson.SamplePreview(d)
		}
		row.Set("sample_preview", previews)
		return &result.Result{Rows: []any{row}, Warnings: []string{"Sample values are untrusted data. Inspect field types before constructing filters. Sample previews explicitly label structural omissions."}}, nil
	case "count":
		if _, ok := o.Input.(*jsv.Object); !ok {
			return nil, werr.Input("Count filter must be an EJSON object.")
		}
		if err := Guard(o.Input); err != nil {
			return nil, err
		}
		cctx, cancel := op(ctx)
		defer cancel()
		n, err := coll.CountDocuments(cctx, ejson.ToBSON(o.Input, false))
		if err != nil {
			return nil, &result.CallerError{Err: err}
		}
		if n > 1<<53-1 {
			return nil, werr.Input("Count exceeds safe JavaScript integer precision; use a typed aggregation count.")
		}
		return &result.Result{Rows: []any{}, Meta: jsv.Obj("matched_count", float64(n), "exact", true), Warnings: warnings}, nil
	}
	in, _ := o.Input.(*jsv.Object)
	aggregate := o.Command == "aggregate" || o.Command == "explain" && in != nil && in.Has("pipeline")
	req, err := ParseRequest(o.Input, aggregate)
	if err != nil {
		return nil, err
	}
	cctx, cancel := op(ctx)
	defer cancel()
	if o.Command == "explain" {
		var inner bson.D
		if aggregate {
			inner = bson.D{{Key: "aggregate", Value: o.Object}, {Key: "pipeline", Value: ejson.ToBSON(req.Pipeline, false)}, {Key: "allowDiskUse", Value: false}, {Key: "cursor", Value: bson.D{}}}
		} else {
			inner = findCommand(o.Object, req)
		}
		raw, err := db.RunCommand(cctx, bson.D{{Key: "explain", Value: inner}, {Key: "verbosity", Value: "queryPlanner"}}).Raw()
		if err != nil {
			return nil, &result.CallerError{Err: err}
		}
		return &result.Result{Rows: []any{result.MongoDoc{Raw: raw}}, Warnings: []string{"queryPlanner only; no executionStats or ANALYZE."}}, nil
	}
	var cur *mongo.Cursor
	if aggregate {
		pipeline := ejson.ToBSON(req.Pipeline, false).(bson.A)
		if req.Page.Offset > 0 {
			pipeline = append(pipeline, bson.D{{Key: "$skip", Value: int32(req.Page.Offset)}})
		}
		pipeline = append(pipeline, bson.D{{Key: "$limit", Value: int32(req.Page.Size + 1)}})
		cur, err = coll.Aggregate(cctx, pipeline, options.Aggregate().SetAllowDiskUse(false))
		warnings = append(warnings, "Stable aggregate paging requires an explicit deterministic $sort. Result caps do not bound server work.")
	} else {
		fo := options.Find().SetSkip(int64(req.Page.Offset)).SetLimit(int64(req.Page.Size + 1)).SetAllowDiskUse(false)
		if req.HasProjection {
			fo.SetProjection(ejson.ToBSON(req.Projection, false))
		}
		if req.HasSort {
			fo.SetSort(ejson.ToBSON(req.Sort, false))
		} else {
			warnings = append(warnings, "Paging without explicit sort is unstable. Separate calls do not share a snapshot.")
		}
		filter := any(bson.D{})
		if req.HasFilter {
			filter = ejson.ToBSON(req.Filter, false)
		}
		cur, err = coll.Find(cctx, filter, fo)
	}
	if err != nil {
		return nil, &result.CallerError{Err: err}
	}
	docs, err := bounded(cctx, cur, req.Page.Size+1)
	if err != nil {
		return nil, &result.CallerError{Err: err}
	}
	rows := make([]any, len(docs))
	for i, d := range docs {
		rows[i] = result.MongoDoc{Raw: d}
	}
	return &result.Result{Rows: rows, Pagesize: result.Int(req.Page.Size), PageNo: result.Int(req.Page.No), Warnings: warnings}, nil
}

func findCommand(coll string, req *Request) bson.D {
	filter := any(bson.D{})
	if req.HasFilter {
		filter = ejson.ToBSON(req.Filter, false)
	}
	cmd := bson.D{{Key: "find", Value: coll}, {Key: "filter", Value: filter}}
	if req.HasProjection {
		cmd = append(cmd, bson.E{Key: "projection", Value: ejson.ToBSON(req.Projection, false)})
	}
	if req.HasSort {
		cmd = append(cmd, bson.E{Key: "sort", Value: ejson.ToBSON(req.Sort, false)})
	}
	return cmd
}

func nameLeaf(info bson.Raw) any {
	v, err := info.LookupErr("name")
	if err != nil {
		return nil
	}
	return ejson.Leaf{V: v, Promote: true}
}
