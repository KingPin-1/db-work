package redis

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/KingPin-1/db-work/internal/netx"
	"github.com/KingPin-1/db-work/internal/redisuri"
	"github.com/KingPin-1/db-work/internal/result"
)

const (
	TimeoutMS      = 10000
	connectTimeout = 3 * time.Second
	commandTimeout = 3 * time.Second
)

type serverInfo struct {
	Product, Version string
	NoTouch          bool
	mode             string
	major            uint64
}

type session struct {
	conn             net.Conn
	socket           net.Conn
	in               *bufio.Reader
	stop             func() bool
	info             serverInfo
	self             []byte
	remaining        int
	roundTripTimeout time.Duration
}

func openSession(ctx context.Context, ep redisuri.Endpoint, db int32) (*session, error) {
	conn, err := dialEndpoint(ctx, ep, connectTimeout, nil)
	if err != nil {
		return nil, err
	}
	s := newSession(ctx, conn, commandTimeout)
	if err = s.handshake(ctx, ep, db); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func newSession(ctx context.Context, conn net.Conn, timeout time.Duration) *session {
	socket := conn
	if secure, ok := conn.(*tls.Conn); ok {
		socket = secure.NetConn()
	}
	return &session{conn: conn, socket: socket, in: bufio.NewReaderSize(conn, maxLine),
		stop: context.AfterFunc(ctx, func() { socket.Close() }), remaining: maxTotal, roundTripTimeout: timeout}
}

func dialEndpoint(ctx context.Context, ep redisuri.Endpoint, timeout time.Duration, tlsConfig *tls.Config) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	host := ep.Host
	if _, err := netip.ParseAddr(host); err != nil {
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, ioFailure(ctx, err, false)
		}
		host = ""
		for _, addr := range addresses {
			if addr.IsValid() && !addr.IsUnspecified() {
				host = addr.String()
				break
			}
		}
		if host == "" {
			return nil, failure("connect")
		}
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, ep.Port))
	if err != nil {
		return nil, ioFailure(ctx, err, false)
	}
	if !ep.TLS {
		return conn, nil
	}
	if tlsConfig == nil {
		tlsConfig = &tls.Config{}
	} else {
		tlsConfig = tlsConfig.Clone()
	}
	tlsConfig.MinVersion, tlsConfig.ServerName = tls.VersionTLS12, ep.Host
	secure := tls.Client(conn, tlsConfig)
	if err := secure.HandshakeContext(ctx); err != nil {
		conn.Close()
		return nil, ioFailure(ctx, err, true)
	}
	return secure, nil
}

func (s *session) handshake(ctx context.Context, ep redisuri.Endpoint, db int32) error {
	if ep.HasAuth {
		op, args := opAuthDefault, tokens(ep.Password)
		if ep.Username != "" {
			op, args = opAuthNamed, tokens(ep.Username, ep.Password)
		}
		if err := s.requireOK(ctx, op, args...); err != nil {
			return err
		}
	}
	info, denied, err := s.optional(ctx, opInfoServer)
	if err != nil {
		return err
	}
	if !denied {
		if !info.is('$') {
			return failure("protocol")
		}
		if s.info, err = parseInfo(info.data); err != nil {
			return err
		}
	}
	if db != 0 {
		if err := s.requireOK(ctx, opSelect, []byte(strconv.FormatInt(int64(db), 10))); err != nil {
			return err
		}
	}
	touch, denied, err := s.optional(ctx, opNoTouch)
	if err != nil {
		return err
	}
	if !denied && !touch.ok() {
		return failure("protocol")
	}
	s.info.NoTouch = !denied
	return nil
}

func (s *session) requireOK(ctx context.Context, op operation, args ...[]byte) error {
	r, err := s.do(ctx, op, args...)
	if err == nil && !r.ok() {
		return failure("protocol")
	}
	return err
}

func (s *session) optional(ctx context.Context, op operation, args ...[]byte) (reply, bool, error) {
	r, rejected, err := s.roundTrip(ctx, op, args...)
	if err != nil {
		return reply{}, false, err
	}
	if rejected == nil {
		return r, false, nil
	}
	if rejected.failure.Reason != "topology" &&
		(op == opInfoServer || op == opInfoKeyspace || op == opNoTouch || rejected.optionalACL || op == opDryrun && rejected.failure.Reason == "server") {
		return reply{}, true, nil
	}
	return reply{}, false, rejected.failure
}

func (s *session) do(ctx context.Context, op operation, args ...[]byte) (reply, error) {
	r, rejected, err := s.roundTrip(ctx, op, args...)
	if rejected != nil && err == nil {
		err = rejected.failure
		if rejected.failure.Reason == "wrongtype" {
			switch op {
			case opHscan, opSscan, opGetrange, opLrange, opZrange, opZrevrange, opXrange, opXrevrange, opHmget:
				err = &result.CallerError{Err: err}
			}
		}
	}
	return r, err
}

type requestFrame struct {
	op   operation
	args [][]byte
}

type responseFrame struct {
	value    reply
	rejected *errorReply
}

func (s *session) roundTrip(ctx context.Context, op operation, args ...[]byte) (reply, *errorReply, error) {
	var responses [1]responseFrame
	err := s.exchange(ctx, []requestFrame{{op, args}}, responses[:], false)
	return responses[0].value, responses[0].rejected, err
}

func (s *session) pipeline(ctx context.Context, requests []requestFrame) ([]responseFrame, error) {
	responses := make([]responseFrame, len(requests))
	if err := s.exchange(ctx, requests, responses, true); err != nil {
		return nil, err
	}
	return responses, nil
}

func (s *session) exchange(ctx context.Context, requests []requestFrame, responses []responseFrame, required bool) error {
	if len(requests) == 0 {
		return nil
	}
	wires := make([][][]byte, len(requests))
	for i, req := range requests {
		wire, err := wireArgs(req.op, s.self, req.args...)
		if err != nil {
			return err
		}
		wires[i] = wire
	}
	if err := ctx.Err(); err != nil {
		return ioFailure(ctx, err, false)
	}
	if s.remaining < 3 {
		return failure("limit")
	}
	deadline := time.Now().Add(s.roundTripTimeout)
	if whole, ok := ctx.Deadline(); ok && whole.Before(deadline) {
		deadline = whole
	}
	stop := context.AfterFunc(ctx, func() { s.socket.Close() })
	defer stop()
	if err := s.conn.SetDeadline(deadline); err != nil {
		s.close()
		return ioFailure(ctx, err, false)
	}
	if err := s.writeFrames(wires); err != nil {
		s.close()
		return ioFailure(ctx, err, false)
	}
	for i, req := range requests {
		value, rejected, size, err := readReplyPart(s.in, req.op, s.remaining, i == len(requests)-1)
		s.remaining -= size
		if required && rejected != nil {
			s.close()
			return rejected.failure
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			s.close()
			return ioFailure(ctx, err, false)
		}
		responses[i] = responseFrame{value, rejected}
	}
	return nil
}

func (s *session) writeFrames(wires [][][]byte) error {
	var out io.Writer = s.conn
	var buffered *bufio.Writer
	if len(wires) > 1 {
		buffered = bufio.NewWriterSize(out, 32<<10)
		out = buffered
	}
	for _, wire := range wires {
		if err := writeRequest(out, wire); err != nil {
			return err
		}
	}
	if buffered != nil {
		return buffered.Flush()
	}
	return nil
}

func (s *session) close() {
	s.stop()
	s.socket.Close()
}

func ioFailure(ctx context.Context, err error, duringTLS bool) *Failure {
	var timeout net.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &timeout) && timeout.Timeout()) {
		return failure("timeout")
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return failure("cancelled")
	}
	if netx.Code(err) != "" {
		return failure("connect")
	}
	if duringTLS {
		return failure("tls")
	}
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	return failure("connect")
}

var versionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+][A-Za-z0-9._+\-]+)?$`)

func parseInfo(data []byte) (serverInfo, error) {
	fields := make(map[string]string, 5)
	for line := range strings.SplitSeq(string(data), "\n") {
		name, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), ":")
		if !ok {
			continue
		}
		switch name {
		case "server_name", "redis_version", "valkey_version", "redis_mode", "server_mode":
			if previous, exists := fields[name]; !exists || previous == value {
				fields[name] = value
			} else {
				fields[name] = ""
			}
			if (name == "redis_mode" || name == "server_mode") && (value == "cluster" || value == "sentinel") {
				return serverInfo{}, failure("topology")
			}
		}
	}
	info := serverInfo{Product: "Redis"}
	version, minMajor, minMinor := fields["redis_version"], uint64(6), uint64(0)
	if fields["server_name"] == "valkey" {
		info.Product = "Valkey"
		version, minMajor, minMinor = fields["valkey_version"], 7, 2
	}
	if fields["server_mode"] == "standalone" || fields["redis_mode"] == "standalone" {
		info.mode = "standalone"
	}
	if m := versionPattern.FindStringSubmatch(version); m != nil {
		var parts [3]uint64
		for i := range parts {
			n, err := strconv.ParseUint(m[i+1], 10, 64)
			if err != nil {
				return info, nil
			}
			parts[i] = n
		}
		if parts[0] < minMajor || (parts[0] == minMajor && parts[1] < minMinor) {
			f := failure("version")
			f.Found = fmt.Sprintf("%s %d.%d.%d", info.Product, parts[0], parts[1], parts[2])
			return serverInfo{}, f
		}
		info.Version = fmt.Sprintf("%d.%d.%d", parts[0], parts[1], parts[2])
		info.major = parts[0]
	}
	return info, nil
}
