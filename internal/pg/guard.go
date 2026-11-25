package pg

import (
	"regexp"
	"strings"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

// Functions is the reviewed built-in allowlist (2.0.1's SQL_FUNCTIONS plus the ordered-set aggregates).
var Functions = wordSet(`abs acos asin atan atan2 ceil ceiling cbrt degrees div exp floor ln log mod pi power radians round sign sqrt trunc width_bucket
array_agg avg bit_and bit_or bool_and bool_or count every json_agg jsonb_agg json_object_agg jsonb_object_agg max min string_agg sum stddev stddev_pop stddev_samp variance var_pop var_samp
percentile_cont percentile_disc mode
row_number rank dense_rank percent_rank cume_dist ntile lag lead first_value last_value nth_value
lower upper length char_length character_length octet_length bit_length trim btrim ltrim rtrim substring substr left right replace translate split_part concat concat_ws format strpos position reverse repeat lpad rpad starts_with ascii chr encode decode md5
coalesce nullif greatest least cast extract date_part date_trunc date_bin to_char to_date to_timestamp age now transaction_timestamp statement_timestamp clock_timestamp current_date current_time current_timestamp localtime localtimestamp make_date make_time make_timestamp make_timestamptz make_interval timezone isfinite
json_typeof jsonb_typeof json_array_length jsonb_array_length json_extract_path json_extract_path_text jsonb_extract_path jsonb_extract_path_text json_object_keys jsonb_object_keys json_each json_each_text jsonb_each jsonb_each_text json_array_elements json_array_elements_text jsonb_array_elements jsonb_array_elements_text json_build_object jsonb_build_object json_build_array jsonb_build_array to_json to_jsonb jsonb_path_query jsonb_path_query_array jsonb_path_query_first jsonb_path_exists jsonb_path_match jsonb_pretty jsonb_strip_nulls
array_length array_lower array_upper array_ndims array_dims cardinality unnest array_position array_positions array_to_string string_to_array generate_series generate_subscripts
regexp_match regexp_matches regexp_replace regexp_split_to_array regexp_split_to_table
current_database current_schema current_schemas current_user session_user current_setting version pg_typeof pg_size_pretty pg_column_size pg_table_size pg_indexes_size pg_total_relation_size pg_relation_size pg_get_indexdef pg_get_constraintdef pg_get_viewdef pg_get_expr has_database_privilege has_schema_privilege has_table_privilege has_column_privilege has_function_privilege pg_has_role
int int2 int4 int8 smallint integer bigint decimal numeric real float float4 float8 double varchar character char text boolean bool date time timestamp timestamptz timetz interval bytea json jsonb uuid inet cidr macaddr bit varbit`)

// syntaxParens are words that may come before "(" anywhere: words PostgreSQL never accepts as
// function names.
var syntaxParens = wordSet(`as in exists any all some grouping values select distinct not and or when then else case on using lateral
from where between limit offset union except intersect array row`)

// afterCall are words PostgreSQL also accepts as function names; they are grammar only right after
// a call's ")": count(*) FILTER (...), percentile_cont(0.5) WITHIN GROUP (...), rank() OVER (...).
var afterCall = wordSet("filter within over")

// groupingWords are ROLLUP and CUBE, grammar only where a GROUP BY element can start.
var groupingWords = wordSet("rollup cube")

// clauseEnds close a GROUP BY list at the same parenthesis depth.
var clauseEnds = wordSet("having window order limit offset fetch for union except intersect")

// contextParens are words PostgreSQL also accepts as function names, so they count as syntax only
// right after the words that make them grammar.
var contextParens = map[string]map[string]bool{
	"by":           wordSet("order group partition"),
	"materialized": wordSet("as"),
	"sets":         wordSet("grouping"),
	"group":        wordSet("within"),
}

// joinModifiers may come right before JOIN.
var joinModifiers = wordSet("left right full inner outer cross natural")

// nonAlias are words that cannot be a table name or alias before JOIN: PostgreSQL's reserved and
// type/function-name keywords, plus keywords an expression can directly follow (ORDER BY, ESCAPE,
// AT TIME ZONE, FETCH FIRST, BETWEEN and the like), where "join(" would be a function call.
var nonAlias = wordSet(`by escape zone first next between interval local time at row rows preceding following unbounded current exclude ties others nulls last ordinality over filter within materialized sets uescape
all analyse analyze and any array as asc asymmetric both case cast check collate column constraint create current_catalog current_date current_role current_time current_timestamp current_user default deferrable desc distinct do else end except false fetch for foreign from grant group having in initially intersect into lateral leading limit localtime localtimestamp not null offset on only or order placing primary references returning select session_user some symmetric system_user table then to trailing true union unique user using variadic when where window with
authorization binary collation concurrently current_schema freeze ilike is isnull join like notnull overlaps similar tablesample verbose`)

var forbidden = wordSet(`insert update delete merge create alter drop truncate grant revoke vacuum analyze analyse explain copy call do begin start commit rollback savepoint release set reset show discard prepare execute deallocate listen unlisten notify refresh reindex cluster checkpoint security label comment lock into returning operator tablesample`)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

type tokenKind int

const (
	tokLiteral tokenKind = iota
	tokQuoted
	tokWord
	tokNumber
	tokParameter
	tokSymbol
)

type token struct {
	kind  tokenKind
	value string
	pos   int
}

var (
	dollarTag  = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$`)
	wordRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]*`)
	numberRe   = regexp.MustCompile(`^(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?`)
	paramRe    = regexp.MustCompile(`^\$[1-9][0-9]*`)
	operatorRe = regexp.MustCompile(`^(?:::|->>|->|#>>|#>|@>|<@|\?\||\?&|\|\||<=|>=|<>|!=|!~\*|!~|~\*|[-+*/%=<>~?^|&])`)
)

func rejectInput(msg string) error { return werr.Input(msg) }

// lex tokenizes SQL the way 2.0.1's lexSQL does, with PostgreSQL's own rules for where a "--"
// comment ends (\n or \r) and for string literals continued across a newline.
func lex(sql string) ([]token, error) {
	if strings.TrimFunc(sql, jsv.IsSpace) == "" {
		return nil, rejectInput("SQL file is empty.")
	}
	if strings.ContainsRune(sql, 0) {
		return nil, rejectInput("SQL text must not contain NUL characters.")
	}
	var tokens []token
	i := 0
	for i < len(sql) {
		rest := sql[i:]
		switch {
		// PostgreSQL's whitespace only. Other Unicode spaces would be part of a name to PostgreSQL,
		// so they fall through and are refused as unsupported tokens.
		case strings.IndexByte(" \t\n\r\f\v", sql[i]) >= 0:
			i++
			continue
		case strings.HasPrefix(rest, "--"):
			end := strings.IndexAny(sql[i+2:], "\n\r")
			if end < 0 {
				i = len(sql)
			} else {
				i += 2 + end
			}
			continue
		case strings.HasPrefix(rest, "/*"):
			depth := 1
			i += 2
			for i < len(sql) && depth > 0 {
				switch {
				case strings.HasPrefix(sql[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(sql[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
			}
			if depth > 0 {
				return nil, rejectInput("Unclosed SQL comment.")
			}
			continue
		}
		if tag := dollarTag.FindString(rest); tag != "" {
			end := strings.Index(sql[i+len(tag):], tag)
			if end < 0 {
				return nil, rejectInput("Unclosed SQL dollar string.")
			}
			tokens = append(tokens, token{tokLiteral, "", i})
			i += len(tag) + end + len(tag)
			continue
		}
		c := sql[i]
		escaped := (c == 'e' || c == 'E') && i+1 < len(sql) && sql[i+1] == '\''
		if c == '\'' || escaped {
			start := i
			if escaped {
				i++
			}
			i++
			for {
				closed := false
				for i < len(sql) {
					if escaped && sql[i] == '\\' {
						i += 2
						continue
					}
					if sql[i] == '\'' {
						if i+1 < len(sql) && sql[i+1] == '\'' {
							i += 2
							continue
						}
						i++
						closed = true
						break
					}
					i++
				}
				if !closed {
					return nil, rejectInput("Unclosed SQL string.")
				}
				next, ok := continuation(sql, i)
				if !ok {
					break
				}
				i = next
			}
			tokens = append(tokens, token{tokLiteral, "", start})
			continue
		}
		if c == '"' {
			start := i
			i++
			var value strings.Builder
			closed := false
			for i < len(sql) {
				if sql[i] == '"' {
					if i+1 < len(sql) && sql[i+1] == '"' {
						value.WriteByte('"')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				value.WriteByte(sql[i])
				i++
			}
			if !closed {
				return nil, rejectInput("Unclosed quoted SQL identifier.")
			}
			tokens = append(tokens, token{tokQuoted, value.String(), start})
			continue
		}
		if w := wordRe.FindString(rest); w != "" {
			tokens = append(tokens, token{tokWord, strings.ToLower(w), i})
			i += len(w)
			continue
		}
		if n := numberRe.FindString(rest); n != "" {
			tokens = append(tokens, token{tokNumber, n, i})
			i += len(n)
			continue
		}
		if p := paramRe.FindString(rest); p != "" {
			tokens = append(tokens, token{tokParameter, p, i})
			i += len(p)
			continue
		}
		if op := operatorRe.FindString(rest); op != "" {
			tokens = append(tokens, token{tokSymbol, op, i})
			i += len(op)
			continue
		}
		if !strings.ContainsRune("(),.;[]:", rune(c)) {
			return nil, rejectInput("Unsupported SQL token. Use reviewed SELECT syntax and ASCII unquoted identifiers.")
		}
		tokens = append(tokens, token{tokSymbol, string(c), i})
		i++
	}
	return tokens, nil
}

// continuation follows PostgreSQL's quotecontinue rule (scan.l): after a closing quote, whitespace
// that contains a newline (with -- comments allowed) and another quote continue the same literal.
// It returns the position just after that quote.
func continuation(sql string, i int) (int, bool) {
	k := i
	for k < len(sql) {
		switch {
		case sql[k] == ' ' || sql[k] == '\t' || sql[k] == '\f':
			k++
		case strings.HasPrefix(sql[k:], "--"):
			e := strings.IndexAny(sql[k:], "\n\r")
			if e < 0 {
				return 0, false
			}
			k += e
		default:
			goto newline
		}
	}
newline:
	if k >= len(sql) || (sql[k] != '\n' && sql[k] != '\r') {
		return 0, false
	}
	k++
	for k < len(sql) {
		switch {
		case strings.IndexByte(" \t\n\r\f\v", sql[k]) >= 0:
			k++
		case strings.HasPrefix(sql[k:], "--"):
			e := strings.IndexAny(sql[k:], "\n\r")
			if e < 0 {
				return 0, false
			}
			k += e + 1
		default:
			if sql[k] == '\'' {
				return k + 1, true
			}
			return 0, false
		}
	}
	return 0, false
}

func sqlRejected(msg string) error { return werr.New("SQL_REJECTED", msg) }

func unsupportedFunction(msg string) error { return werr.New("UNSUPPORTED_FUNCTION", msg) }

// Guard accepts one reviewed read statement and returns it without a trailing semicolon.
func Guard(sql string) (string, error) {
	tokens, err := lex(sql)
	if err != nil {
		return "", err
	}
	first := 0
	for first < len(tokens) && tokens[first].kind == tokSymbol && tokens[first].value == "(" {
		first++
	}
	if first >= len(tokens) || tokens[first].kind != tokWord || (tokens[first].value != "select" && tokens[first].value != "with") {
		return "", sqlRejected("Only SELECT or WITH read statements are supported.")
	}
	var semis []int
	for i, t := range tokens {
		if t.kind == tokSymbol && t.value == ";" {
			semis = append(semis, i)
		}
	}
	if !(len(semis) == 0 || len(semis) == 1 && semis[0] == len(tokens)-1) {
		return "", sqlRejected("Only one SQL statement is allowed.")
	}
	grouping := groupingPositions(tokens)
	depth := 0
	for i, t := range tokens {
		if t.value == "(" && t.kind == tokSymbol {
			depth++
		}
		if t.value == ")" && t.kind == tokSymbol {
			depth--
			if depth < 0 {
				return "", sqlRejected("Unbalanced SQL parentheses.")
			}
		}
		if t.kind == tokWord {
			if forbidden[t.value] {
				return "", sqlRejected("SQL contains an unsupported write, session, administrative or execution clause.")
			}
			if t.value == "for" && i+1 < len(tokens) {
				switch tokens[i+1].value {
				case "share", "key", "no", "update":
					return "", sqlRejected("SQL locking clauses are unsupported.")
				}
			}
		}
		if i+1 >= len(tokens) || tokens[i+1].kind != tokSymbol || tokens[i+1].value != "(" || (t.kind != tokWord && t.kind != tokQuoted) {
			continue
		}
		if t.kind == tokQuoted {
			return "", unsupportedFunction("Quoted function calls are unsupported. Use a reviewed unquoted built-in.")
		}
		qualified := i > 0 && tokens[i-1].kind == tokSymbol && tokens[i-1].value == "."
		if qualified && !(i >= 2 && tokens[i-2].kind == tokWord && tokens[i-2].value == "pg_catalog" && !(i >= 3 && tokens[i-3].value == ".")) {
			return "", unsupportedFunction("Only reviewed pg_catalog-qualified functions are supported.")
		}
		if !qualified && (syntaxParens[t.value] || grammarWord(tokens, i) || groupingWords[t.value] && grouping[i]) {
			continue
		}
		if !Functions[t.value] {
			return "", unsupportedFunction("Function is outside the reviewed built-in allowlist. Use supported SQL or report the missing read capability; no bypass is available.")
		}
	}
	if depth != 0 {
		return "", sqlRejected("Unbalanced SQL parentheses.")
	}
	if len(semis) == 1 {
		return sql[:tokens[semis[0]].pos], nil
	}
	return sql, nil
}

// grammarWord reports a keyword that PostgreSQL also accepts as a function name, standing where
// only its grammatical meaning is possible.
func grammarWord(tokens []token, i int) bool {
	var prev *token
	if i > 0 {
		prev = &tokens[i-1]
	}
	word := tokens[i].value
	if afterCall[word] {
		// Only after the ")" of a call: count(*) FILTER, percentile_cont(.5) WITHIN GROUP, rank() OVER,
		// or after a FILTER (...) / WITHIN GROUP (...) that itself followed a call.
		opener := callBefore(tokens, i-1)
		return opener != "" && (Functions[opener] || opener == "filter" || opener == "group")
	}
	if word == "materialized" && prev != nil && prev.kind == tokWord && prev.value == "not" {
		return i >= 2 && tokens[i-2].kind == tokWord && tokens[i-2].value == "as"
	}
	if after, ok := contextParens[word]; ok {
		return prev != nil && prev.kind == tokWord && after[prev.value]
	}
	if word == "join" && prev != nil {
		switch prev.kind {
		case tokSymbol:
			// After ")" only when it closes a table expression: a subquery or join group in FROM, a
			// table function, or a USING/ON join condition. DISTINCT ON (...) is followed by the select list.
			if prev.value != ")" {
				return false
			}
			open := matchingOpen(tokens, i-1)
			if open <= 0 {
				return false
			}
			before := tokens[open-1]
			if before.kind == tokSymbol {
				return before.value == "(" || before.value == ","
			}
			if before.kind != tokWord {
				return false
			}
			if before.value == "on" {
				return !(open >= 2 && tokens[open-2].kind == tokWord && tokens[open-2].value == "distinct")
			}
			return tableOpeners[before.value] || Functions[before.value]
		case tokQuoted:
			return true
		case tokWord:
			return joinModifiers[prev.value] || !nonAlias[prev.value]
		}
	}
	return false
}

// tableOpeners are words after which "(" starts a table expression or a join condition.
var tableOpeners = wordSet("from join lateral using on")

// matchingOpen returns the index of the "(" that the ")" at close matches, or -1.
func matchingOpen(tokens []token, close int) int {
	depth := 0
	for j := close; j >= 0; j-- {
		if tokens[j].kind != tokSymbol {
			continue
		}
		switch tokens[j].value {
		case ")":
			depth++
		case "(":
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// callBefore returns the word whose call ends with the ")" at close (for "count(*)" it is "count"),
// or "" when that parenthesis does not belong to a word.
func callBefore(tokens []token, close int) string {
	if close < 0 || tokens[close].kind != tokSymbol || tokens[close].value != ")" {
		return ""
	}
	open := matchingOpen(tokens, close)
	if open <= 0 || tokens[open-1].kind != tokWord {
		return ""
	}
	return tokens[open-1].value
}

// groupingPositions marks tokens where a GROUP BY element (and so ROLLUP or CUBE) can start: right
// after GROUP BY, after a comma at the GROUP BY list's own depth, or first or after a comma directly
// inside GROUPING SETS (...). A comma or parenthesis inside any other call or expression does not count.
func groupingPositions(tokens []token) []bool {
	marks := make([]bool, len(tokens))
	var parens []bool // true for a parenthesis opened by GROUPING SETS
	var groupBy []int // depths with an open GROUP BY list
	isWord := func(i int, w string) bool { return i >= 0 && tokens[i].kind == tokWord && tokens[i].value == w }
	isSym := func(i int, s string) bool { return i >= 0 && tokens[i].kind == tokSymbol && tokens[i].value == s }
	for i, t := range tokens {
		depth := len(parens)
		if t.kind == tokWord && clauseEnds[t.value] || isSym(i, ";") {
			for len(groupBy) > 0 && groupBy[len(groupBy)-1] >= depth {
				groupBy = groupBy[:len(groupBy)-1]
			}
		}
		if len(groupBy) > 0 {
			top := groupBy[len(groupBy)-1]
			insideSets := depth > 0 && parens[depth-1] && depth-1 >= top
			switch {
			case isWord(i-1, "by") && isWord(i-2, "group"):
				marks[i] = true
			case isSym(i-1, ","):
				marks[i] = depth == top || insideSets
			case isSym(i-1, "("):
				marks[i] = insideSets
			}
		}
		switch {
		case isWord(i, "by") && isWord(i-1, "group"):
			groupBy = append(groupBy, depth)
		case isSym(i, "("), isSym(i, "["):
			parens = append(parens, isSym(i, "(") && isWord(i-1, "sets"))
		case (isSym(i, ")") || isSym(i, "]")) && len(parens) > 0:
			parens = parens[:len(parens)-1]
			for len(groupBy) > 0 && groupBy[len(groupBy)-1] > len(parens) {
				groupBy = groupBy[:len(groupBy)-1]
			}
		}
	}
	return marks
}
