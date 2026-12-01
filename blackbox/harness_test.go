//go:build blackbox

// Package blackbox drives a db-work binary (DB_WORK_BIN) from the outside, so the same tests run
// against the 2.0.1 Node build and the v3 Go build. Cases whose expected result differs on purpose
// name the difference with "differs:N" from spec/CONTRACT.md.
package blackbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	binPath     string
	peerBin     string
	binVer      string
	isV3        bool
	repoRoot    string
	issuedPorts sync.Map
)

func TestMain(m *testing.M) {
	binPath = os.Getenv("DB_WORK_BIN")
	if binPath == "" {
		fmt.Fprintln(os.Stderr, "Set DB_WORK_BIN to the db-work binary under test.")
		os.Exit(2)
	}
	// Relative paths are taken from the repository root, where the suite is usually started.
	repoRoot, _ = filepath.Abs("..")
	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(repoRoot, p)
	}
	binPath = resolve(binPath)
	if peer := os.Getenv("DB_WORK_PEER_BIN"); peer != "" {
		peerBin = resolve(peer)
	}
	var err error
	dir, _ := os.MkdirTemp("", "dbw-version-")
	cmd := exec.Command(binPath, "version")
	cmd.Env = baseEnv(dir, 1)
	out, err := cmd.Output()
	os.RemoveAll(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cannot run DB_WORK_BIN version:", err)
		os.Exit(2)
	}
	binVer = strings.TrimSpace(string(out))
	isV3 = strings.HasPrefix(binVer, "3.")
	fmt.Fprintf(os.Stderr, "blackbox: %s reports version %s\n", binPath, binVer)
	os.Exit(m.Run())
}

// baseEnv drops variables that would change db-work's behaviour, so every run is isolated.
func baseEnv(home string, port int) []string {
	var env []string
	for _, kv := range os.Environ() {
		key := kv[:max(0, strings.IndexByte(kv, '='))]
		if strings.HasPrefix(key, "DB_WORK_") || strings.HasPrefix(key, "PG") || key == "NODE_EXTRA_CA_CERTS" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "DB_WORK_HOME="+home, "DB_WORK_PORT="+strconv.Itoa(port))
}

// A service binds its port in a subprocess after the original listener is closed.
func listenTestPort(t testing.TB) *net.TCPListener {
	t.Helper()
	for {
		port := 20000 + rand.IntN(10000)
		if _, used := issuedPorts.LoadOrStore(port, struct{}{}); used {
			continue
		}
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if errors.Is(err, syscall.EADDRINUSE) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
}

func freePort(t testing.TB) int {
	t.Helper()
	l := listenTestPort(t)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

type home struct {
	t     testing.TB
	dir   string
	port  int
	extra []string
	bin   string
}

type homeOpt func(*home)

// withoutRemoteSeed leaves the remote setting unset; the Node build then binds a tunnel address if one exists.
func withoutRemoteSeed() homeOpt { return func(h *home) { h.extra = append(h.extra, "\x00noseed") } }

func withEnv(kv ...string) homeOpt { return func(h *home) { h.extra = append(h.extra, kv...) } }

func withBin(path string) homeOpt { return func(h *home) { h.bin = path } }

func newHome(t testing.TB, opts ...homeOpt) *home {
	t.Helper()
	dir, err := os.MkdirTemp("", "dbw-bb-")
	if err != nil {
		t.Fatal(err)
	}
	h := &home{t: t, dir: dir, port: freePort(t), bin: binPath}
	for _, o := range opts {
		o(h)
	}
	seed := true
	var extra []string
	for _, kv := range h.extra {
		if kv == "\x00noseed" {
			seed = false
		} else {
			extra = append(extra, kv)
		}
	}
	h.extra = extra
	if seed {
		seedRemoteOff(t, dir)
	}
	t.Cleanup(func() {
		h.stop()
		os.RemoveAll(dir)
	})
	return h
}

// seedRemoteOff stores remote_address=off before the first start. 2.0.1 treats a missing setting as
// "follow the tunnel address", which would publish every throwaway test service on the VPN.
func seedRemoteOff(t testing.TB, dir string) {
	script := `import sqlite3,sys
c=sqlite3.connect(sys.argv[1])
c.executescript("CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT); INSERT OR REPLACE INTO settings VALUES ('remote_address','off');")
c.commit()`
	db := filepath.Join(dir, "personal.sqlite")
	out, err := exec.Command("python3", "-I", "-c", script, db).CombinedOutput()
	if err != nil {
		t.Fatalf("seed remote setting: %v %s", err, out)
	}
	os.Chmod(db, 0o600)
}

func (h *home) env(extra ...string) []string {
	env := baseEnv(h.dir, h.port)
	env = append(env, h.extra...)
	return append(env, extra...)
}

func (h *home) url(path string) string { return "http://127.0.0.1:" + strconv.Itoa(h.port) + path }

type runOpts struct {
	stdin   string
	env     []string
	human   bool
	timeout time.Duration
	bin     string
}

type result struct {
	t      testing.TB
	code   int
	stdout string
	stderr string
	env    map[string]any
	raw    map[string]json.RawMessage
}

func (h *home) run(args ...string) *result { return h.runWith(runOpts{}, args...) }

func (h *home) runWith(o runOpts, args ...string) *result {
	h.t.Helper()
	if !o.human {
		args = append(args, "--json")
	}
	if o.timeout == 0 {
		o.timeout = 90 * time.Second
	}
	bin := h.bin
	if o.bin != "" {
		bin = o.bin
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = h.env(o.env...)
	cmd.Dir = h.dir
	cmd.Stdin = strings.NewReader(o.stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	r := &result{t: h.t, stdout: out.String(), stderr: errb.String()}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		h.t.Fatalf("run %v: %v (stderr %s)", args, err, r.stderr)
	}
	if !o.human {
		dec := json.NewDecoder(strings.NewReader(r.stdout))
		dec.UseNumber()
		if err := dec.Decode(&r.env); err != nil {
			h.t.Fatalf("run %v: stdout is not one JSON envelope: %v\nstdout: %s\nstderr: %s", args, err, r.stdout, r.stderr)
		}
		if strings.Count(strings.TrimSpace(r.stdout), "\n") != 0 {
			h.t.Fatalf("run %v: expected exactly one line of JSON, got %q", args, r.stdout)
		}
		json.Unmarshal([]byte(r.stdout), &r.raw)
		okv, _ := r.env["ok"].(bool)
		if okv != (r.code == 0) {
			h.t.Fatalf("run %v: ok=%v but exit status %d", args, okv, r.code)
		}
	}
	return r
}

func (h *home) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.bin, "stop", "--json")
	cmd.Env = h.env()
	cmd.Run()
}

func (r *result) ok() bool { v, _ := r.env["ok"].(bool); return v }

func (r *result) mustOK() *result {
	r.t.Helper()
	if !r.ok() {
		r.t.Fatalf("expected ok, got %s", r.stdout)
	}
	return r
}

func (r *result) errCode() string {
	e, _ := r.env["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func (r *result) errMessage() string {
	e, _ := r.env["error"].(map[string]any)
	s, _ := e["message"].(string)
	return s
}

func (r *result) wantErr(code string, message ...string) *result {
	r.t.Helper()
	if r.ok() || r.errCode() != code {
		r.t.Fatalf("expected error %s, got %s", code, r.stdout)
	}
	if r.code != 1 {
		r.t.Fatalf("expected exit status 1, got %d", r.code)
	}
	if len(message) > 0 && r.errMessage() != message[0] {
		r.t.Fatalf("expected message %q, got %q", message[0], r.errMessage())
	}
	return r
}

func (r *result) rows() []any { v, _ := r.env["rows"].([]any); return v }

func (r *result) row(i int) map[string]any {
	r.t.Helper()
	rows := r.rows()
	if i >= len(rows) {
		r.t.Fatalf("missing row %d in %s", i, r.stdout)
	}
	m, _ := rows[i].(map[string]any)
	return m
}

func (r *result) meta() map[string]any { v, _ := r.env["meta"].(map[string]any); return v }

func (r *result) warnings() []string {
	var out []string
	for _, w := range r.env["warnings"].([]any) {
		out = append(out, w.(string))
	}
	return out
}

func (r *result) rawField(name string) string { return string(r.raw[name]) }

func num(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	}
	return -1
}

// normalized returns stdout with duration_ms set to 0, for byte comparisons of whole envelopes.
func (r *result) normalized() string {
	s := strings.TrimSpace(r.stdout)
	i := strings.Index(s, `"duration_ms":`)
	if i < 0 {
		return s
	}
	j := i + len(`"duration_ms":`)
	k := j
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		k++
	}
	return s[:j] + "0" + s[k:]
}

func writeFile(t testing.TB, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

type httpResult struct {
	status int
	body   map[string]any
	list   []any
	text   string
	header http.Header
}

func (h *home) httpDo(method, path, host, contentType, body string) httpResult {
	h.t.Helper()
	return httpTo(h.t, method, h.url(path), host, contentType, body)
}

func httpTo(t testing.TB, method, url, host, contentType, body string) httpResult {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(resp.Body)
	out := httpResult{status: resp.StatusCode, text: buf.String(), header: resp.Header}
	dec := json.NewDecoder(bytes.NewReader(buf.Bytes()))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) == nil {
		switch x := v.(type) {
		case map[string]any:
			out.body = x
		case []any:
			out.list = x
		}
	}
	return out
}

func (h *home) get(path string) httpResult { return h.httpDo("GET", path, "", "", "") }

func (h *home) post(path string, body any) httpResult {
	return h.httpDo("POST", path, "", "application/json", mustJSON(body))
}

// deadPG is a PostgreSQL URI on a port where nothing listens; a query that passes the guard fails with CONNECTION_FAILED.
const deadPG = "postgres://reader:fixture@127.0.0.1:1/postgres"

// deadMongo fails only after server selection times out, so use it for inputs that are rejected before connecting.
const deadMongo = "mongodb://reader:fixture@127.0.0.1:1/logs"

func (h *home) addTarget(alias, engine, database, uriEnv string) {
	h.t.Helper()
	body := mustJSON(map[string]any{"alias": alias, "engine": engine, "database": database, "environment": "local", "uri_env": uriEnv})
	h.runWith(runOpts{stdin: body}, "target", "add", "--file", "-").mustOK()
}

func requireFixtures(t testing.TB) (pgURI, mongoURI string) {
	t.Helper()
	pgURI, mongoURI = os.Getenv("FIXTURE_PG_URI"), os.Getenv("FIXTURE_MONGO_URI")
	if pgURI == "" || mongoURI == "" {
		t.Skip("needs scripts/fixtures.sh")
	}
	return
}

func dockerExec(t testing.TB, container string, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", append([]string{"exec", "-i", container}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker exec %v: %v %s", args, err, out)
	}
	return string(out)
}

func mongoRoot(t testing.TB, js string) string {
	return dockerExec(t, os.Getenv("FIXTURE_MONGO_CONTAINER"), "", "mongosh", "--quiet", "-u", "root", "-p", "fixture", "--eval", js)
}

// parallelEach runs fn for every item with a bounded number of concurrent CLI calls.
func parallelEach[T any](t *testing.T, items []T, name func(T) string, fn func(*testing.T, T)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, item := range items {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			t.Run(name(item), func(t *testing.T) { fn(t, item) })
		}()
	}
	wg.Wait()
}

// expect picks the 2.0.1 or v3 expectation for a case that differs on purpose.
func expect[T any](v2, v3 T) T {
	if isV3 {
		return v3
	}
	return v2
}
