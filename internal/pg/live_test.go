package pg

import (
	"context"
	"net/url"
	"os"
	"strconv"
	"testing"

	"github.com/KingPin-1/db-work/internal/config"
)

// TestZeroParameterSingleStatement shows caller SQL goes through the extended protocol even without
// parameters, so the server itself refuses a second statement. Needs scripts/fixtures.sh.
func TestZeroParameterSingleStatement(t *testing.T) {
	raw := os.Getenv("FIXTURE_PG_URI")
	if raw == "" {
		t.Skip("needs scripts/fixtures.sh")
	}
	u, _ := url.Parse(raw)
	port, _ := strconv.Atoi(u.Port())
	pass, _ := u.User.Password()
	env := &config.Env{File: map[string]string{"U": u.User.Username(), "P": pass}}
	conn, err := connect(context.Background(), &config.Connection{Engine: "postgres", Host: u.Hostname(), Port: port, UserEnv: "U", PasswordEnv: "P"}, &config.Target{Database: "postgres"}, env)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := exec(context.Background(), conn, "SELECT 1; SELECT 2", nil); err == nil {
		t.Fatal("two statements ran through ExecParams")
	}
	res, err := exec(context.Background(), conn, "SELECT current_setting('default_transaction_read_only'), current_setting('application_name')", nil)
	if err != nil || string(res.rows[0][0]) != "on" || string(res.rows[0][1]) != "db-work" {
		t.Fatalf("startup settings: %v %v", res, err)
	}
}
