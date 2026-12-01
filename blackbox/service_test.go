//go:build blackbox

package blackbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestServiceLifecycle(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	var wg sync.WaitGroup
	results := make([]*result, 3)
	for i := range results {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = h.run("status") }()
	}
	wg.Wait()
	first := results[0].mustOK().row(0)
	for _, r := range results[1:] {
		if num(r.mustOK().row(0)["pid"]) != num(first["pid"]) {
			t.Fatalf("concurrent starts gave two services: %v %v", first["pid"], r.row(0)["pid"])
		}
	}
	if first["app"] != "db-work" || first["url"] != h.url("") || first["version"] != binVer || len(first["instance"].(string)) != 64 {
		t.Fatalf("status row: %v", first)
	}
	for path, ctype := range map[string]string{"/": "text/html; charset=utf-8", "/app.js": "text/javascript; charset=utf-8", "/style.css": "text/css; charset=utf-8"} {
		r := h.get(path)
		if r.status != 200 || r.header.Get("Content-Type") != ctype || r.header.Get("X-Frame-Options") != "DENY" || r.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %v", path, r.status, r.header)
		}
		if isV3 && r.header.Get("Content-Security-Policy") == "" {
			t.Fatalf("%s: v3 sends a Content-Security-Policy header", path)
		}
	}
	for _, host := range []string{"evil.example:" + strconv.Itoa(h.port), "127.0.0.1:1", "127.0.0.1", "[::1]:" + strconv.Itoa(h.port)} {
		r := h.httpDo("GET", "/api/status", host, "", "")
		if r.status != 403 || r.text != `{"error":{"code":"FORBIDDEN","message":"Unexpected Host header."}}` {
			t.Fatalf("Host %s: %d %s", host, r.status, r.text)
		}
	}
	if r := h.httpDo("GET", "/api/status", "localhost:"+strconv.Itoa(h.port), "", ""); r.status != 200 {
		t.Fatalf("localhost Host refused: %d", r.status)
	}
	for _, ct := range []string{"text/plain", "application/json; charset=utf-8", ""} {
		r := h.httpDo("POST", "/api/clear", "", ct, "{}")
		if r.status != 400 || errOf(r.body)["code"] != "INVALID_INPUT" || errOf(r.body)["message"] != "Expected JSON." {
			t.Fatalf("content type %q: %d %s", ct, r.status, r.text)
		}
	}
	if r := h.get("/nope"); r.status != 404 || r.text != `{"error":{"message":"Unknown route."}}` {
		t.Fatalf("unknown route: %d %s", r.status, r.text)
	}
	if r := h.post("/api/run", map[string]any{"args": []string{"setup"}}); r.status != 400 || errOf(r.body)["message"] != "Unknown investigation command." {
		t.Fatalf("run setup: %d %s", r.status, r.text)
	}
	info := h.get("/api/info").body
	if info["viewer"] != "local" || info["data_dir"] != h.dir || num(info["history_days"]) != 90 || info["version"] != binVer {
		t.Fatalf("info: %v", info)
	}
	stop := h.run("stop").mustOK()
	if num(stop.row(0)["pid"]) != num(first["pid"]) || stop.row(0)["ok"] != true {
		t.Fatalf("stop row: %s", stop.stdout)
	}
	if again := h.run("stop").mustOK(); again.rawField("rows") != `[{"ok":true,"pid":null}]` {
		t.Fatalf("second stop: %s", again.stdout)
	}
	restarted := h.run("status").mustOK().row(0)
	if num(restarted["pid"]) == num(first["pid"]) {
		t.Fatal("restart kept the old pid")
	}
	if st, err := os.Stat(filepath.Join(h.dir, "personal.sqlite")); err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("personal.sqlite permissions: %v %v", st.Mode(), err)
	}
}

func errOf(body map[string]any) map[string]any { e, _ := body["error"].(map[string]any); return e }

func TestPortInUse(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(h.port))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"app":"x"}`))
	})}
	go srv.Serve(l)
	defer srv.Close()
	h.run("status").wantErr("SERVICE", "Port is in use by another service. Choose DB_WORK_PORT.")
}

// TestRemoteDefault: a home without a saved remote setting. differs:4
func TestRemoteDefault(t *testing.T) {
	t.Parallel()
	if !isV3 && tunnelAddress() != "" {
		t.Skip("2.0.1 would publish this test service on " + tunnelAddress())
	}
	h := newHome(t, withoutRemoteSeed())
	r := h.run("remote", "status").mustOK().row(0)
	if r["enabled"] != expect(true, false) || r["automatic"] != expect(true, false) || r["listening"] != false {
		t.Fatalf("differs:4 remote status: %v", r)
	}
}

func tunnelAddress() string {
	ifaces, _ := net.Interfaces()
	re := regexp.MustCompile(`(?i)^(tun|tap)|openvpn|tap-windows|wintun|data channel offload`)
	for _, iface := range ifaces {
		if !re.MatchString(iface.Name) {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ip, _, _ := net.ParseCIDR(a.String()); ip != nil && ip.To4() != nil {
				return ip.String()
			}
		}
	}
	return ""
}

func TestRemoteCommands(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	r := h.run("remote").mustOK().row(0)
	if r["enabled"] != false || r["address"] != nil || r["url"] != nil {
		t.Fatalf("remote status with saved off: %v", r)
	}
	hr := h.runWith(runOpts{human: true}, "remote", "status")
	if hr.stdout != expect("VPN access is off. Turn it on with: db-work remote on\n", "Access from other computers is off. Turn it on with: db-work remote on\n") {
		t.Fatalf("remote human: %q", hr.stdout)
	}
	h.run("remote", "bogus").wantErr("USAGE", expect("Use db-work remote on [--address IP] | off | status [--json]   (dashboard access over the VPN).", "Use db-work remote on [--address IP] | off | status [--json]   (dashboard access from other computers)."))
	h.run("remote", "on", "--address").wantErr("USAGE", "--address needs an IP address.")
	bad := h.run("remote", "on", "--address", "203.0.113.9").wantErr("INVALID_INPUT")
	if !strings.HasPrefix(bad.errMessage(), "That address is not on this computer. Use one of: ") {
		t.Fatalf("bad address message: %s", bad.errMessage())
	}
	if h.get("/api/remote").body["enabled"] != false {
		t.Fatal("GET /api/remote")
	}
}

// TestRemoteListener turns on the remote listener on the docker0 bridge address, which only this
// computer and its containers can reach.
func TestRemoteListener(t *testing.T) {
	t.Parallel()
	addr := interfaceAddress("docker0")
	if addr == "" {
		t.Skip("docker0 is not running; start the suite through scripts/fixtures.sh")
	}
	h := newHome(t, withEnv("BB_PG="+deadPG))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")
	on := h.run("remote", "on", "--address", addr).mustOK().row(0)
	if on["listening"] != true || on["automatic"] != false || on["address"] != addr || on["url"] != "http://"+addr+":"+strconv.Itoa(h.port) {
		t.Fatalf("remote on: %v", on)
	}
	base := "http://" + addr + ":" + strconv.Itoa(h.port)
	get := func(path, host string) httpResult { return httpTo(t, "GET", base+path, host, "", "") }
	post := func(path string, body any) httpResult {
		return httpTo(t, "POST", base+path, "", "application/json", mustJSON(body))
	}
	if r := get("/api/info", ""); r.status != 200 || r.body["viewer"] != "remote" {
		t.Fatalf("remote info: %d %s", r.status, r.text)
	}
	if r := get("/api/status", "127.0.0.1:"+strconv.Itoa(h.port)); r.status != 403 {
		t.Fatalf("remote listener accepted a loopback Host: %d", r.status)
	}
	if r := get("/", ""); r.status != 200 {
		t.Fatalf("remote dashboard page: %d", r.status)
	}
	localOnly := `{"ok":false,"error":{"code":"FORBIDDEN","message":"This action is only available on the computer running db-work.","error_class":"Error"}}`
	for _, path := range []string{"/api/keys", "/api/remote"} {
		if r := get(path, ""); r.status != 403 || r.text != localOnly {
			t.Fatalf("remote GET %s: %d %s", path, r.status, r.text)
		}
	}
	for _, path := range []string{"/api/export", "/api/clear", "/api/stop", "/api/remote"} {
		if r := post(path, map[string]any{"action": "off"}); r.status != 403 || r.text != localOnly {
			t.Fatalf("remote POST %s: %d %s", path, r.status, r.text)
		}
	}
	onlyDoctor := "Only connection tests are available from other computers."
	for _, body := range []map[string]any{
		{"args": []string{"targets"}},
		{"args": []string{"doctor", "pg"}, "env": map[string]string{}},
		{"args": []string{"doctor", "pg"}, "stdin": ""},
		{"args": []string{"sql", "pg", "--file", "/etc/hostname"}},
	} {
		if r := post("/api/run", body); r.status != 403 || errOf(r.body)["message"] != onlyDoctor {
			t.Fatalf("remote run %v: %d %s", body, r.status, r.text)
		}
	}
	if r := post("/api/run", map[string]any{"args": []string{"doctor", "pg"}}); r.status != 200 || errOf(r.body)["code"] != "CONNECTION_FAILED" {
		t.Fatalf("remote doctor: %d %s", r.status, r.text)
	}
	envKey := post("/api/targets", map[string]any{"alias": "r", "engine": "postgres", "database": "d", "environment": "local", "uri_env": "BB_PG"})
	if envKey.status != 403 || errOf(envKey.body)["message"] != "Remote browsers can add connections with a URI only. Use an environment variable on the computer running db-work." {
		t.Fatalf("remote env-key save: %d %s", envKey.status, envKey.text)
	}
	cert := post("/api/targets/test", map[string]any{"engine": "postgres", "database": "d", "uri": "postgres://u:p@127.0.0.1:1/d?sslcert=/etc/passwd"})
	if cert.status != 403 || errOf(cert.body)["message"] != "The URI option sslcert is only accepted on the computer running db-work." {
		t.Fatalf("remote sslcert: %d %s", cert.status, cert.text)
	}
	targets := get("/api/targets", "")
	if targets.status != 200 || len(targets.list) != 1 {
		t.Fatalf("remote targets: %s", targets.text)
	}
	// Remote viewers keep 2.0.1's management rights: disable is allowed.
	if r := post("/api/targets/disable", map[string]any{"alias": "pg", "disabled": true}); r.status != 200 || r.body["disabled"] != true {
		t.Fatalf("remote disable: %d %s", r.status, r.text)
	}
	h.run("remote", "off").mustOK()
	client := &netDialer{}
	if client.reachable(addr + ":" + strconv.Itoa(h.port)) {
		t.Fatal("remote listener still accepts connections after remote off")
	}
}

type netDialer struct{}

func (netDialer) reachable(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// interfaceAddress returns the IPv4 address of an interface that is up and running; 2.0.1 lists no others.
// docker0 runs only while a container uses the default bridge, as the fixtures do.
func interfaceAddress(name string) string {
	iface, err := net.InterfaceByName(name)
	if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 {
		return ""
	}
	addrs, _ := iface.Addrs()
	for _, a := range addrs {
		if ip, _, _ := net.ParseCIDR(a.String()); ip != nil && ip.To4() != nil {
			return ip.String()
		}
	}
	return ""
}

func TestTargetsImportExportDisable(t *testing.T) {
	t.Parallel()
	h := newHome(t, withEnv("BB_X="+deadPG, "BB_Y=postgres://u:p@127.0.0.1:1/y?sslmode=require"))
	add := func(body string) *result { return h.runWith(runOpts{stdin: body}, "target", "add", "--file", "-") }
	r := add(`{"alias":"x","engine":"postgres","database":"d1","environment":"preprod","uri_env":"BB_X"}`).mustOK()
	if r.rawField("rows") != `[{"alias":"x","database":"d1","environment":"production","engine":"postgres"}]` {
		t.Fatalf("target add: %s", r.rawField("rows"))
	}
	add(`{"alias":"x","engine":"postgres","database":"d1","environment":"local","uri_env":"BB_X"}`).wantErr("INVALID_INPUT", "Alias already exists. Use edit to change it.")
	h.runWith(runOpts{stdin: `{"alias":"nope","engine":"postgres","database":"d","environment":"local","uri_env":"BB_X"}`}, "target", "edit", "--file", "-").wantErr("INVALID_INPUT", "Target no longer exists.")
	add(`[]`).wantErr("INVALID_INPUT", "Target file must contain one JSON object.")
	add(`{"alias":"r","engine":"postgres","database":"d","environment":"local","uri_env":"DB_WORK_URI_abc"}`).wantErr("INVALID_INPUT", "That environment variable name is reserved by db-work.")
	add(`{"alias":" ","engine":"postgres","database":"d","environment":"local","uri_env":"BB_X"}`).wantErr("INVALID_INPUT", "Enter a target alias.")
	add(`{"alias":"m","engine":"mongo","database":"d","environment":"local","uri":"postgres://x"}`).wantErr("INVALID_INPUT", "URI must match the selected engine.")
	add(`{"alias":"e","engine":"postgres","database":"d","environment":"staging","uri_env":"BB_X"}`).wantErr("CONFIG_ERROR", "Invalid target environment. Use production, beta or local.")
	h.run("target", "add").wantErr("INVALID_INPUT", "Use db-work target add|edit --file PATH [--json].")
	add(`{"alias":"y","engine":"postgres","database":"d2","environment":"beta","uri_env":"BB_Y"}`).mustOK()
	// Edit runs a connection check first, so a dead target cannot be edited.
	h.runWith(runOpts{stdin: `{"alias":"y","engine":"postgres","database":"d3","environment":"beta","uri_env":"BB_Y"}`}, "target", "edit", "--file", "-").wantErr("CONNECTION_FAILED")

	keys := h.get("/api/keys")
	if mustJSON(keys.list) != `["BB_X","BB_Y"]` {
		t.Fatalf("keys: %s", keys.text)
	}
	if k := h.get("/api/keys?alias=y"); mustJSON(k.list) != `["BB_Y"]` {
		t.Fatalf("keys for y: %s", k.text)
	}
	if r := h.post("/api/targets/disable", map[string]any{"alias": "x", "disabled": true}); r.status != 200 || r.text != `{"alias":"x","disabled":true}` {
		t.Fatalf("disable: %s", r.text)
	}
	if r := h.post("/api/targets/disable", map[string]any{"alias": "zz", "disabled": true}); r.status != 400 || errOf(r.body)["code"] != "UNKNOWN_TARGET" {
		t.Fatalf("disable unknown: %s", r.text)
	}
	if tr := h.run("targets").mustOK(); tr.rawField("rows") != `[{"alias":"y","engine":"postgres","database":"d2","environment":"beta","shared_with":[]}]` {
		t.Fatalf("targets hides disabled: %s", tr.rawField("rows"))
	}
	h.run("doctor", "x").wantErr("TARGET_DISABLED", "This connection is disabled. Enable it on the db-work Connections page to use it.")
	view := h.get("/api/targets").list
	if len(view) != 2 {
		t.Fatalf("targets view: %v", view)
	}
	vx := view[0].(map[string]any)
	if vx["alias"] != "x" || vx["disabled"] != true || vx["source"] != "dashboard" || vx["credential"] != "env" || vx["env_key"] != "BB_X" || vx["credential_set"] != true || vx["host"] != "127.0.0.1:1" || vx["project"] != "other" {
		t.Fatalf("targets view x: %v", vx)
	}

	exportPath := filepath.Join(h.dir, "export.json")
	ex := h.run("export", "--file", exportPath).mustOK().row(0)
	// The CLI sends only the credentials of enabled targets, so a disabled env-key target exports without one.
	if ex["file"] != exportPath || num(ex["exported"]) != 2 || mustJSON(ex["without_credentials"]) != `["x"]` {
		t.Fatalf("export: %v", ex)
	}
	var file struct {
		Export  int              `json:"db_work_export"`
		Targets []map[string]any `json:"targets"`
	}
	data, _ := os.ReadFile(exportPath)
	json.Unmarshal(data, &file)
	if file.Export != 1 || len(file.Targets) != 2 || file.Targets[0]["uri_env"] != "BB_X" || file.Targets[0]["disabled"] != true || file.Targets[1]["uri"] != "postgres://u:p@127.0.0.1:1/y?sslmode=require" {
		t.Fatalf("export file: %s", data)
	}
	if st, _ := os.Stat(exportPath); st.Mode().Perm() != 0o600 {
		t.Fatalf("export file mode %v", st.Mode())
	}
	h.run("export", "--file", exportPath).wantErr("INPUT_FILE", "File already exists. Choose a new path.")
	h.run("export").wantErr("USAGE", "Use db-work export --file PATH [--json]   (writes connection URIs in plain text).")
	missing := h.runWith(runOpts{env: []string{"BB_Y="}}, "export", "--file", filepath.Join(h.dir, "e2.json")).mustOK().row(0)
	if mustJSON(missing["without_credentials"]) != `["x","y"]` {
		t.Fatalf("export without credentials: %v", missing)
	}

	imp := func(body string, replace bool) *result {
		p := writeFile(t, h.dir, "import.json", body)
		args := []string{"import", "--file", p}
		if replace {
			args = append(args, "--replace")
		}
		return h.run(args...)
	}
	skipped := imp(`{"db_work_export":1,"targets":[{"alias":"x","engine":"postgres","database":"d9","environment":"local","uri_env":"BB_X"}]}`, false).mustOK()
	if skipped.rawField("rows") != `[{"alias":"x","result":"skipped","message":"Alias already exists."}]` {
		t.Fatalf("import skip: %s", skipped.rawField("rows"))
	}
	replaced := imp(`{"db_work_export":1,"targets":[{"alias":"x","engine":"postgres","database":"d9","environment":"local","uri_env":"BB_X"},{"alias":"n","engine":"postgres","database":"d","environment":"local","uri_env":"BB_N","disabled":true},{"alias":"bad","engine":"postgres","database":"d","environment":"local"},{"alias":"u","engine":"postgres","database":"d","environment":"local","uri":"`+deadPG+`","extra":1}]}`, true).mustOK()
	if replaced.rawField("rows") != `[{"alias":"x","result":"replaced","needs_env":"BB_X"},{"alias":"n","result":"imported","needs_env":"BB_N"},{"alias":"bad","result":"failed","message":"Imported target has no URI or environment variable."},{"alias":"u","result":"failed","message":"imported target has unsupported keys. Allowed: alias, engine, database, environment, uri, uri_env, disabled."}]` {
		t.Fatalf("import replace: %s", replaced.rawField("rows"))
	}
	disabled := map[string]bool{}
	for _, v := range h.get("/api/targets").list {
		m := v.(map[string]any)
		disabled[m["alias"].(string)] = m["disabled"].(bool)
	}
	// differs:3: CLI import --replace keeps a disabled target disabled.
	if disabled["x"] != expect(false, true) || !disabled["n"] {
		t.Fatalf("differs:3 disabled after import --replace: %v", disabled)
	}
	imp(`{"targets":[]}`, false).wantErr("INVALID_INPUT", "This is not a db-work connections file.")
	h.run("import").wantErr("USAGE", "Use db-work import --file PATH [--replace] [--json].")

	hist := h.run("history").mustOK().row(0)
	stats := hist["stats"].(map[string]any)
	if num(stats["calls"]) < 2 || num(stats["failures"]) < 1 {
		t.Fatalf("history stats: %v", stats)
	}
	if strings.Contains(h.get("/api/history").text, "127.0.0.1:1") {
		t.Fatal("history must not hold connection details")
	}
	if r := h.post("/api/clear", map[string]any{}); r.text != `{"ok":true}` {
		t.Fatalf("clear: %s", r.text)
	}
	if num(h.get("/api/history").body["stats"].(map[string]any)["calls"]) != 0 {
		t.Fatal("history not cleared")
	}
	if sn := h.get("/api/agent-snippet").body["snippet"].(string); !strings.Contains(sn, "db-work guide") {
		t.Fatalf("agent snippet: %q", sn)
	}
	if st := h.get("/api/stats?range=7d").body; st["range"] != "7d" || len(st["buckets"].([]any)) != 7 {
		t.Fatalf("stats: %v", st)
	}
	if r := h.get("/api/stats?range=1y"); r.status != 400 || errOf(r.body)["message"] != "Unknown range." {
		t.Fatalf("stats range: %s", r.text)
	}
}

// TestInterruptedRun kills the service while a command waits on a server that never answers.
func TestInterruptedRun(t *testing.T) {
	t.Parallel()
	stub := listenTestPort(t)
	defer stub.Close()
	conns := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := stub.Accept()
			if err != nil {
				return
			}
			conns <- c
		}
	}()
	stubURI := "postgres://reader@" + stub.Addr().String() + "/test"
	h := newHome(t, withEnv("BB_STUB="+stubURI))
	h.addTarget("stub", "postgres", "test", "BB_STUB")
	pid := int(num(h.run("status").mustOK().row(0)["pid"]))
	done := make(chan *result, 1)
	go func() { done <- h.runWith(runOpts{timeout: 60 * time.Second}, "doctor", "stub") }()
	select {
	case c := <-conns:
		defer c.Close()
	case <-time.After(15 * time.Second):
		t.Fatal("doctor never connected to the stub")
	}
	if n := num(h.get("/api/history?outcome=running").body["stats"].(map[string]any)["calls"]); n != 1 {
		t.Fatalf("running calls: %v", n)
	}
	syscall.Kill(pid, syscall.SIGKILL)
	if r := <-done; r.ok() {
		t.Fatal("interrupted doctor reported ok")
	}
	h.run("status").mustOK()
	if n := num(h.get("/api/history?outcome=interrupted").body["stats"].(map[string]any)["calls"]); n != 1 {
		t.Fatalf("interrupted calls: %v", n)
	}
}

func TestIdleStop(t *testing.T) {
	if testing.Short() {
		t.Skip("takes over a minute")
	}
	t.Parallel()
	h := newHome(t, withEnv("DB_WORK_IDLE_MINUTES=1"))
	h.run("status").mustOK()
	deadline := time.Now().Add(110 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(5 * time.Second)
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(h.port), time.Second)
		if err != nil {
			return
		}
		c.Close()
	}
	t.Fatal("service still running after the idle period")
}

func TestServeForeground(t *testing.T) {
	t.Parallel()
	h := newHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "serve")
	cmd.Env = h.env()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var ok bool
	for range 50 {
		time.Sleep(100 * time.Millisecond)
		if r := h.run("status"); r.ok() && int(num(r.row(0)["pid"])) == cmd.Process.Pid {
			ok = true
			break
		}
	}
	if !ok {
		t.Fatal("serve did not answer status")
	}
	second := exec.Command(binPath, "serve")
	second.Env = h.env()
	out, err := second.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "EADDRINUSE") {
		t.Fatalf("second serve: %v %q", err, out)
	}
	cmd.Process.Signal(syscall.SIGTERM)
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop on SIGTERM")
	}
}

// TestStoreCompat has the peer binary write a home and this binary read it, then the reverse.
func TestStoreCompat(t *testing.T) {
	t.Parallel()
	if peerBin == "" {
		t.Skip("set DB_WORK_PEER_BIN to the other build")
	}
	h := newHome(t, withEnv("BB_X="+deadPG))
	peer := runOpts{bin: peerBin}
	h.runWith(runOpts{bin: peerBin, stdin: `{"alias":"x","engine":"postgres","database":"d1","environment":"beta","uri_env":"BB_X"}`}, "target", "add", "--file", "-").mustOK()
	h.runWith(peer, "doctor", "x").wantErr("CONNECTION_FAILED")
	p := writeFile(t, h.dir, "import.json", `{"db_work_export":1,"targets":[{"alias":"saved","engine":"postgres","database":"d2","environment":"local","uri":"`+deadPG+`"}]}`)
	h.runWith(peer, "import", "--file", p).mustOK()
	if r := h.post("/api/targets/disable", map[string]any{"alias": "x", "disabled": true}); r.status != 200 {
		t.Fatal(r.text)
	}
	h.runWith(peer, "stop").mustOK()

	if tr := h.run("targets").mustOK(); tr.rawField("rows") != `[{"alias":"saved","engine":"postgres","database":"d2","environment":"local","shared_with":[]}]` {
		t.Fatalf("this build reading the peer's home: %s", tr.rawField("rows"))
	}
	view := h.get("/api/targets").list
	vx, vs := view[0].(map[string]any), view[1].(map[string]any)
	if vx["disabled"] != true || vx["last_check"].(map[string]any)["outcome"] != "CONNECTION_FAILED" || vs["credential"] != "saved" || vs["host"] != "127.0.0.1:1" {
		t.Fatalf("targets view from the peer's home: %v", view)
	}
	h.run("doctor", "saved").wantErr("CONNECTION_FAILED")
	h.runWith(runOpts{stdin: `{"alias":"z","engine":"mongo","database":"d3","environment":"local","uri_env":"BB_Z"}`}, "target", "add", "--file", "-").mustOK()
	h.stop()

	back := h.runWith(peer, "targets").mustOK()
	if back.rawField("rows") != `[{"alias":"saved","engine":"postgres","database":"d2","environment":"local","shared_with":[]},{"alias":"z","engine":"mongo","database":"d3","environment":"local","shared_with":[]}]` {
		t.Fatalf("peer reading this build's home: %s", back.rawField("rows"))
	}
	calls := num(h.get("/api/history").body["stats"].(map[string]any)["calls"])
	if calls != 4 {
		t.Fatalf("history calls across builds: %v", calls)
	}
	h.runWith(peer, "stop").mustOK()
}

func TestRunSuppliedFileLimit(t *testing.T) {
	if !isV3 {
		t.Skip("caller-supplied files require v3")
	}
	t.Parallel()
	h := newHome(t, withEnv("BB_PG="+deadPG))
	h.addTarget("pg", "postgres", "postgres", "BB_PG")
	for _, tc := range []struct {
		name string
		file []byte
		want string
	}{
		{"raw oversized", []byte(strings.Repeat(" ", (4<<20)+1)), "Input exceeds 4 MiB."},
		{"raw exactly at limit", []byte(strings.Repeat(" ", 4<<20)), "SQL file is empty."},
		{"UTF-16 oversized", append(utf16le("\ufeff"+strings.Repeat(" ", (4<<20)/2-1)), 0), "Input exceeds 4 MiB."},
		{"UTF-16 exactly at limit", utf16le("\ufeff" + strings.Repeat(" ", (4<<20)/2-1)), "SQL file is empty."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := h.post("/api/run", map[string]any{
				"args":  []string{"sql", "pg", "--file", "query.sql"},
				"files": map[string]any{"file": base64.StdEncoding.EncodeToString(tc.file)},
				"env":   map[string]any{"BB_PG": deadPG},
			})
			got := errOf(reply.body)
			if reply.status != 200 || got["code"] != "INVALID_INPUT" || got["message"] != tc.want {
				t.Fatalf("status %d, error %v", reply.status, got)
			}
		})
	}
}
