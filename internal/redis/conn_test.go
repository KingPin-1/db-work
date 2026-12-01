package redis

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KingPin-1/db-work/internal/redisuri"
)

type peerStep struct {
	want  []string
	frame string
}

func step(frame string, want ...string) peerStep {
	return peerStep{want: want, frame: frame}
}

func serveScript(t *testing.T, conn net.Conn, steps []peerStep) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	in := bufio.NewReaderSize(conn, maxLine)
	for _, step := range steps {
		v, _, _, err := readReply(in, 0, maxReply)
		if err != nil {
			t.Errorf("waiting for %q: %v", step.want, err)
			return
		}
		got := make([]string, 0, len(v.items))
		for _, field := range v.items {
			got = append(got, string(field.data))
		}
		if !v.is('*') || !allBulks(v.items) || !reflect.DeepEqual(got, step.want) {
			t.Errorf("command = %q, want %q", got, step.want)
			return
		}
		if step.frame == "" {
			return
		}
		if _, err := io.WriteString(conn, step.frame); err != nil {
			t.Errorf("writing reply for %q: %v", step.want, err)
			return
		}
	}
	if b, err := in.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("expected connection close after last scripted command, got %v, %v", b, err)
	}
}

func startTCP(t *testing.T, handle func(net.Conn)) redisuri.Endpoint {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			handle(c)
		}
	}()
	t.Cleanup(func() {
		l.Close()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Error("fake Redis peer did not close")
		}
	})
	return redisuri.Endpoint{Host: "127.0.0.1", Port: fmt.Sprint(l.Addr().(*net.TCPAddr).Port)}
}

func tcpScript(t *testing.T, steps ...peerStep) redisuri.Endpoint {
	t.Helper()
	return startTCP(t, func(c net.Conn) { serveScript(t, c, steps) })
}

func pipeScript(t *testing.T, steps ...peerStep) *session {
	t.Helper()
	client, peer := net.Pipe()
	s := newSession(context.Background(), client, time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveScript(t, peer, steps)
	}()
	t.Cleanup(func() {
		s.close()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Error("fake Redis peer did not close")
		}
	})
	return s
}

func TestRedisHandshake(t *testing.T) {
	tests := []struct {
		name, username, password string
		db                       int32
		info, noTouch            string
		product, version, mode   string
		touch                    bool
	}{
		{"default nopass without SELECT", "", "", 0, respBulk("redis_version:6.0.0\r\nredis_mode:standalone\r\n"),
			"-ERR Unknown subcommand or wrong number of arguments for 'no-touch'.\r\n", "Redis", "6.0.0", "standalone", false},
		{"password default user", "", "fixture", 5, respBulk("redis_version:7.0.8\r\nredis_mode:standalone\r\n"),
			"-NOPERM fixture denial\r\n", "Redis", "7.0.8", "standalone", false},
		{"named", "reader", "fixture", 3, respBulk("redis_version:7.2.2\r\nredis_mode:standalone\r\n"),
			"+OK\r\n", "Redis", "7.2.2", "standalone", true},
		{"limited reader", "reader", "fixture", 0, "-NOPERM fixture denial\r\n",
			"-NOPERM fixture denial\r\n", "", "", "", false},
		{"missing metadata", "", "", 0, respBulk("# Server\r\nredis_version:rubbish\r\n"),
			"+OK\r\n", "Redis", "", "", true},
		{"conflicting metadata", "", "", 0, respBulk("redis_version:8.12.0\r\nredis_version:5.0.0\r\nredis_mode:other\r\n"),
			"+OK\r\n", "Redis", "", "", true},
		{"valkey redis_mode", "", "", 0, respBulk("redis_version:7.2.4\r\nserver_name:valkey\r\nvalkey_version:7.2.11\r\nredis_mode:standalone\r\n"),
			"+OK\r\n", "Valkey", "7.2.11", "standalone", true},
		{"valkey server_mode", "", "", 0, respBulk("server_name:valkey\r\nvalkey_version:8.1.4-dev\r\nserver_mode:standalone\r\n"),
			"+OK\r\n", "Valkey", "8.1.4", "standalone", true},
		{"newer Redis", "", "", 0, respBulk("server_name:redis\r\nredis_version:8.12.3\r\nredis_mode:standalone\r\n"),
			"+OK\r\n", "Redis", "8.12.3", "standalone", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var steps []peerStep
			if tc.username != "" {
				steps = append(steps, step("+OK\r\n", "AUTH", tc.username, tc.password))
			} else if tc.password != "" {
				steps = append(steps, step("+OK\r\n", "AUTH", tc.password))
			}
			steps = append(steps, step(tc.info, "INFO", "SERVER"))
			if tc.db != 0 {
				steps = append(steps, step("+OK\r\n", "SELECT", fmt.Sprint(tc.db)))
			}
			steps = append(steps, step(tc.noTouch, "CLIENT", "NO-TOUCH", "ON"))
			ep := tcpScript(t, steps...)
			ep.Username, ep.Password, ep.HasAuth, ep.PathDB = tc.username, tc.password, tc.password != "", "99"
			s, err := openSession(context.Background(), ep, tc.db)
			if err != nil {
				t.Fatal(err)
			}
			defer s.close()
			got := s.info
			if got.Product != tc.product || got.Version != tc.version || got.mode != tc.mode || got.NoTouch != tc.touch {
				t.Fatalf("server info = %+v", got)
			}
		})
	}
}

func TestRedisHandshakeFailures(t *testing.T) {
	for _, tc := range []struct {
		info   string
		db     int32
		reason string
	}{
		{"redis_version:5.9.8", 0, "version"},
		{"server_name:valkey\r\nvalkey_version:7.1.9", 0, "version"},
		{"redis_mode:sentinel", 0, "topology"},
		{"redis_mode:cluster", 0, "topology"},
		{"redis_mode:standalone\r\nserver_mode:cluster", 5, "topology"},
	} {
		ep := tcpScript(t, step(respBulk(tc.info), "INFO", "SERVER"))
		_, err := openSession(context.Background(), ep, tc.db)
		assertFailure(t, err, tc.reason)
	}
	for _, tc := range []struct{ frame, reason string }{
		{"-NOPERM permission refused\r\n", "select_access"},
		{"-ERR DB index is out of range\r\n", "database"},
		{"-ERR SELECT is not allowed in cluster mode\r\n", "topology"},
		{"-ERR unknown command 'SELECT'\r\n", "feature"},
		{":1\r\n", "protocol"},
		{"", "connect"},
	} {
		ep := tcpScript(t, step("-ERR fixture INFO refusal\r\n", "INFO", "SERVER"), step(tc.frame, "SELECT", "3"))
		_, err := openSession(context.Background(), ep, 3)
		assertFailure(t, err, tc.reason)
	}
	for _, tc := range []struct{ frame, reason string }{
		{"-WRONGPASS fixture password\r\n", "access"},
		{"-ERR AUTH <password> called without any password configured for the default user.\r\n", "access"},
		{"-ERR wrong number of arguments for 'auth' command\r\n", "acl"},
	} {
		ep := tcpScript(t, step(tc.frame, "AUTH", "user", "synthetic"))
		ep.HasAuth, ep.Username, ep.Password = true, "user", "synthetic"
		_, err := openSession(context.Background(), ep, 0)
		assertFailure(t, err, tc.reason)
	}
}

func TestRedisServerFailuresAndNoRedirect(t *testing.T) {
	other, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	for _, tc := range []struct{ frame, reason string }{
		{"-MOVED 12 " + other.Addr().String() + "\r\n", "topology"},
		{"-ASK 12 " + other.Addr().String() + "\r\n", "topology"},
		{"-CLUSTERDOWN fixture secret\r\n", "topology"},
		{"-NOAUTH fixture secret\r\n", "access"},
		{"-DENIED fixture secret\r\n", "access"},
		{"-NOPERM fixture secret\r\n", "access"},
		{"-WRONGTYPE fixture secret\r\n", "wrongtype"},
		{"-ERR fixture secret WRONGTYPE\r\n", "server"},
		{"-LOADING fixture secret\r\n", "server"},
		{"-BUSY fixture secret\r\n", "server"},
		{"+bad\n", "protocol"},
		{"", "connect"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			s := pipeScript(t, step(tc.frame, "GETRANGE", "k", "0", "1"))
			_, err := s.do(context.Background(), opGetrange, tokens("k", "0", "1")...)
			assertFailure(t, err, tc.reason)
			if strings.Contains(err.Error(), "fixture secret") || strings.Contains(err.Error(), other.Addr().String()) {
				t.Fatal("raw response surfaced")
			}
		})
	}
	other.SetDeadline(time.Now().Add(25 * time.Millisecond))
	if c, err := other.Accept(); c != nil || err == nil {
		if c != nil {
			c.Close()
		}
		t.Fatal("a redirect was dialed")
	}
}

func TestRedisCancellationAndDeadlines(t *testing.T) {
	for _, tc := range []struct {
		name             string
		whole, roundtrip time.Duration
		cancel           bool
		reason           string
	}{
		{"round trip", time.Second, 30 * time.Millisecond, false, "timeout"},
		{"whole operation", 30 * time.Millisecond, time.Second, false, "timeout"},
		{"cancellation", time.Second, time.Second, true, "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p := net.Pipe()
			defer p.Close()
			ctx, cancel := context.WithTimeout(context.Background(), tc.whole)
			defer cancel()
			s := newSession(ctx, c, tc.roundtrip)
			defer s.close()
			seen := make(chan struct{})
			go func() {
				readReply(bufio.NewReaderSize(p, maxLine), 0, maxReply)
				close(seen)
				if tc.cancel {
					cancel()
				}
			}()
			_, err := s.do(ctx, opDBSize)
			assertFailure(t, err, tc.reason)
			select {
			case <-seen:
			case <-time.After(time.Second):
				t.Fatal("fake peer did not observe write")
			}
		})
	}
	c, p := net.Pipe()
	defer p.Close()
	s := newSession(context.Background(), c, 30*time.Millisecond)
	defer s.close()
	_, err := s.do(context.Background(), opDBSize)
	assertFailure(t, err, "timeout")
}

func TestRedisCumulativeReplyBudget(t *testing.T) {
	v := respBulk(strings.Repeat("q", maxBulk))
	length := maxTotal - 3*len(v) - (len(v) - maxBulk)
	s := pipeScript(t, step(v, "INFO", "SERVER"), step(v, "INFO", "SERVER"), step(v, "INFO", "SERVER"),
		step(respBulk(strings.Repeat("q", length)), "INFO", "SERVER"))
	for range 4 {
		if _, err := s.do(context.Background(), opInfoServer); err != nil {
			t.Fatal(err)
		}
	}
	if s.remaining != 0 {
		t.Fatalf("budget balance: %d", s.remaining)
	}
	_, err := s.do(context.Background(), opInfoServer)
	assertFailure(t, err, "limit")
}

func localCertificate(t *testing.T, ip net.IP) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	x := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{ip}}
	der, err := x509.CreateCertificate(rand.Reader, x, x, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}

func TestRedisTLS(t *testing.T) {
	cert, roots := localCertificate(t, net.IPv4(127, 0, 0, 1))
	wrongCert, wrongRoots := localCertificate(t, net.IPv4(127, 0, 0, 2))
	for _, tc := range []struct {
		name, reason string
		cert         tls.Certificate
		roots        *x509.CertPool
	}{
		{"trusted", "", cert, roots},
		{"unknown CA", "tls", cert, x509.NewCertPool()},
		{"incorrect name", "tls", wrongCert, wrongRoots},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ep := startTCP(t, func(c net.Conn) {
				c.SetDeadline(time.Now().Add(time.Second))
				secure := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{tc.cert}})
				if err := secure.Handshake(); err == nil {
					if tc.reason != "" {
						t.Error("TLS handshake unexpectedly succeeded")
						return
					}
					serveScript(t, secure, []peerStep{step(":3\r\n", "DBSIZE")})
				}
			})
			ep.TLS = true
			conn, err := dialEndpoint(context.Background(), ep, time.Second, &tls.Config{RootCAs: tc.roots})
			if tc.reason != "" {
				assertFailure(t, err, tc.reason)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			s := newSession(context.Background(), conn, time.Second)
			defer s.close()
			v, err := s.do(context.Background(), opDBSize)
			if err != nil || v.integer != 3 {
				t.Fatalf("TLS reply = %+v, %v", v, err)
			}
		})
	}
	t.Run("no downgrade", func(t *testing.T) {
		ep := startTCP(t, func(c net.Conn) {
			c.SetDeadline(time.Now().Add(time.Second))
			var head [5]byte
			if _, err := io.ReadFull(c, head[:]); err != nil || head[0] != 0x16 {
				t.Errorf("expected TLS client hello, got %v, %v", head, err)
				return
			}
			io.CopyN(io.Discard, c, int64(binary.BigEndian.Uint16(head[3:])))
			io.WriteString(c, "+OK\r\n")
			io.Copy(io.Discard, c)
		})
		ep.TLS = true
		_, err := dialEndpoint(context.Background(), ep, time.Second, nil)
		assertFailure(t, err, "tls")
	})
	t.Run("handshake deadline", func(t *testing.T) {
		ep := startTCP(t, func(c net.Conn) {
			c.SetDeadline(time.Now().Add(time.Second))
			io.Copy(io.Discard, c)
		})
		ep.TLS = true
		_, err := dialEndpoint(context.Background(), ep, 30*time.Millisecond, nil)
		assertFailure(t, err, "timeout")
	})
}
