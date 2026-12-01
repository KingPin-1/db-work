// Package service is the local HTTP service behind the CLI and the dashboard: loopback by default,
// with an opt-in listener for other computers.
package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/KingPin-1/db-work/assets"
	"github.com/KingPin-1/db-work/internal/config"
	"github.com/KingPin-1/db-work/internal/engine"
	"github.com/KingPin-1/db-work/internal/input"
	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/netx"
	"github.com/KingPin-1/db-work/internal/pg"
	"github.com/KingPin-1/db-work/internal/store"
	"github.com/KingPin-1/db-work/internal/werr"
)

const historyDays = 90

var investigation = map[string]bool{"targets": true, "doctor": true, "list": true, "inspect": true, "find": true, "aggregate": true, "count": true, "sql": true, "explain": true, "read": true}

// csp allows only this origin; inline style attributes in the page need 'unsafe-inline' for styles.
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; object-src 'none'"

type remoteState struct {
	server    *http.Server
	address   string
	listening bool
	err       string
	retry     *time.Timer
	watch     *time.Ticker
	watchStop chan struct{}
}

// Service holds the running state; Serve blocks until it stops.
type Service struct {
	home, instance, origin string
	port                   int
	idle                   time.Duration
	store                  *store.Store
	env                    map[string]string

	mu       sync.Mutex
	stopping bool
	active   int
	drained  chan struct{}
	lastUse  time.Time
	remote   remoteState
	local    *http.Server
	done     chan struct{}
	stopOnce sync.Once
}

func idleDuration() time.Duration {
	n := jsv.ToNumber(os.Getenv("DB_WORK_IDLE_MINUTES"))
	if n == 0 || n != n {
		n = 30
	}
	// At most about two years, so the duration cannot overflow.
	n = min(max(n, 1), 1e6)
	return time.Duration(n * float64(time.Minute))
}

// Serve runs the service in the foreground. It prints a listen error code to stderr and returns 1
// when the port is taken, as 2.0.1 did.
func Serve() int {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	pg.IsolateEnvironment()
	home := config.Home()
	port := config.Port(home)
	s := &Service{home: home, instance: config.Instance(home), port: port, origin: "http://127.0.0.1:" + strconv.Itoa(port), idle: idleDuration(), env: env, lastUse: time.Now(), done: make(chan struct{})}
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		fmt.Fprintln(os.Stderr, listenCode(err))
		return 1
	}
	setUmask()
	st, err := store.Open(home, func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		ln.Close()
		fmt.Fprintln(os.Stderr, "Cannot open personal.sqlite")
		return 1
	}
	s.store = st
	st.PruneHistory(historyDays)
	s.local = &http.Server{Handler: s.handler(false), ReadHeaderTimeout: 30 * time.Second, ReadTimeout: time.Minute}
	s.applyRemote()
	go s.timers()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	go func() {
		select {
		case <-sig:
			s.shutdown()
		case <-s.done:
		}
	}()
	go s.local.Serve(ln)
	<-s.done
	return 0
}

func listenCode(err error) string {
	if c := netx.Code(err); c != "" {
		return c
	}
	return "LISTEN_FAILED"
}

func (s *Service) timers() {
	prune := time.NewTicker(6 * time.Hour)
	idleTick := time.NewTicker(min(time.Minute, s.idle/4))
	defer prune.Stop()
	defer idleTick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-prune.C:
			s.store.PruneHistory(historyDays)
		case <-idleTick.C:
			s.mu.Lock()
			quiet := !s.stopping && s.active == 0 && time.Since(s.lastUse) >= s.idle
			s.mu.Unlock()
			if quiet {
				go s.shutdown()
			}
		}
	}
}

// shutdown stops both listeners after in-flight requests finish (db-work stop, SIGTERM, idle).
func (s *Service) shutdown() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.stopping = true
		var wait chan struct{}
		if s.active > 0 {
			s.drained = make(chan struct{})
			wait = s.drained
		}
		s.mu.Unlock()
		if wait != nil {
			<-wait
		}
		s.mu.Lock()
		s.closeRemote()
		s.mu.Unlock()
		s.local.Close()
		s.store.Close()
		close(s.done)
	})
}

// addresses lists this computer's IPv4 addresses on interfaces that are up and running.
func addresses() [][2]string {
	var out [][2]string
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ip, _, err := net.ParseCIDR(a.String()); err == nil && ip.To4() != nil {
				out = append(out, [2]string{iface.Name, ip.String()})
			}
		}
	}
	return out
}

var tunnelName = regexp.MustCompile(`(?i)^(tun|tap)|openvpn|tap-windows|wintun|data channel offload`)

// tunnelAddress is the first address on a tunnel adapter (tun/tap on Linux, OpenVPN/TAP/Wintun on Windows).
func tunnelAddress() string {
	for _, a := range addresses() {
		if tunnelName.MatchString(a[0]) {
			return a[1]
		}
	}
	return ""
}

// remoteSetting is off, auto (follow the tunnel address) or a fixed address. A home without a saved
// setting is off in v3 (2.0.1 treated it as auto).
func (s *Service) remoteSetting() string {
	if v, ok := s.store.Setting("remote_address"); ok {
		return v
	}
	return "off"
}

func (s *Service) closeRemote() {
	if s.remote.retry != nil {
		s.remote.retry.Stop()
		s.remote.retry = nil
	}
	if s.remote.watch != nil {
		s.remote.watch.Stop()
		close(s.remote.watchStop)
		s.remote.watch = nil
	}
	if s.remote.server != nil {
		s.remote.server.Close()
		s.remote.server = nil
	}
}

// applyRemote starts, moves or stops the remote listener to match the setting. In automatic mode it
// checks every 30 seconds for a changed tunnel address; a failed listen is retried after 30 seconds.
func (s *Service) applyRemote() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applyRemoteLocked()
}

func (s *Service) applyRemoteLocked() {
	s.closeRemote()
	saved := s.remoteSetting()
	auto := saved == "auto"
	s.remote.address, s.remote.listening, s.remote.err = "", false, ""
	if saved == "off" {
		return
	}
	if auto {
		s.remote.address = tunnelAddress()
		t := time.NewTicker(30 * time.Second)
		stop := make(chan struct{})
		s.remote.watch, s.remote.watchStop = t, stop
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					s.mu.Lock()
					if s.remote.watch == t && !s.stopping && tunnelAddress() != s.remote.address {
						s.applyRemoteLocked()
					}
					s.mu.Unlock()
				}
			}
		}()
	} else {
		s.remote.address = saved
	}
	if s.remote.address == "" {
		s.remote.err = "NO_ADDRESS"
		return
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(s.remote.address, strconv.Itoa(s.port)))
	if err != nil {
		s.remote.err = listenCode(err)
		s.remote.retry = time.AfterFunc(30*time.Second, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !s.stopping {
				s.applyRemoteLocked()
			}
		})
		return
	}
	srv := &http.Server{Handler: s.handler(true), ReadHeaderTimeout: 30 * time.Second, ReadTimeout: time.Minute}
	s.remote.server = srv
	s.remote.listening = true
	go srv.Serve(ln)
}

func (s *Service) remoteStatus() *jsv.Object {
	saved := s.remoteSetting()
	var address, url, errV any
	if s.remote.address != "" {
		address = s.remote.address
		url = "http://" + net.JoinHostPort(s.remote.address, strconv.Itoa(s.port))
	}
	if s.remote.err != "" {
		errV = s.remote.err
	}
	return jsv.Obj("enabled", saved != "off", "automatic", saved == "auto", "address", address, "url", url, "listening", s.remote.listening, "error", errV, "idle_minutes", s.idle.Minutes())
}

func launcherPath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("LOCALAPPDATA"), "db-work", "bin", "db-work.cmd")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "bin", "db-work")
}

func platform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// jsError stands for a JavaScript exception that 2.0.1 turned into a generic DATABASE_ERROR.
var errSyntax = &engine.JSError{Name: "SyntaxError"}
var errType = &engine.JSError{Name: "TypeError"}

var assetTypes = map[string][2]string{"/": {"index.html", "text/html"}, "/app.js": {"app.js", "text/javascript"}, "/style.css": {"style.css", "text/css"}}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(jsv.Marshal(v))
}

// handler serves the loopback listener (CLI, agents, local browser) or the remote one.
func (s *Service) handler(remote bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.URL.Path
		stopRequest := r.Method == "POST" && route == "/api/stop"
		// The stopping check and the active count change together, so shutdown cannot close the
		// store between them.
		s.mu.Lock()
		var hosts []string
		if remote {
			hosts = []string{net.JoinHostPort(s.remote.address, strconv.Itoa(s.port))}
		} else {
			hosts = []string{"127.0.0.1:" + strconv.Itoa(s.port), "localhost:" + strconv.Itoa(s.port)}
		}
		hostOK := false
		for _, h := range hosts {
			if r.Host == h {
				hostOK = true
			}
		}
		stopping := s.stopping
		if hostOK && !stopping {
			if strings.HasPrefix(route, "/api/") {
				s.lastUse = time.Now()
			}
			if !stopRequest {
				s.active++
			}
		}
		s.mu.Unlock()
		if !hostOK {
			writeJSON(w, 403, jsv.Obj("error", jsv.Obj("code", "FORBIDDEN", "message", "Unexpected Host header.")))
			return
		}
		if stopping {
			writeJSON(w, 503, jsv.Obj("error", jsv.Obj("code", "STOPPING", "message", "Service is stopping.")))
			return
		}
		defer func() {
			if stopRequest {
				return
			}
			s.mu.Lock()
			s.active--
			if s.active == 0 && s.drained != nil {
				close(s.drained)
				s.drained = nil
			}
			s.mu.Unlock()
		}()
		status, body, err := s.route(r, route, remote)
		if err != nil {
			code := 400
			var we *werr.Error
			if errors.As(err, &we) && we.Code == "FORBIDDEN" {
				code = 403
			}
			writeJSON(w, code, jsv.Obj("ok", false, "error", engine.SafeError(err, false)))
			return
		}
		switch b := body.(type) {
		case asset:
			data, _ := fs.ReadFile(assets.Public(), b.name)
			w.Header().Set("Content-Type", b.ctype+"; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", csp)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(200)
			w.Write(data)
		default:
			writeJSON(w, status, body)
			if stopRequest {
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				go s.shutdown()
			}
		}
	})
}

type asset struct{ name, ctype string }

func (s *Service) readBody(r *http.Request, route string, remote bool) (any, error) {
	if len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" {
		return nil, werr.Input("Expected JSON.")
	}
	limit := int64(26 * 1024 * 1024)
	if remote {
		limit = 4 * 1024 * 1024
	} else if route == "/api/run" {
		limit = 50 * 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, errSyntax
	}
	if int64(len(data)) > limit {
		return nil, werr.Input("Request too large.")
	}
	v, err := jsv.Parse(input.DecodeUTF8(data))
	if err != nil {
		return nil, errSyntax
	}
	return jsv.Reorder(v), nil
}

// props gives property access on a JSON body the way JavaScript does: null throws, other
// non-objects have no properties.
func props(data any) (*jsv.Object, error) {
	switch x := data.(type) {
	case *jsv.Object:
		return x, nil
	case nil:
		return nil, errType
	}
	return jsv.NewObject(), nil
}

func (s *Service) route(r *http.Request, route string, remote bool) (int, any, error) {
	localOnly := func() error {
		if remote {
			return werr.New("FORBIDDEN", "This action is only available on the computer running db-work.")
		}
		return nil
	}
	ctx := r.Context()
	q := r.URL.Query()
	var data *jsv.Object
	if r.Method == "POST" {
		raw, err := s.readBody(r, route, remote)
		if err != nil {
			return 0, nil, err
		}
		if data, err = props(raw); err != nil {
			return 0, nil, err
		}
	}
	if r.Method == "GET" {
		switch route {
		case "/api/status":
			return 200, jsv.Obj("app", "db-work", "version", engine.Version, "instance", s.instance, "url", s.origin, "pid", float64(os.Getpid())), nil
		case "/api/info":
			s.mu.Lock()
			rs := s.remoteStatus()
			s.mu.Unlock()
			viewer := "local"
			if remote {
				viewer = "remote"
			}
			return 200, jsv.Obj("version", engine.Version, "url", s.origin, "viewer", viewer, "remote", rs, "data_dir", s.home, "launcher", launcherPath(), "platform", platform(), "history_days", float64(historyDays)), nil
		case "/api/keys":
			if err := localOnly(); err != nil {
				return 0, nil, err
			}
			base, err := s.store.AgentConfig()
			if err != nil {
				if q.Get("engine") == "redis" && !q.Has("alias") {
					// Let /api/run report and record the configuration error for targets.
					return 200, []any{}, nil
				}
				return 0, nil, err
			}
			var entries []any
			if q.Has("alias") {
				if e, ok := base.Config.Targets.Get(q.Get("alias")); ok && e != nil {
					entries = append(entries, e)
				}
			} else {
				for _, a := range jsv.JSOrder(base.Config.Targets.Keys()) {
					e, _ := base.Config.Targets.Get(a)
					entries = append(entries, e)
				}
			}
			keys := []any{}
			seen := map[string]bool{}
			for _, e := range entries {
				c, _ := base.Config.Connections.Get(config.PropertyKey(e.(*jsv.Object).Get("connection")))
				co, _ := c.(*jsv.Object)
				if engine := q.Get("engine"); engine != "" && engine != co.Str("engine") {
					continue
				}
				for _, f := range []string{"uri_env", "user_env", "password_env"} {
					if k := co.Str(f); k != "" && !seen[k] {
						seen[k] = true
						keys = append(keys, k)
					}
				}
			}
			return 200, keys, nil
		case "/api/targets":
			rows, err := s.store.TargetsView(q.Get("alias"), q.Has("alias"))
			return 200, rows, err
		case "/api/stats":
			rangeName := "7d"
			if q.Has("range") {
				rangeName = q.Get("range")
			}
			st, err := s.store.Stats(rangeName, q.Get("target"), q.Get("command"), q.Get("tz"))
			return 200, st, err
		case "/api/history":
			h, err := s.store.History(q)
			return 200, h, err
		case "/api/agent-snippet":
			m := regexp.MustCompile("(?s)```markdown\n(.*?)```").FindStringSubmatch(assets.Guide("agents"))
			snippet := ""
			if m != nil {
				snippet = strings.TrimRightFunc(m[1], jsv.IsSpace)
			}
			return 200, jsv.Obj("snippet", snippet), nil
		case "/api/remote":
			if err := localOnly(); err != nil {
				return 0, nil, err
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return 200, s.remoteStatus(), nil
		}
		if a, ok := assetTypes[route]; ok {
			return 200, asset{a[0], a[1]}, nil
		}
	}
	if r.Method == "POST" {
		switch route {
		case "/api/targets":
			out, err := s.store.Save(ctx, data, store.SaveOptions{Test: true, AllowEnv: !remote})
			return 200, out, err
		case "/api/targets/test":
			out, err := s.store.TestDraft(ctx, data, !remote)
			return 200, out, err
		case "/api/targets/disable":
			alias, _ := data.Get("alias")
			d, _ := data.Get("disabled")
			out, err := s.store.SetDisabled(alias, d == true)
			return 200, out, err
		case "/api/targets/uri":
			if err := localOnly(); err != nil {
				return 0, nil, err
			}
			alias, _ := data.Get("alias")
			out, err := s.store.URI(alias)
			return 200, out, err
		case "/api/targets/delete":
			alias, _ := data.Get("alias")
			out, err := s.store.Delete(alias)
			return 200, out, err
		case "/api/export":
			if err := localOnly(); err != nil {
				return 0, nil, err
			}
			env, _ := data.Get("env")
			file, missing, err := s.store.Export(env)
			if err != nil {
				return 0, nil, err
			}
			return 200, jsv.Obj("file", file, "missing", missing), nil
		case "/api/import/preview":
			file, _ := data.Get("file")
			out, err := s.store.ImportPreview(file, !remote)
			return 200, out, err
		case "/api/import":
			file, _ := data.Get("file")
			replace, _ := data.Get("replace")
			keep, _ := data.Get("keep_disabled")
			opt := store.ImportOptions{Replace: replace == true, AllowEnv: !remote, KeepDisabled: keep == true}
			if a, ok := data.Get("aliases"); ok {
				if arr, isArr := a.([]any); isArr {
					opt.HasAliases = true
					for _, x := range arr {
						if str, isStr := x.(string); isStr {
							opt.Aliases = append(opt.Aliases, str)
						}
					}
				}
			}
			out, err := s.store.Import(ctx, file, opt)
			return 200, out, err
		case "/api/clear":
			if err := localOnly(); err != nil {
				return 0, nil, err
			}
			s.store.ClearHistory()
			return 200, jsv.Obj("ok", true), nil
		case "/api/stop":
			if err := localOnly(); err != nil {
				return 0, nil, err
			}
			return 200, jsv.Obj("ok", true), nil
		case "/api/remote":
			if err := localOnly(); err != nil {
				return 0, nil, err
			}
			return s.setRemote(data)
		case "/api/run":
			return s.run(ctx, data, remote)
		}
	}
	return 404, jsv.Obj("error", jsv.Obj("message", "Unknown route.")), nil
}

func (s *Service) setRemote(data *jsv.Object) (int, any, error) {
	action, _ := data.Get("action")
	var setting string
	if action == "off" {
		setting = "off"
	} else {
		if action != "on" {
			return 0, nil, werr.Input("Use on or off.")
		}
		addr, _ := data.Get("address")
		setting = "auto"
		if truthy(addr) {
			want := config.PropertyKey(addr, true)
			found := false
			var names []string
			for _, a := range addresses() {
				if a[1] == want {
					found = true
				}
				names = append(names, a[1]+" ("+a[0]+")")
			}
			if !found {
				return 0, nil, werr.Input("That address is not on this computer. Use one of: " + strings.Join(names, ", ") + ".")
			}
			setting = want
		}
	}
	if err := s.store.SetSetting("remote_address", &setting); err != nil {
		if setting == "off" {
			// Stop listening now even though the setting could not be saved.
			s.mu.Lock()
			s.closeRemote()
			s.remote.address, s.remote.listening, s.remote.err = "", false, ""
			s.mu.Unlock()
		}
		return 0, nil, werr.New("SERVICE", "The remote setting could not be saved. Run the command again.")
	}
	s.applyRemote()
	s.mu.Lock()
	defer s.mu.Unlock()
	return 200, s.remoteStatus(), nil
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0 && x == x
	}
	return true
}

func (s *Service) run(ctx context.Context, data *jsv.Object, remote bool) (int, any, error) {
	argsV, _ := data.Get("args")
	arr, ok := argsV.([]any)
	var args []string
	if ok && len(arr) > 0 {
		for _, a := range arr {
			str, isStr := a.(string)
			if !isStr {
				ok = false
				break
			}
			args = append(args, str)
		}
	}
	if !ok || len(arr) == 0 || !investigation[args[0]] {
		return 0, nil, werr.Input("Unknown investigation command.")
	}
	stdinV, hasStdin := data.Get("stdin")
	filesV, hasFiles := data.Get("files")
	files, _ := filesV.(*jsv.Object)
	envV, hasEnv := data.Get("env")
	if remote && !(args[0] == "doctor" && len(args) == 2 && !strings.HasPrefix(args[1], "-") && !hasStdin && !hasEnv && !hasFiles) {
		return 0, nil, werr.New("FORBIDDEN", "Only connection tests are available from other computers.")
	}
	getConfig := func() (*config.Base, error) {
		base, err := s.store.AgentConfig()
		if err != nil {
			return nil, err
		}
		if eo, ok := envV.(*jsv.Object); ok && truthy(envV) {
			base.Env.HasCaller = true
			base.Env.Caller = map[string]string{}
			for _, k := range eo.Keys() {
				if v, ok := eo.Get(k); ok {
					if str, isStr := v.(string); isStr {
						base.Env.Caller[k] = str
					}
				}
			}
		}
		if args[0] == "targets" {
			v, _ := data.Get("redis_indexes")
			base.RedisIndexes, _ = v.(*jsv.Object)
		}
		return base, nil
	}
	inputText := func(flag, name string) (string, error) {
		if name == "-" {
			if str, ok := stdinV.(string); ok {
				return str, nil
			}
			return "", nil
		}
		if value, ok := files.Get(flag); ok {
			return suppliedInput(value)
		}
		return input.ReadText(name, nil)
	}
	env, err := s.store.Run(ctx, args, getConfig, inputText, false, !remote)
	if err != nil {
		return 0, nil, err
	}
	return 200, env, nil
}

func suppliedInput(value any) (string, error) {
	raw, ok := value.(string)
	if !ok {
		return "", input.ErrFile
	}
	if len(raw) > base64.StdEncoding.EncodedLen(input.MaxInput+1) {
		return "", input.ErrTooLarge
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", input.ErrFile
	}
	return input.Text(data)
}
