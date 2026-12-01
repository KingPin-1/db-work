package redis

import (
	"context"
	"time"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

type scanBatch struct {
	input, output string
	items, skip   int
}

type scanRow struct {
	batch scanBatch
	index int
}

func (s *session) scan(ctx context.Context, op operation, r request, started time.Time) (*result.Result, error) {
	var rows []any
	var positions []scanRow
	cursor, skip := r.cursor, r.skip
	reason := "scan_cursor"
	for step := 0; step < 50; step++ {
		args := tokens(cursor)
		if op != opScan {
			args = [][]byte{r.key, args[0]}
		}
		if r.pattern != nil {
			args = append(args, r.pattern)
		}
		if op == opScan && r.typ != "" {
			args = append(args, []byte(r.typ))
		}
		v, err := s.do(ctx, op, args...)
		if err != nil {
			return nil, err
		}
		output, items, n, err := scanReply(v, op)
		if err != nil {
			return nil, err
		}
		if skip > n {
			return nil, werr.Input("The scan changed. Start again from cursor 0.")
		}
		batch := scanBatch{input: cursor, output: output, items: n, skip: skip}
		for i := 0; i < n-skip && len(rows) < r.pagesize; i++ {
			j := skip + i
			var row *jsv.Object
			switch op {
			case opScan:
				row = jsv.Obj("key", Bytes(items[j].data))
			case opHscan:
				row = pair(items[j*2], items[j*2+1])
			case opSscan:
				row = jsv.Obj("member", Bytes(items[j].data))
			}
			rows = append(rows, row)
			positions = append(positions, scanRow{batch: batch, index: i})
		}
		cursor, skip = output, 0
		if len(rows) == r.pagesize {
			if last := positions[len(positions)-1]; last.batch.skip+last.index+1 < last.batch.items {
				reason = "row_budget"
			}
			break
		}
		if cursor == "0" || time.Since(started) >= 5*time.Second {
			break
		}
	}
	if op != opScan && len(rows) == 0 {
		if _, err := s.ttl(ctx, r.key); err != nil {
			return nil, err
		}
	}
	next := func(emitted int) (*jsv.Object, bool) {
		if emitted == 0 {
			if len(positions) > 0 {
				return nil, true
			}
			return scanPosition(cursor, 0)
		}
		last := positions[emitted-1]
		consumed := last.batch.skip + last.index + 1
		if consumed < last.batch.items {
			return scanPosition(last.batch.input, consumed)
		}
		if emitted == len(positions) {
			return scanPosition(cursor, 0)
		}
		return scanPosition(last.batch.output, 0)
	}
	page := paged(rows, r.pagesize, reason, "", next)
	if op == opScan && len(rows) == 0 && cursor != "0" {
		page.Warnings = append(page.Warnings, "No matching keys in this part of the scan. More of the database remains. Continue with meta.next_position if your call budget allows.")
	}
	return page, nil
}

func scanPosition(cursor string, skip int) (*jsv.Object, bool) {
	if cursor == "0" && skip == 0 {
		return nil, false
	}
	return jsv.Obj("cursor", cursor, "skip", skip), true
}

func scanReply(v reply, op operation) (string, []reply, int, error) {
	if !v.is('*') || len(v.items) != 2 || !v.items[0].is('$') || !v.items[1].is('*') {
		return "", nil, 0, failure("protocol")
	}
	cursor := string(v.items[0].data)
	if _, ok := unsigned(cursor); !ok {
		return "", nil, 0, failure("protocol")
	}
	items := v.items[1].items
	stride := 1
	if op == opHscan {
		stride = 2
	}
	if len(items)/stride > maxScanItems {
		return "", nil, 0, failure("limit")
	}
	if len(items)%stride != 0 || !allBulks(items) {
		return "", nil, 0, failure("protocol")
	}
	return cursor, items, len(items) / stride, nil
}

func setDetails(row *jsv.Object, typ string, ttl, size, unit any) {
	row.Set("type", typ).Set("ttl_ms", ttl).Set("size", size).Set("unit", unit)
}

func (s *session) scanDetails(ctx context.Context, page *result.Result, n int) error {
	type keyDetails struct {
		key  []byte
		typ  string
		ttl  int64
		size int64
	}
	details := make([]keyDetails, n)
	requests := make([]requestFrame, 0, 2*n)
	for i, raw := range page.Rows[:n] {
		key, _ := raw.(*jsv.Object).Get("key")
		details[i].key = key.(Bytes)
		args := [][]byte{details[i].key}
		requests = append(requests, requestFrame{opType, args}, requestFrame{opPTTL, args})
	}
	replies, err := s.pipeline(ctx, requests)
	if err != nil {
		return err
	}
	requests = requests[:0]
	var sized []int
	for i := range details {
		d := &details[i]
		d.typ, err = typeReply(replies[2*i].value)
		if err != nil {
			return err
		}
		d.ttl, err = ttlReply(replies[2*i+1].value)
		if err != nil {
			return err
		}
		if d.ttl == -2 {
			d.typ = "none"
		}
		if kt, ok := keyTypes[d.typ]; ok {
			sized = append(sized, i)
			requests = append(requests, requestFrame{kt.size, [][]byte{d.key}})
		}
	}
	replies, err = s.pipeline(ctx, requests)
	if err != nil {
		return err
	}
	requests = requests[:0]
	var rechecked []int
	for j, i := range sized {
		d := &details[i]
		d.size, err = counterReply(replies[j].value)
		if err != nil {
			return err
		}
		if d.size == 0 {
			rechecked = append(rechecked, i)
			requests = append(requests, requestFrame{opPTTL, [][]byte{d.key}})
		}
	}
	replies, err = s.pipeline(ctx, requests)
	if err != nil {
		return err
	}
	for j, i := range rechecked {
		d := &details[i]
		d.ttl, err = ttlReply(replies[j].value)
		if err != nil {
			return err
		}
		if d.ttl == -2 {
			d.typ = "none"
		}
	}
	var unsupported bool
	for i, d := range details {
		row := page.Rows[i].(*jsv.Object)
		switch kt, ok := keyTypes[d.typ]; {
		case d.typ == "none":
			setDetails(row, "none", -2, nil, nil)
		case ok:
			setDetails(row, d.typ, observedInteger(d.ttl), observedInteger(d.size), kt.unit)
		default:
			setDetails(row, "other", observedInteger(d.ttl), nil, nil)
			unsupported = true
		}
	}
	if unsupported {
		page.Warnings = append(page.Warnings, UnsupportedTypeWarning)
	}
	return nil
}
