package pg

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KingPin-1/db-work/internal/werr"
)

type corpusCase struct {
	SQL     string `json:"sql"`
	V3      string `json:"v3"`
	Differs string `json:"differs"`
}

func TestGuardCorpus(t *testing.T) {
	data, err := os.ReadFile("../../spec/guard/sql.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []corpusCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		_, err := Guard(c.SQL)
		got := "ok"
		if err != nil {
			got = err.(*werr.Error).Code
		}
		if got != c.V3 {
			t.Errorf("%q: got %s, want %s (differs:%s) %v", c.SQL, got, c.V3, c.Differs, err)
		}
	}
	if len(cases) < 150 {
		t.Fatalf("corpus has %d cases", len(cases))
	}
}

// TestLexerBoundaries checks where literals end for PostgreSQL's comment and continuation rules.
func TestLexerBoundaries(t *testing.T) {
	cases := []struct {
		sql   string
		kinds string
	}{
		{"SELECT 1 --\r, 2", "w n , n"},
		{"SELECT 1 -- c\n, 2", "w n , n"},
		{"SELECT E'x'\n'\\' ' , 2 --'", "w l , n"},
		{"SELECT E'x' -- c\n'\\' ' , 2 --'", "w l , n"},
		{"SELECT E'x'\n  -- c\n'\\' ' , 2 --'", "w l , n"},
		{"SELECT E'x'\r'\\' ' , 2 --'", "w l , n"},
		{"SELECT E'x' '\\' ' , 2 --'", "w l l l"},
		{"SELECT E'x' /* c */\n'\\' ' , 2 --'", "w l l l"},
		{"SELECT 'a'\n'b' , 'c'", "w l , l"},
		{"SELECT 'a' -- c", "w l"},
		{"SELECT $$x$$ , $t$y$t$", "w l , l"},
		{"SELECT \"a\"\"b\" , e.id", "w q , w . w"},
	}
	short := map[tokenKind]string{tokLiteral: "l", tokQuoted: "q", tokWord: "w", tokNumber: "n", tokParameter: "p"}
	for _, c := range cases {
		tokens, err := lex(c.sql)
		if err != nil {
			t.Fatalf("%q: %v", c.sql, err)
		}
		var kinds []string
		for _, tok := range tokens {
			k := short[tok.kind]
			if tok.kind == tokSymbol {
				k = tok.value
			}
			kinds = append(kinds, k)
		}
		if got := strings.Join(kinds, " "); got != c.kinds {
			t.Errorf("%q: tokens %q, want %q", c.sql, got, c.kinds)
		}
	}
}

func TestGuardStripsTrailingSemicolon(t *testing.T) {
	for in, want := range map[string]string{"SELECT 1;": "SELECT 1", "SELECT 1 ; -- end": "SELECT 1 ", "SELECT ';'": "SELECT ';'"} {
		got, err := Guard(in)
		if err != nil || got != want {
			t.Errorf("Guard(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func FuzzLex(f *testing.F) {
	for _, s := range []string{"SELECT 1", "SELECT E'x'\n'\\' ' , pg_sleep(1) --'", "SELECT $a$ $a$", "SELECT /* /* */ */ 1", "(SELECT 1) UNION (SELECT 2);", "SELECT \"x\"\"y\"(1)"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		stmt, err := Guard(sql)
		if err != nil {
			return
		}
		if strings.ContainsRune(stmt, 0) {
			t.Fatal("accepted a NUL byte")
		}
		// An accepted statement stays accepted once its trailing semicolon is cut.
		if again, err := Guard(stmt); err != nil || again != stmt {
			t.Fatalf("Guard is not stable for %q: %q %v", sql, again, err)
		}
		tokens, _ := lex(stmt)
		grouping := groupingPositions(tokens)
		for i, tok := range tokens {
			if tok.kind == tokWord && forbidden[tok.value] {
				t.Fatalf("accepted forbidden word %q in %q", tok.value, sql)
			}
			if i+1 < len(tokens) && tokens[i+1].value == "(" && tokens[i+1].kind == tokSymbol && tok.kind == tokWord {
				if !Functions[tok.value] && !syntaxParens[tok.value] && !grammarWord(tokens, i) && !(groupingWords[tok.value] && grouping[i]) {
					t.Fatalf("accepted call to %q in %q", tok.value, sql)
				}
			}
		}
	})
}
