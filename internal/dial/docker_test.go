package dial

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
)

type fakeDocker struct {
	mu        sync.Mutex
	published map[string]string
	ips       string
	failure   error
	calls     []string
}

func (f *fakeDocker) run(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.failure != nil {
		return nil, f.failure
	}
	if args[0] == "inspect" {
		return []byte(f.ips), nil
	}
	published, ok := f.published[args[len(args)-1]]
	if !ok {
		return nil, &exec.ExitError{Stderr: []byte("no public port")}
	}
	return []byte(published), nil
}

func (f *fakeDocker) publish(port, at string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published[port] = at
}

func containerDialerFor(f *fakeDocker, port uint16) *containerDialer {
	return newContainerDialer(config.Docker{Container: "db-1", Port: port}, waitLimit, f.run, discard)
}

func TestPublishedAddress(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"0.0.0.0:32768\n[::]:32768\n": "127.0.0.1:32768",
		"[::]:32768\n":                "127.0.0.1:32768",
		":::32768\n":                  "127.0.0.1:32768",
		"192.168.1.5:5433\n":          "192.168.1.5:5433",
		"[::1]:5433\n":                "[::1]:5433",
		"noise\n127.0.0.1:5433\n":     "127.0.0.1:5433",
		"":                            "",
		"0.0.0.0:99999\n":             "",
	}
	for output, want := range tests {
		got, ok := publishedAddress(output)
		if ok != (want != "") || (ok && got != netip.MustParseAddrPort(want)) {
			t.Errorf("publishedAddress(%q) = %v, %t; want %q", output, got, ok, want)
		}
	}
}

func TestContainerResolve(t *testing.T) {
	t.Parallel()
	exit := &exec.ExitError{Stderr: []byte("No such container: db-1\n")}
	tests := map[string]struct {
		docker  *fakeDocker
		want    string
		wantErr []string
	}{
		"published port": {
			docker: &fakeDocker{published: map[string]string{"5432/tcp": "0.0.0.0:32768\n"}},
			want:   "127.0.0.1:32768",
		},
		"container IP": {docker: &fakeDocker{ips: "172.18.0.2 10.0.0.2 \n"}, want: "172.18.0.2:5432"},
		"first network without an IP": {
			docker: &fakeDocker{ips: "invalid IP 10.0.0.2 \n"}, want: "10.0.0.2:5432",
		},
		"no network": {
			docker:  &fakeDocker{ips: " \n"},
			wantErr: []string{`"db-1"`, "port 5432 is not published", "no network IP"},
		},
		"no container": {docker: &fakeDocker{failure: exit}, wantErr: []string{"No such container: db-1"}},
		"no docker": {
			docker:  &fakeDocker{failure: &exec.Error{Name: "docker", Err: exec.ErrNotFound}},
			wantErr: []string{"is it installed and on PATH?", "db-1"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := containerDialerFor(tt.docker, 0).resolve(t.Context(), 5432)
			if tt.wantErr != nil {
				requireError(t, err, tt.wantErr...)
				return
			}
			if err != nil || got.String() != tt.want {
				t.Errorf("resolved to %v, %v; want %s", got, err, tt.want)
			}
		})
	}
}

func TestContainerDialUsesTheConfiguredPort(t *testing.T) {
	t.Parallel()
	docker := &fakeDocker{published: map[string]string{
		"5432/tcp": "127.0.0.1:1",
		"6000/tcp": startService(t, echo),
	}}
	conn := mustDial(t, containerDialerFor(docker, 6000), "localhost:5432")
	requireEcho(t, conn)
	if got := conn.RemoteAddr().String(); got != "localhost:5432" {
		t.Errorf("remote address is %s, want the dialed one", got)
	}
}

func TestContainerDialResolvesAgainAfterARestart(t *testing.T) {
	t.Parallel()
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	docker := &fakeDocker{published: map[string]string{"5432/tcp": first.Addr().String()}}
	d := containerDialerFor(docker, 0)
	mustDial(t, d, databaseAddr)
	mustDial(t, d, databaseAddr)
	lookup := "port -- db-1 5432/tcp"
	if !slices.Equal(docker.calls, []string{lookup}) {
		t.Fatalf("ran %q, want one lookup", docker.calls)
	}

	first.Close()
	docker.publish("5432/tcp", startService(t, echo))
	requireEcho(t, mustDial(t, d, databaseAddr))
	requireEcho(t, mustDial(t, d, databaseAddr))
	if !slices.Equal(docker.calls, []string{lookup, lookup}) {
		t.Errorf("ran %q, want two lookups", docker.calls)
	}
}

func TestContainerDialStopsWithTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	killed := func(ctx context.Context, _ ...string) ([]byte, error) {
		<-ctx.Done()
		return nil, &exec.ExitError{}
	}
	d := newContainerDialer(config.Docker{Container: "db-1"}, waitLimit, killed, discard)
	if _, err := d.DialContext(ctx, "tcp", databaseAddr); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error is %v, want %v", err, context.DeadlineExceeded)
	}
}

func TestDirectDial(t *testing.T) {
	t.Parallel()
	d, err := New(config.Source{Engine: config.Postgres}, discard)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	conn := mustDial(t, d, startService(t, func(conn net.Conn) { io.Copy(conn, conn) }))
	requireEcho(t, conn)
}

func TestNewChoosesTheDialer(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		cfg  config.Source
		want func(Dialer) bool
	}{
		"direct": {config.Source{}, func(d Dialer) bool { _, ok := d.(direct); return ok }},
		"ssh": {
			config.Source{SSH: &config.SSH{Host: "h", Port: 22, User: testUser, InsecureIgnoreHostKey: true}},
			func(d Dialer) bool { _, ok := d.(*sshDialer); return ok },
		},
		"docker": {
			config.Source{Docker: &config.Docker{Container: "db-1"}},
			func(d Dialer) bool { _, ok := d.(*containerDialer); return ok },
		},
	}
	for name, tt := range tests {
		d, err := New(tt.cfg, discard)
		if err != nil || !tt.want(d) {
			t.Errorf("%s: got %T, %v", name, d, err)
		}
	}
}
