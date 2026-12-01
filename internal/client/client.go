// Package client is the db-work command line: it starts the local service when needed and sends
// investigation commands to it.
package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/engine"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/netx"
	"github.com/KingPin-1/db-work/internal/redisuri"
	"github.com/KingPin-1/db-work/internal/result"
	"github.com/KingPin-1/db-work/internal/service"
	"github.com/KingPin-1/db-work/internal/werr"
)

var localUsage = map[string]string{
	"status":  "status [--json]",
	"open":    "open [--json]",
	"stop":    "stop [--json]",
	"history": "history [--json]",
	"target":  "target add|edit --file PATH [--json]",
	"export":  "export --file PATH [--json]   (writes connection URIs in plain text)",
	"import":  "import --file PATH [--replace] [--json]",
	"remote":  "remote on [--address IP] | off | status [--json]   (dashboard access from other computers)",
	"serve":   "serve",
}

type client struct {
	home, instance, origin string
	port                   int
	stdin                  io.Reader
	stdout, stderr         io.Writer
	http                   *http.Client
}

// Main runs one command line and returns the exit status.
func Main(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	command := "guide"
	if len(argv) > 0 && argv[0] != "" {
		command = argv[0]
	}
	asJSON := slices.Contains(argv, "--json")
	help := slices.Contains(argv, "--help")
	if command == "serve" && !help {
		return service.Serve()
	}
	home := config.Home()
	port := config.Port(home)
	c := &client{home: home, instance: config.Instance(home), port: port, origin: "http://127.0.0.1:" + strconv.Itoa(port), stdin: stdin, stdout: stdout, stderr: stderr,
		http: &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}}
	env, printed := c.run(command, argv, asJSON, help)
	if printed {
		return 0
	}
	engine.PrintResult(env, asJSON, stdout, stderr)
	if ok, _ := env.Get("ok"); ok != true {
		return 1
	}
	return 0
}

func clientError(command string, err error) *jsv.Object {
	env := engine.ResultEnvelope(command, nil, &result.Result{}, 0, 0)
	env.Set("ok", false).Set("error", engine.SafeError(err, false))
	return env
}

// run returns the envelope to print, or printed=true when it already wrote plain text.
func (c *client) run(command string, argv []string, asJSON, help bool) (*jsv.Object, bool) {
	if usage, ok := localUsage[command]; ok && help {
		return engine.ResultEnvelope(command, nil, &result.Result{Rows: []any{jsv.Obj("help", "db-work "+usage)}}, 0, 0), false
	}
	switch command {
	case "status", "open", "stop", "target", "history", "export", "import", "remote":
		rows, printed, err := c.serviceCommand(command, argv, asJSON)
		if err != nil {
			return clientError(command, err), false
		}
		if printed {
			return nil, true
		}
		return engine.ResultEnvelope(command, nil, &result.Result{Rows: rows}, 0, 0), false
	}
	if slices.Contains([]string{"guide", "help", "setup", "version", "--help", "--version"}, command) || help {
		env := engine.Execute(context.Background(), argv, nil, func(_, name string) (string, error) { return input.ReadText(name, c.stdin) }, true)
		cmd, _ := env.Get("command")
		if ok, _ := env.Get("ok"); ok == true && !asJSON && !help && (cmd == "guide" || cmd == "help" || cmd == "version") {
			rows, _ := env.Get("rows")
			row := rows.([]any)[0].(*jsv.Object)
			text, has := row.Get("guide")
			if !has {
				text, _ = row.Get("version")
			}
			io.WriteString(c.stdout, text.(string)+"\n")
			return nil, true
		}
		return env, false
	}
	env, err := c.investigate(argv)
	if err != nil {
		return clientError(command, err), false
	}
	return env, false
}

func (c *client) investigate(argv []string) (*jsv.Object, error) {
	args, err := engine.ParseArgs(argv)
	if err != nil {
		return nil, err
	}
	var stdin any
	for name, value := range args.Flags {
		if name != "db" && value == "-" {
			text, err := input.ReadText("-", c.stdin)
			if err != nil {
				return nil, err
			}
			stdin = text
			break
		}
	}
	sent := append([]string{}, argv...)
	files := jsv.NewObject()
	for i, arg := range argv {
		if arg != "--file" && arg != "--params-file" {
			continue
		}
		flag := arg[2:]
		name := args.Flags[flag]
		if name == "" || name == "-" {
			continue
		}
		abs, _ := filepath.Abs(name)
		sent[i+1] = abs
		info, err := os.Stat(name)
		if err != nil || info.Mode().IsRegular() {
			continue
		}
		data, err := input.ReadBytes(name, nil)
		if err != nil {
			files.Set(flag, nil)
		} else {
			files.Set(flag, base64.StdEncoding.EncodeToString(data))
		}
	}
	if _, err := c.ready(); err != nil {
		return nil, err
	}
	body := jsv.Obj("args", strsAny(sent))
	if args.Command == "targets" {
		indexes, err := c.redisIndexes()
		if err != nil {
			return nil, err
		}
		body.Set("redis_indexes", indexes).Set("env", jsv.NewObject())
	} else {
		env, err := c.requestEnvironment(aliasKeyQuery(args.Positions[0]), nil)
		if err != nil {
			return nil, err
		}
		body.Set("env", env)
	}
	if stdin != nil {
		body.Set("stdin", stdin)
	}
	if len(files.Keys()) > 0 {
		body.Set("files", files)
	}
	out, err := c.api("/api/run", body)
	if err != nil {
		// The service may have begun its idle stop just as this command arrived: wait, restart, retry once.
		var we *werr.Error
		if !(errors.As(err, &we) && we.Code == "STOPPING") && !transient(err) {
			return nil, err
		}
		if _, err := c.waitGone(); err != nil {
			return nil, err
		}
		if _, err := c.ready(); err != nil {
			return nil, err
		}
		if out, err = c.api("/api/run", body); err != nil {
			return nil, err
		}
	}
	o, ok := out.(*jsv.Object)
	if !ok {
		return nil, &engine.JSError{Name: "TypeError"}
	}
	return o, nil
}

func strsAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func transient(err error) bool {
	switch netx.Code(err) {
	case "ECONNRESET", "ECONNREFUSED", "EPIPE":
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// api calls the service; a non-2xx reply becomes its error code and message.
func (c *client) api(route string, data any) (any, error) {
	var req *http.Request
	var err error
	if data == nil {
		req, err = http.NewRequest("GET", c.origin+route, nil)
	} else {
		req, err = http.NewRequest("POST", c.origin+route, bytes.NewReader(jsv.Marshal(data)))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	if err != nil {
		return nil, werr.New("SERVICE", "Cannot identify the local service. Check DB_WORK_PORT.")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	v, perr := jsv.Parse(input.DecodeUTF8(raw))
	if perr != nil {
		return nil, &engine.JSError{Name: "SyntaxError"}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		code, msg := "SERVICE", "Service request failed."
		if o, ok := v.(*jsv.Object); ok {
			if e, ok := o.Get("error"); ok {
				if eo, ok := e.(*jsv.Object); ok {
					if s := eo.Str("code"); s != "" {
						code = s
					}
					if s := eo.Str("message"); s != "" {
						msg = s
					}
				}
			}
		}
		return nil, werr.New(code, msg)
	}
	return v, nil
}

const stopping = "stopping"

// probe asks who listens on the port: nil when nothing does, "stopping" while an old service drains.
func (c *client) probe() (any, error) {
	if c.port <= 0 {
		return nil, werr.New("SERVICE", "Cannot identify the local service. Check DB_WORK_PORT.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.origin+"/api/status", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		switch {
		case netx.Code(err) == "ECONNREFUSED":
			return nil, nil
		case transient(err):
			return stopping, nil
		}
		return nil, werr.New("SERVICE", "Cannot identify the local service. Check DB_WORK_PORT.")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		if transient(err) {
			return stopping, nil
		}
		return nil, werr.New("SERVICE", "Cannot identify the local service. Check DB_WORK_PORT.")
	}
	v, err := jsv.Parse(input.DecodeUTF8(raw))
	info, ok := v.(*jsv.Object)
	if err != nil || !ok {
		return nil, werr.New("SERVICE", "Cannot identify the local service. Check DB_WORK_PORT.")
	}
	if e, ok := info.Get("error"); ok {
		if eo, ok := e.(*jsv.Object); ok && eo.Str("code") == "STOPPING" {
			return stopping, nil
		}
	}
	if info.Str("app") != "db-work" || info.Str("instance") != c.instance {
		return nil, werr.New("SERVICE", "Port is in use by another service. Choose DB_WORK_PORT.")
	}
	return info, nil
}

// waitGone waits up to ten seconds for a stopping service to release the port.
func (c *client) waitGone() (bool, error) {
	for range 100 {
		p, err := c.probe()
		if err != nil {
			return false, err
		}
		if p == nil {
			return true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false, nil
}

// ready returns the running service, starting this binary's service when none runs. A service of
// another version (such as a leftover 2.0.1) is stopped and replaced.
func (c *client) ready() (*jsv.Object, error) {
	running, err := c.probe()
	if err != nil {
		return nil, err
	}
	if info, ok := running.(*jsv.Object); ok && info.Str("version") != engine.Version {
		c.api("/api/stop", jsv.NewObject())
		running = stopping
	}
	if running == stopping {
		gone, err := c.waitGone()
		if err != nil {
			return nil, err
		}
		if !gone {
			return nil, werr.New("SERVICE", "The previous db-work service is still finishing a request. Try again in a moment.")
		}
		running = nil
	}
	if info, ok := running.(*jsv.Object); ok {
		return info, nil
	}
	if err := c.spawn(); err != nil {
		return nil, werr.New("SERVICE", "Local service failed to start. Run db-work serve for diagnostics.")
	}
	for range 80 {
		time.Sleep(80 * time.Millisecond)
		p, err := c.probe()
		if err != nil {
			return nil, err
		}
		if info, ok := p.(*jsv.Object); ok {
			return info, nil
		}
	}
	return nil, werr.New("SERVICE", "Local service failed to start. Run db-work serve for diagnostics.")
}

// spawn starts "db-work serve" detached from this terminal, with the absolute home.
func (c *client) spawn() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "serve")
	cmd.Env = append(os.Environ(), "DB_WORK_HOME="+c.home)
	if dir, err := os.UserHomeDir(); err == nil {
		cmd.Dir = dir
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (c *client) openBrowser() {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", c.origin)
	case "linux":
		cmd = exec.Command("xdg-open", c.origin)
	default:
		cmd = exec.Command("open", c.origin)
	}
	detach(cmd)
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

// requestEnvironment sends the caller's values for the target's credential keys, so shell-only
// credentials work and an empty shell value still wins over .env.
func (c *client) requestEnvironment(query string, extra any) (*jsv.Object, error) {
	var keys []any
	if query != "" {
		out, err := c.api("/api/keys"+query, nil)
		if err != nil {
			return nil, err
		}
		keys, _ = out.([]any)
	}
	if extra != nil && extra != "" && extra != false {
		keys = append(keys, extra)
	}
	env := jsv.NewObject()
	for _, k := range keys {
		name := config.PropertyKey(k, true)
		if v, ok := os.LookupEnv(name); ok {
			env.Set(name, v)
		}
	}
	return env, nil
}

// redisIndexes sends only URI path indexes. An omitted key allows the service's .env fallback.
func (c *client) redisIndexes() (*jsv.Object, error) {
	indexes := jsv.NewObject()
	out, err := c.api("/api/keys?engine=redis", nil)
	if err != nil {
		return nil, err
	}
	keys, _ := out.([]any)
	for _, key := range keys {
		name := config.PropertyKey(key, true)
		raw, ok := os.LookupEnv(name)
		if !ok {
			continue
		}
		if raw == "" {
			indexes.Set(name, nil)
			continue
		}
		ep, err := redisuri.Parse(raw)
		if err != nil {
			indexes.Set(name, "invalid")
			continue
		}
		indexes.Set(name, ep.PathDB)
	}
	return indexes, nil
}

func aliasKeyQuery(alias string) string {
	if alias == "" {
		return ""
	}
	return "?alias=" + encodeURIComponent(alias)
}

func encodeURIComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func (c *client) serviceCommand(command string, argv []string, asJSON bool) ([]any, bool, error) {
	if command == "stop" {
		running, err := c.probe()
		if err != nil {
			return nil, false, err
		}
		var pid any
		if info, ok := running.(*jsv.Object); ok {
			pid, _ = info.Get("pid")
			if _, err := c.api("/api/stop", jsv.NewObject()); err != nil {
				return nil, false, err
			}
		}
		if running != nil {
			gone, err := c.waitGone()
			if err != nil {
				return nil, false, err
			}
			if !gone {
				return nil, false, werr.New("SERVICE", "db-work is still finishing a request and has not stopped yet. Run db-work stop again shortly.")
			}
		}
		return []any{jsv.Obj("ok", true, "pid", pid)}, false, nil
	}
	status, err := c.ready()
	if err != nil {
		return nil, false, err
	}
	switch command {
	case "open":
		c.openBrowser()
		return []any{jsv.Obj("url", c.origin)}, false, nil
	case "status":
		return []any{status}, false, nil
	case "history":
		h, err := c.api("/api/history", nil)
		return []any{h}, false, err
	case "target":
		if len(argv) < 4 || (argv[1] != "add" && argv[1] != "edit") || argv[2] != "--file" || argv[3] == "" {
			return nil, false, werr.Input("Use db-work target add|edit --file PATH [--json].")
		}
		text, err := input.ReadText(argv[3], c.stdin)
		if err != nil {
			return nil, false, err
		}
		v, err := input.ParseJSON(text)
		if err != nil {
			return nil, false, err
		}
		in, ok := v.(*jsv.Object)
		if !ok {
			return nil, false, werr.Input("Target file must contain one JSON object.")
		}
		aliasV, _ := in.Get("alias")
		uriEnv, _ := in.Get("uri_env")
		query := ""
		if aliasV != nil && aliasV != "" && aliasV != false && aliasV != 0.0 {
			query = aliasKeyQuery(config.PropertyKey(aliasV, true))
		}
		env, err := c.requestEnvironment(query, uriEnv)
		if err != nil {
			return nil, false, err
		}
		body := in.Clone().Set("edit", argv[1] == "edit").Set("env", env)
		out, err := c.api("/api/targets", body)
		return []any{out}, false, err
	case "remote":
		action := "status"
		if len(argv) > 1 && !strings.HasPrefix(argv[1], "--") {
			action = argv[1]
		}
		if action != "on" && action != "off" && action != "status" {
			return nil, false, werr.New("USAGE", "Use db-work "+localUsage["remote"]+".")
		}
		at := slices.Index(argv, "--address")
		var address string
		if at > 0 && at+1 < len(argv) {
			address = argv[at+1]
		}
		if at >= 0 && (address == "" || strings.HasPrefix(address, "--")) {
			return nil, false, werr.New("USAGE", "--address needs an IP address.")
		}
		var reply any
		if action == "status" {
			reply, err = c.api("/api/remote", nil)
		} else {
			body := jsv.Obj("action", action)
			if at >= 0 {
				body.Set("address", address)
			}
			reply, err = c.api("/api/remote", body)
		}
		if err != nil {
			return nil, false, err
		}
		r, _ := reply.(*jsv.Object)
		if !asJSON {
			if enabled, _ := r.Get("enabled"); enabled == true {
				if listening, _ := r.Get("listening"); listening == true {
					idle, _ := r.Get("idle_minutes")
					io.WriteString(c.stdout, "Dashboard for other computers: "+r.Str("url")+"\n"+
						"Anyone who can reach this address can open it without signing in while db-work is running. Export works only on this computer.\n"+
						"db-work stops after "+jsv.NumberString(idle.(float64))+" minutes without use and starts again with the next db-work command.\n")
				} else {
					where := ""
					if auto, _ := r.Get("automatic"); auto != true {
						where = " for " + r.Str("address")
					}
					reason := r.Str("error")
					if reason == "" {
						reason = "starting"
					}
					io.WriteString(c.stdout, "Access from other computers is on"+where+", but not listening ("+reason+"). db-work checks every 30 seconds, for example after the network connects.\n")
				}
				return nil, true, nil
			}
			io.WriteString(c.stdout, "Access from other computers is off. Turn it on with: db-work remote on\n")
			return nil, true, nil
		}
		return []any{reply}, false, nil
	case "export", "import":
		at := slices.Index(argv, "--file")
		file := ""
		if at >= 0 && at+1 < len(argv) {
			file = argv[at+1]
		}
		if at < 0 || file == "" || strings.HasPrefix(file, "--") {
			return nil, false, werr.New("USAGE", "Use db-work "+localUsage[command]+".")
		}
		if command == "export" {
			// The caller's values for every configured credential key, so shell-only credentials are exported too.
			all, err := c.api("/api/keys", nil)
			if err != nil {
				return nil, false, err
			}
			keys, _ := all.([]any)
			env := jsv.NewObject()
			for _, k := range keys {
				name := config.PropertyKey(k, true)
				if v, ok := os.LookupEnv(name); ok {
					env.Set(name, v)
				}
			}
			out, err := c.api("/api/export", jsv.Obj("env", env))
			if err != nil {
				return nil, false, err
			}
			o := out.(*jsv.Object)
			data, _ := o.Get("file")
			missing, _ := o.Get("missing")
			f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				if errors.Is(err, os.ErrExist) {
					return nil, false, werr.New("INPUT_FILE", "File already exists. Choose a new path.")
				}
				return nil, false, werr.New("INPUT_FILE", "Cannot write the export file.")
			}
			_, werr2 := f.Write(append(jsv.MarshalIndent(data), '\n'))
			if cerr := f.Close(); werr2 != nil || cerr != nil {
				return nil, false, werr.New("INPUT_FILE", "Cannot write the export file.")
			}
			abs, _ := filepath.Abs(file)
			targets, _ := data.(*jsv.Object).Get("targets")
			return []any{jsv.Obj("file", abs, "exported", float64(len(targets.([]any))), "without_credentials", missing)}, false, nil
		}
		text, err := input.ReadText(file, c.stdin)
		if err != nil {
			return nil, false, err
		}
		data, err := input.ParseJSON(text)
		if err != nil {
			return nil, false, err
		}
		out, err := c.api("/api/import", jsv.Obj("file", data, "replace", slices.Contains(argv, "--replace"), "keep_disabled", true))
		if err != nil {
			return nil, false, err
		}
		results, _ := out.(*jsv.Object).Get("results")
		rows, _ := results.([]any)
		return rows, false, nil
	}
	return nil, false, nil
}
