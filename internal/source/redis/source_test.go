package redis

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const neverAnswers = "HANG"

// fakeServer speaks enough RESP to log which connection received which command.
type fakeServer struct {
	secure *tls.Config

	mu        sync.Mutex
	addresses []string
	log       []string
	conns     []net.Conn
	ended     int
	closed    bool
}

func (s *fakeServer) DialContext(ctx context.Context, _, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	near, far := net.Pipe()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addresses = append(s.addresses, address)
	s.conns = append(s.conns, far)
	number := len(s.conns)
	go s.serve(number, far)
	return near, nil
}

func (s *fakeServer) Close() error {
	s.closed = true
	return nil
}

func (s *fakeServer) serve(number int, conn net.Conn) {
	defer func() {
		conn.Close()
		s.mu.Lock()
		s.ended++
		s.mu.Unlock()
	}()
	if s.secure != nil {
		conn = tls.Server(conn, s.secure)
	}
	requests := bufio.NewReader(conn)
	for {
		args, err := readRequest(requests)
		if err != nil {
			return
		}
		s.mu.Lock()
		s.log = append(s.log, fmt.Sprintf("%d:%s", number, strings.Join(args, " ")))
		s.mu.Unlock()
		reply := "+OK\r\n"
		switch strings.ToUpper(args[0]) {
		case "HELLO":
			reply = "%1\r\n+proto\r\n:3\r\n"
		case "CUT":
			return
		case "FAIL":
			reply = "-ERR no luck\r\n"
		case neverAnswers:
			continue
		}
		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

func readRequest(r *bufio.Reader) ([]string, error) {
	count, err := readSize(r)
	if err != nil {
		return nil, err
	}
	args := make([]string, count)
	for i := range args {
		size, err := readSize(r)
		if err != nil {
			return nil, err
		}
		text := make([]byte, size+len(lineEnd))
		if _, err := io.ReadFull(r, text); err != nil {
			return nil, err
		}
		args[i] = string(text[:size])
	}
	return args, nil
}

func readSize(r *bufio.Reader) (int, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(line[1:]))
}

func (s *fakeServer) commands(name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []string
	for _, line := range s.log {
		if _, cmd, _ := strings.Cut(line, ":"); strings.HasPrefix(cmd, name) {
			found = append(found, line)
		}
	}
	return found
}

func (s *fakeServer) cutAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.conns {
		conn.Close()
	}
}

func (s *fakeServer) open() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns) - s.ended
}

func open(t *testing.T, cfg config.Source, dialer dial.Dialer) *Source {
	t.Helper()
	cfg.Engine = config.Redis
	s, err := New(cfg, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close the source: %v", err)
		}
	})
	return s
}

func execute(ctx context.Context, t *testing.T, s *Source, query string) (string, error) {
	t.Helper()
	return executeIn(ctx, t, s, "", query)
}

func executeIn(ctx context.Context, t *testing.T, s *Source, database, query string) (string, error) {
	t.Helper()
	out := newEncoder(s.mode)
	if err := s.Execute(ctx, source.Request{Query: jsontext.Value(query), Database: database}, out); err != nil {
		out.Release()
		return "", err
	}
	return finish(t, out), nil
}

func expect(t *testing.T, s *Source, database, query, want string) {
	t.Helper()
	if got, err := executeIn(t.Context(), t, s, database, query); err != nil || got != want {
		t.Errorf("%s in database %q = %s, %v; want %s", query, database, got, err, want)
	}
}

const ok = `{"result":"OK"}`

func TestRefusalsHappenBeforeConnecting(t *testing.T) {
	t.Parallel()

	server := new(fakeServer)
	s := open(t, config.Source{}, server)
	for query, want := range map[string]string{
		`["SET","k","v"]`: "SET is not a read command; use execute",
		`["SELECT","3"]`:  "`database` argument",
		`["MONITOR"]`:     "MONITOR is not supported",
		`[]`:              "command is empty",
	} {
		out := newEncoder("")
		if err := s.Query(t.Context(), source.Request{Query: jsontext.Value(query)}, out); !failsWith(err, want) {
			t.Errorf("Query(%s) = %v, want %q", query, err, want)
		}
		out.Release()
	}
	for query, want := range map[string]string{`["SELECT","3"]`: "`database` argument", `["MULTI"]`: "MULTI is not supported"} {
		if _, err := execute(t.Context(), t, s, query); !failsWith(err, want) {
			t.Errorf("Execute(%s) = %v, want %q", query, err, want)
		}
	}
	if _, err := executeIn(t.Context(), t, s, "-1", `["GET","k"]`); !failsWith(err, `database "-1"`) {
		t.Errorf("a negative database = %v", err)
	}
	if len(server.addresses) > 0 {
		t.Errorf("connected %d times", len(server.addresses))
	}
}

func TestConnectionSetup(t *testing.T) {
	t.Parallel()

	server := new(fakeServer)
	s := open(t, config.Source{Host: "db.example.com", User: "u", Password: "p@:/", Database: "3"}, server)
	expect(t, s, "", `["A"]`, ok)
	expect(t, s, "0", `["B"]`, ok)
	expect(t, s, "", `["C"]`, ok)

	want := []string{
		"1:hello 3 auth u p@:/", "1:select 3", "1:ping", "1:A",
		"2:hello 3 auth u p@:/", "2:ping", "2:B",
		"1:ping", "1:C",
	}
	if !slices.Equal(server.log, want) {
		t.Errorf("server received %q, want %q", server.log, want)
	}
	if want := []string{"db.example.com:6379", "db.example.com:6379"}; !slices.Equal(server.addresses, want) {
		t.Errorf("dialled %q, want %q", server.addresses, want)
	}
}

func TestLostConnectionIsReplacedWithoutRepeatingCommands(t *testing.T) {
	t.Parallel()

	server := new(fakeServer)
	s := open(t, config.Source{}, server)
	expect(t, s, "", `["A"]`, ok)
	server.cutAll()
	expect(t, s, "", `["B"]`, ok)
	if got := server.commands("B"); !slices.Equal(got, []string{"2:B"}) {
		t.Errorf("B was received as %q", got)
	}

	if _, err := execute(t.Context(), t, s, `["CUT"]`); !failsWith(err, "send CUT to redis") {
		t.Errorf("a connection cut during a command = %v", err)
	}
	if got := server.commands("CUT"); len(got) != 1 {
		t.Errorf("CUT was sent %d times: %q", len(got), got)
	}
	expect(t, s, "", `["C"]`, ok)
}

func TestErrorReplyKeepsTheConnection(t *testing.T) {
	t.Parallel()

	server := new(fakeServer)
	s := open(t, config.Source{}, server)
	if _, err := execute(t.Context(), t, s, `["FAIL"]`); !failsWith(err, "FAIL: ERR no luck") {
		t.Errorf("error reply = %v", err)
	}
	expect(t, s, "", `["A"]`, ok)
	if len(server.conns) != 1 {
		t.Errorf("opened %d connections, want 1", len(server.conns))
	}
}

func TestBlockedCommand(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]struct {
		limit func(context.Context) (context.Context, context.CancelFunc)
		want  error
	}{
		"cancelled": {limit: context.WithCancel, want: context.Canceled},
		"timed out": {
			limit: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Hour)
			},
			want: context.DeadlineExceeded,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				server := new(fakeServer)
				s := open(t, config.Source{}, server)
				ctx, cancel := end.limit(t.Context())
				defer cancel()
				blocked := make(chan error, 1)
				go func() {
					_, err := execute(ctx, t, s, `["HANG"]`)
					blocked <- err
				}()
				synctest.Wait()

				expect(t, s, "", `["A"]`, ok)
				if errors.Is(end.want, context.Canceled) {
					cancel()
				}
				if err := <-blocked; !errors.Is(err, end.want) {
					t.Errorf("blocked call ended with %v, want %v", err, end.want)
				}
				synctest.Wait()
				if got := server.commands("HANG"); !slices.Equal(got, []string{"1:HANG"}) {
					t.Errorf("HANG was received as %q", got)
				}
				expect(t, s, "", `["B"]`, ok)
				if got := server.commands("B"); slices.Equal(got, []string{"1:B"}) {
					t.Error("the blocked connection was reused")
				}
			})
		})
	}
}

func TestIdleConnections(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		server := new(fakeServer)
		s := open(t, config.Source{}, server)
		for database := range 3 * maxIdleLinks {
			expect(t, s, strconv.Itoa(database), `["A"]`, ok)
		}
		synctest.Wait()
		if got := server.open(); got != maxIdleLinks {
			t.Errorf("%d connections are open, want %d", got, maxIdleLinks)
		}
		time.Sleep(idleTimeout)
		synctest.Wait()
		if got := server.open(); got != 0 {
			t.Errorf("%d idle connections were not closed", got)
		}
		expect(t, s, "", `["A"]`, ok)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if server.open() != 0 || !server.closed {
			t.Errorf("Close left %d connections; dialer closed: %t", server.open(), server.closed)
		}
	})
}

func TestBusyConnectionsAreBounded(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := open(t, config.Source{}, new(fakeServer))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var blocked sync.WaitGroup
		for range maxBusyLinks {
			blocked.Go(func() {
				if _, err := execute(ctx, t, s, `["HANG"]`); !errors.Is(err, context.Canceled) {
					t.Errorf("HANG = %v", err)
				}
			})
		}
		synctest.Wait()
		waiting, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if _, err := execute(waiting, t, s, `["A"]`); !errors.Is(err, context.DeadlineExceeded) || !failsWith(err, "busy redis connections") {
			t.Errorf("a call beyond the limit = %v", err)
		}
		cancel()
		blocked.Wait()
		expect(t, s, "", `["A"]`, ok)
	})
}

type stalledDialer struct{ fakeServer }

func (*stalledDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestConnectTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		seconds := uint32(3)
		s := open(t, config.Source{ConnectTimeoutSeconds: &seconds, Password: "hunter2"}, new(stalledDialer))
		started := time.Now()
		err := s.Ping(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) || !failsWith(err, "connect to redis at 127.0.0.1:6379, database 0") {
			t.Errorf("Ping = %v", err)
		}
		if took := time.Since(started); took != 3*time.Second {
			t.Errorf("gave up after %s", took)
		}
	})
}

func TestTLSUsesTheOriginalHostName(t *testing.T) {
	t.Parallel()

	const host = "db.example.com"
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{host}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	server := &fakeServer{secure: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}}
	s := open(t, config.Source{DSN: "rediss://" + host}, server)
	if err := s.Ping(t.Context()); !failsWith(err, "certificate") {
		t.Errorf("an untrusted certificate = %v", err)
	}

	trusted := x509.NewCertPool()
	trusted.AddCert(certificate)
	s.pool.endpoint.tls.RootCAs = trusted
	expect(t, s, "", `["A"]`, ok)
}
