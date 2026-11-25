// Package mongo runs the read-only Mongo commands with 2.0.1's recursive input guard.
package mongo

import (
	"github.com/KingPin-1/db-work/internal/ejson"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

// banned are rejected as keys at any depth. $codeWithScope is not Extended JSON, so it is refused
// outright rather than passed to the server.
var banned = map[string]bool{"$out": true, "$merge": true, "$where": true, "$function": true, "$accumulator": true, "$codeWithScope": true}

// Stages is the reviewed read-only aggregation stage list.
var Stages = map[string]bool{}

func init() {
	for _, s := range []string{"$addFields", "$bucket", "$bucketAuto", "$count", "$densify", "$documents", "$facet", "$fill", "$geoNear", "$graphLookup", "$group", "$limit", "$lookup", "$match", "$project", "$redact", "$replaceRoot", "$replaceWith", "$sample", "$set", "$setWindowFields", "$skip", "$sort", "$sortByCount", "$unionWith", "$unset", "$unwind"} {
		Stages[s] = true
	}
}

var (
	errForbidden = werr.Input("Mongo input contains a forbidden executable or write operator.")
	errCode      = werr.Input("BSON Code is forbidden.")
	errStage     = werr.Input("Unknown or unsafe aggregation stage.")
)

// Guard recursively rejects executable BSON and write or code operators, including nested pipelines.
func Guard(v any) error {
	switch x := v.(type) {
	case ejson.Code:
		return errCode
	case ejson.DBRef:
		// 2.0.1 did not look inside DBRef objects; v3 checks their $id and extra fields too.
		for _, part := range []any{x.ID, x.DB, x.Fields} {
			if err := Guard(part); err != nil {
				return err
			}
		}
		return nil
	case []any:
		for _, e := range x {
			if err := Guard(e); err != nil {
				return err
			}
		}
	case *jsv.Object:
		for _, k := range x.Keys() {
			item, _ := x.Get(k)
			if banned[k] {
				return errForbidden
			}
			// A value checked as a pipeline is not walked a second time: 2.0.1 did, which doubled the
			// work at every nesting level, so a deeply nested pipeline could hold the CPU for hours.
			if arr, ok := item.([]any); ok && k == "pipeline" {
				if err := GuardPipeline(arr); err != nil {
					return err
				}
				continue
			}
			if facet, ok := item.(*jsv.Object); ok && k == "$facet" {
				for _, name := range facet.Keys() {
					p, _ := facet.Get(name)
					if err := GuardPipeline(p); err != nil {
						return err
					}
				}
				for _, name := range facet.Keys() {
					if banned[name] {
						return errForbidden
					}
				}
				continue
			}
			if err := Guard(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// GuardPipeline checks every stage against the reviewed stage list.
func GuardPipeline(p any) error {
	stages, ok := p.([]any)
	if !ok {
		return werr.Input("pipeline must be an array.")
	}
	for _, s := range stages {
		o, ok := s.(*jsv.Object)
		if !ok || o.Len() != 1 || !Stages[o.Keys()[0]] {
			return errStage
		}
		if err := Guard(o); err != nil {
			return err
		}
	}
	return nil
}

// Request is a validated find or aggregate request.
type Request struct {
	Filter, Projection, Sort any
	HasFilter, HasProjection bool
	HasSort                  bool
	Pipeline                 []any
	Page                     input.Page
}

// ParseRequest is 2.0.1's mongoRequest.
func ParseRequest(v any, aggregate bool) (*Request, error) {
	allowed := []string{"filter", "projection", "sort", "pagesize", "page_no"}
	if aggregate {
		allowed = []string{"pipeline", "pagesize", "page_no"}
	}
	if err := input.KeysOnly(v, allowed, "request"); err != nil {
		return nil, err
	}
	o := v.(*jsv.Object)
	req := &Request{}
	if aggregate {
		p, _ := o.Get("pipeline")
		if err := GuardPipeline(p); err != nil {
			return nil, err
		}
		req.Pipeline = p.([]any)
	} else {
		for _, k := range []string{"filter", "projection", "sort"} {
			if val, has := o.Get(k); has {
				if _, ok := val.(*jsv.Object); !ok {
					return nil, werr.Input(k + " must be an object.")
				}
			}
		}
	}
	if err := Guard(o); err != nil {
		return nil, err
	}
	req.Filter, req.HasFilter = o.Get("filter")
	req.Projection, req.HasProjection = o.Get("projection")
	if sortV, has := o.Get("sort"); has {
		src := sortV.(*jsv.Object)
		sort := jsv.NewObject()
		for _, k := range src.Keys() {
			dir, _ := src.Get(k)
			if d, ok := dir.(*jsv.Object); ok {
				if err := input.KeysOnly(d, []string{"$meta"}, "sort expression"); err != nil {
					return nil, err
				}
				if m, _ := d.Get("$meta"); m != "textScore" {
					return nil, werr.Input("Only textScore sort metadata is supported.")
				}
				sort.Set(k, d)
				continue
			}
			n := ejson.ToNumber(dir)
			if n != 1 && n != -1 {
				return nil, werr.Input("Sort directions must be 1 or -1.")
			}
			sort.Set(k, ejson.Int32(n))
		}
		req.Sort, req.HasSort = sort, true
	}
	var size, no *float64
	if p, has := o.Get("pagesize"); has {
		f := ejson.ToNumber(p)
		size = &f
	}
	if p, has := o.Get("page_no"); has {
		f := ejson.ToNumber(p)
		no = &f
	}
	page, err := input.PageOptions(size, no)
	if err != nil {
		return nil, err
	}
	req.Page = page
	return req, nil
}
