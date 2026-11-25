package pg

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/werr"
)

const (
	declarePrefix = "DECLARE dbwork NO SCROLL CURSOR FOR "
	explainPrefix = "EXPLAIN (FORMAT JSON) "
	queryTimeout  = 30 * time.Second
)

const (
	doctorSQL = `SELECT current_database() AS database, current_user AS identity, version() AS version,
        current_setting('transaction_read_only') AS transaction_read_only, current_setting('default_transaction_read_only') AS default_transaction_read_only,
        current_setting('statement_timeout') AS statement_timeout, current_setting('lock_timeout') AS lock_timeout,
        current_setting('TimeZone') AS timezone, current_setting('search_path') AS search_path,
        (SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user) AS superuser,
        (SELECT rolbypassrls FROM pg_catalog.pg_roles WHERE rolname = current_user) AS bypass_rls`
	rolesSQL = `SELECT r.rolname, r.rolsuper, r.rolcreaterole, r.rolcreatedb, r.rolreplication, r.rolbypassrls
        FROM pg_catalog.pg_roles r WHERE pg_has_role(current_user, r.oid, 'MEMBER') ORDER BY r.rolname LIMIT 201`
	// writeSQL finds logins that can change data without any special role attribute:
	// the database owner, or a grant to change rows in a table or view outside the system schemas.
	writeSQL = `SELECT pg_catalog.pg_has_role(current_user, d.datdba, 'MEMBER') AS database_owner,
        EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
          WHERE c.relkind IN ('r','p','v','f') AND n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp_%'
          AND pg_catalog.has_table_privilege(c.oid, 'INSERT, UPDATE, DELETE, TRUNCATE')) AS can_write
        FROM pg_catalog.pg_database d WHERE d.datname = pg_catalog.current_database()`
	listSQL = `SELECT n.nspname AS schema, c.relname AS name,
        CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'partitioned table' WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' END AS kind
        FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
        WHERE c.relkind IN ('r','p','v','m','f') AND ($1::boolean OR (n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp_%'))
        ORDER BY n.nspname,c.relname LIMIT 201`
	relationSQL = `SELECT c.oid, n.nspname AS schema, c.relname AS name, c.relkind AS kind FROM pg_catalog.pg_class c
        JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE c.oid=pg_catalog.to_regclass($1) AND c.relkind IN ('r','p','v','m','f')`
	columnsSQL = `SELECT a.attname AS name, pg_catalog.format_type(a.atttypid,a.atttypmod) AS type, NOT a.attnotnull AS nullable,
        pg_catalog.pg_get_expr(d.adbin,d.adrelid) AS default FROM pg_catalog.pg_attribute a LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
        WHERE a.attrelid=$1::oid AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum LIMIT 501`
	indexesSQL     = `SELECT c.relname AS name, pg_catalog.pg_get_indexdef(i.indexrelid) AS definition FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class c ON c.oid=i.indexrelid WHERE i.indrelid=$1::oid ORDER BY c.relname LIMIT 201`
	foreignKeysSQL = `SELECT conname AS name, pg_catalog.pg_get_constraintdef(oid) AS definition, true AS declared FROM pg_catalog.pg_constraint WHERE conrelid=$1::oid AND contype='f' ORDER BY conname LIMIT 201`
)

// ReadTimeout is 2.0.1's client read deadline for internal statements.
var errReadTimeout = werr.New("TIMEOUT", "PostgreSQL client read deadline exceeded. Narrow the query or check connectivity.")

var errCursorTimeout = werr.New("TIMEOUT", "PostgreSQL cursor deadline exceeded. Narrow the query or check network access.")

type queryResult struct {
	fields []pgconn.FieldDescription
	rows   [][][]byte
}

// exec runs one statement with the extended protocol, so the server accepts exactly one statement
// even when there are no parameters. Values are text, typed by the server.
func exec(ctx context.Context, conn *pgconn.PgConn, sql string, params [][]byte) (*queryResult, error) {
	rr := conn.ExecParams(ctx, sql, params, nil, nil, nil)
	var out queryResult
	for rr.NextRow() {
		vals := rr.Values()
		row := make([][]byte, len(vals))
		for i, v := range vals {
			if v != nil {
				row[i] = append([]byte{}, v...)
			}
		}
		out.rows = append(out.rows, row)
	}
	out.fields = append(out.fields, rr.FieldDescriptions()...)
	_, err := rr.Close()
	return &out, err
}

// query runs an internal statement under its own read deadline and returns object rows.
func query(ctx context.Context, conn *pgconn.PgConn, sql string, params ...[]byte) ([]*jsv.Object, error) {
	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	res, err := exec(qctx, conn, sql, params)
	if err != nil {
		if errors.Is(qctx.Err(), context.DeadlineExceeded) {
			return nil, errReadTimeout
		}
		return nil, err
	}
	rows := make([]*jsv.Object, len(res.rows))
	for i, r := range res.rows {
		o := jsv.NewObject()
		for j, f := range res.fields {
			o.Set(f.Name, ParseText(f.DataTypeOID, r[j]))
		}
		rows[i] = o
	}
	return rows, nil
}

func columnsMeta(fields []pgconn.FieldDescription) []any {
	cols := make([]any, len(fields))
	for i, f := range fields {
		cols[i] = jsv.Obj("name", f.Name, "data_type_oid", float64(f.DataTypeOID), "table_oid", float64(f.TableOID), "column_id", float64(f.TableAttributeNumber), "format", "text")
	}
	return cols
}

// cursorPage reads one page through a server cursor: skip the offset, fetch pagesize+1 rows, close,
// all under one deadline.
func cursorPage(ctx context.Context, conn *pgconn.PgConn, sql string, params [][]byte, offset, pagesize int, caller bool) ([]any, []any, error) {
	cctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	fail := func(err error) ([]any, []any, error) {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return nil, nil, errCursorTimeout
		}
		if caller {
			err = &result.CallerError{Err: err, Prefix: len(declarePrefix)}
		}
		return nil, nil, err
	}
	if _, err := exec(cctx, conn, declarePrefix+sql, params); err != nil {
		return fail(err)
	}
	defer func() {
		if !conn.IsClosed() {
			exec(cctx, conn, "CLOSE dbwork", nil)
		}
	}()
	if offset > 0 {
		if _, err := exec(cctx, conn, "MOVE FORWARD "+strconv.Itoa(offset)+" IN dbwork", nil); err != nil {
			return fail(err)
		}
	}
	res, err := exec(cctx, conn, "FETCH FORWARD "+strconv.Itoa(pagesize+1)+" FROM dbwork", nil)
	if err != nil {
		return fail(err)
	}
	rows := make([]any, len(res.rows))
	for i, r := range res.rows {
		vals := make([]any, len(r))
		for j, f := range res.fields {
			vals[j] = ParseText(f.DataTypeOID, r[j])
		}
		rows[i] = vals
	}
	return rows, columnsMeta(res.fields), nil
}

func identifier(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Run executes one PostgreSQL command inside a single READ ONLY transaction that is always rolled back.
func Run(ctx context.Context, o result.Options) (*result.Result, error) {
	var stmt string
	var params [][]byte
	if o.Command == "sql" || o.Command == "explain" {
		s, err := Guard(o.Input.(string))
		if err != nil {
			return nil, err
		}
		stmt = s
		for _, p := range o.Params {
			params = append(params, PrepareParam(p))
		}
	}
	conn, err := connect(ctx, o.Connection, o.Target, o.Env)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !conn.IsClosed() {
			rctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
			exec(rctx, conn, "ROLLBACK", nil)
			conn.Close(rctx)
			cancel()
		}
	}()
	if _, err := query(ctx, conn, "BEGIN READ ONLY"); err != nil {
		return nil, err
	}
	switch o.Command {
	case "doctor":
		ids, err := query(ctx, conn, doctorSQL)
		if err != nil {
			return nil, err
		}
		roles, err := query(ctx, conn, rolesSQL)
		if err != nil {
			return nil, err
		}
		identity := ids[0]
		privileged := isTrue(identity, "superuser") || isTrue(identity, "bypass_rls")
		roleRows := make([]any, len(roles))
		for i, r := range roles {
			roleRows[i] = r
			for _, k := range []string{"rolsuper", "rolcreaterole", "rolcreatedb", "rolbypassrls", "rolreplication"} {
				if isTrue(r, k) {
					privileged = true
				}
			}
		}
		writes, err := query(ctx, conn, writeSQL)
		if err != nil {
			return nil, err
		}
		row := identity.Clone()
		row.Set("roles", roleRows)
		var warnings []string
		switch {
		case privileged:
			warnings = append(warnings, "Privileged account detected. The CLI is not a superuser security boundary; use a dedicated read role.")
		case len(writes) > 0 && isTrue(writes[0], "database_owner"):
			warnings = append(warnings, "Privileged account detected: this login owns the database, so it can change its data and objects. Use a dedicated read role.")
		case len(writes) > 0 && isTrue(writes[0], "can_write"):
			warnings = append(warnings, "Privileged account detected: this login may insert, update, delete or truncate rows in at least one table or view. Use a dedicated read role.")
		}
		warnings = append(warnings, "Role names do not prove all effective permissions. Object permissions can differ.")
		return &result.Result{Rows: []any{row}, Warnings: warnings}, nil
	case "list":
		all := "false"
		if o.All {
			all = "true"
		}
		rows, err := query(ctx, conn, listSQL, []byte(all))
		if err != nil {
			return nil, err
		}
		return &result.Result{Rows: objects(rows), Warnings: []string{"Names and kinds are catalog metadata; this does not prove SELECT permission on every object."}}, nil
	case "inspect":
		if o.Sample < 1 || o.Sample > 20 {
			return nil, werr.Input("sample must be from 1 to 20.")
		}
		rel, err := query(ctx, conn, relationSQL, []byte(o.Object))
		if err != nil {
			return nil, err
		}
		if len(rel) == 0 {
			return nil, werr.New("OBJECT_NOT_FOUND", "Table/view not found. Use schema.table, quoting mixed-case names.")
		}
		relation := rel[0]
		oidV, _ := relation.Get("oid")
		oid := PrepareParam(oidV)
		columns, err := query(ctx, conn, columnsSQL, oid)
		if err != nil {
			return nil, err
		}
		indexes, err := query(ctx, conn, indexesSQL, oid)
		if err != nil {
			return nil, err
		}
		fks, err := query(ctx, conn, foreignKeysSQL, oid)
		if err != nil {
			return nil, err
		}
		var sample *jsv.Object
		if o.HasInput {
			if err := input.KeysOnly(o.Input, []string{"columns"}, "PostgreSQL inspect projection"); err != nil {
				return nil, err
			}
			colsV, _ := o.Input.(*jsv.Object).Get("columns")
			names, ok := colsV.([]any)
			ok = ok && len(names) >= 1 && len(names) <= 20
			var quoted []string
			for _, n := range names {
				s, isStr := n.(string)
				found := false
				for _, c := range columns {
					if isStr && c.Str("name") == s {
						found = true
					}
				}
				if !found {
					ok = false
				}
				quoted = append(quoted, identifier(s))
			}
			if !ok {
				return nil, werr.Input("Inspect requires 1–20 exact column names from table metadata.")
			}
			sql := "SELECT " + strings.Join(quoted, ",") + " FROM " + identifier(relation.Str("schema")) + "." + identifier(relation.Str("name"))
			rows, cols, err := cursorPage(ctx, conn, sql, nil, 0, o.Sample, false)
			if err != nil {
				return nil, err
			}
			if len(rows) > o.Sample {
				rows = rows[:o.Sample]
			}
			sample = jsv.Obj("rows", rows, "columns", cols)
		}
		row := relation.Clone()
		row.Set("columns", objects(columns)).Set("indexes", objects(indexes)).Set("foreign_keys", objects(fks))
		if sample != nil {
			row.Set("sample", sample)
		}
		warnings := []string{"Foreign keys listed here are declared constraints. Inferred relationships require separate evidence."}
		if len(columns) > 500 || len(indexes) > 200 || len(fks) > 200 {
			warnings = append(warnings, "Metadata item cap reached; narrow the inspection.")
		}
		if sample != nil {
			warnings = append(warnings, "Projected sample only; no sort or stable snapshot across CLI calls.")
		} else {
			warnings = append(warnings, "No payload sample requested. Provide a columns projection file to sample.")
		}
		return &result.Result{Rows: []any{row}, Warnings: warnings}, nil
	}
	if o.Command != "sql" && o.Command != "explain" {
		return nil, werr.Input("This command requires a Mongo target.")
	}
	page, err := input.PageOptions(o.Pagesize, o.PageNo)
	if err != nil {
		return nil, err
	}
	if o.Command == "explain" {
		qctx, cancel := context.WithTimeout(ctx, queryTimeout)
		defer cancel()
		res, err := exec(qctx, conn, explainPrefix+stmt, params)
		if err != nil {
			if errors.Is(qctx.Err(), context.DeadlineExceeded) {
				return nil, errReadTimeout
			}
			return nil, &result.CallerError{Err: err, Prefix: len(explainPrefix)}
		}
		rows := make([]any, len(res.rows))
		for i, r := range res.rows {
			var plan any
			for j, f := range res.fields {
				if f.Name == "QUERY PLAN" {
					plan = ParseText(f.DataTypeOID, r[j])
				}
			}
			rows[i] = plan
		}
		return &result.Result{Rows: rows, Warnings: []string{"Planner estimates only; ANALYZE is never enabled."}}, nil
	}
	rows, cols, err := cursorPage(ctx, conn, stmt, params, page.Offset, page.Size, true)
	if err != nil {
		return nil, err
	}
	return &result.Result{Rows: rows, Pagesize: result.Int(page.Size), PageNo: result.Int(page.No), Meta: jsv.Obj("columns", cols),
		Warnings: []string{"SQL rows are arrays; use column metadata to distinguish duplicate names. Stable paging requires explicit ORDER BY. Calls do not share a snapshot."}}, nil
}

func isTrue(o *jsv.Object, k string) bool { v, _ := o.Get(k); b, _ := v.(bool); return b }

func objects(rows []*jsv.Object) []any {
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = r
	}
	return out
}
