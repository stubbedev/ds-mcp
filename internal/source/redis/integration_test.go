//go:build integration

package redis

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	containerMemory  = 256 << 20
	containerTimeout = 50 * time.Second
	awkwardPassword  = "p@ss:w/rd#1?x=%41 "
)

// server is a dialer as well: docker may publish another port after a restart.
type server struct {
	container *testcontainers.DockerContainer
	address   atomic.Pointer[string]
}

func (s *server) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	return new(net.Dialer).DialContext(ctx, network, *s.address.Load())
}

func (*server) Close() error { return nil }

func (s *server) locate(ctx context.Context, t *testing.T) {
	t.Helper()
	address, err := s.container.PortEndpoint(ctx, "6379/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	s.address.Store(&address)
}

func start(t *testing.T, image, program string) *server {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), containerTimeout)
	defer cancel()
	c, err := testcontainers.Run(
		ctx, image,
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithCmd(program, "--save", "", "--appendonly", "no", "--enable-debug-command", "yes"),
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
			host.Memory = containerMemory
			host.MemorySwap = containerMemory
		}),
		testcontainers.WithWaitStrategy(wait.ForLog("Ready to accept connections")),
	)
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	s := &server{container: c}
	s.locate(ctx, t)
	return s
}

func TestIntegration(t *testing.T) {
	t.Parallel()

	for image, program := range map[string]string{"redis:8": "redis-server", "valkey/valkey:8": "valkey-server"} {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			db := start(t, image, program)
			t.Run("replies", func(t *testing.T) { testReplies(t, db) })
			t.Run("schema", func(t *testing.T) { testSchema(t, db) })
			t.Run("redaction", func(t *testing.T) { testRedaction(t, db) })
			t.Run("databases", func(t *testing.T) { testDatabases(t, db) })
			t.Run("credentials", func(t *testing.T) { testCredentials(t, db) })
			t.Run("blocking", func(t *testing.T) { testBlocking(t, db) })
			t.Run("restart", func(t *testing.T) { testRestart(t, db) })
		})
	}
}

func do(t *testing.T, s *Source, line string) string {
	t.Helper()
	got, err := execute(t.Context(), t, s, `["`+strings.Join(strings.Split(line, " "), `","`)+`"]`)
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	return got
}

func testReplies(t *testing.T, db *server) {
	s := open(t, config.Source{}, db)
	do(t, s, "HSET order z 1 a 2 m 3 b 4")
	do(t, s, "ZADD ranks 1.5 a 2 b inf c")
	do(t, s, "XADD stream 1-1 k v")
	do(t, s, "RPUSH list a b")
	do(t, s, "SADD set a")
	do(t, s, "SET text héllo")
	do(t, s, "SETBIT bits 0 1")
	for query, want := range map[string]string{
		`["PING"]`:                                                  `"PONG"`,
		`["GET","text"]`:                                            `"héllo"`,
		`["GET","nope"]`:                                            `null`,
		`["GET","bits"]`:                                            `"0x80"`,
		`["STRLEN","text"]`:                                         `6`,
		`["MGET","text","nope"]`:                                    `["héllo",null]`,
		`["LRANGE","list",0,-1]`:                                    `["a","b"]`,
		`["SMEMBERS","set"]`:                                        `["a"]`,
		`["HGETALL","order"]`:                                       `{"z":"1","a":"2","m":"3","b":"4"}`,
		`["HGETALL","nope"]`:                                        `{}`,
		`["CONFIG","GET","appendonly"]`:                             `{"appendonly":"no"}`,
		`["ZSCORE","ranks","a"]`:                                    `1.5`,
		`["ZSCORE","ranks","c"]`:                                    `"inf"`,
		`["XRANGE","stream","-","+"]`:                               `[["1-1",["k","v"]]]`,
		`["XREAD","STREAMS","stream","0"]`:                          `{"stream":[["1-1",["k","v"]]]}`,
		`["DEBUG","PROTOCOL","DOUBLE"]`:                             `3.141`,
		`["DEBUG","PROTOCOL","BIGNUM"]`:                             `"1234567999999999999999999999999999999"`,
		`["DEBUG","PROTOCOL","NULL"]`:                               `null`,
		`["DEBUG","PROTOCOL","TRUE"]`:                               `true`,
		`["DEBUG","PROTOCOL","FALSE"]`:                              `false`,
		`["DEBUG","PROTOCOL","VERBATIM"]`:                           `"This is a verbatim\nstring"`,
		`["DEBUG","PROTOCOL","SET"]`:                                `[0,1,2]`,
		`["DEBUG","PROTOCOL","MAP"]`:                                `{"0":false,"1":true,"2":false}`,
		`["DEBUG","PROTOCOL","ATTRIB"]`:                             `"Some real reply following the attribute"`,
		`["EVAL","return {1, redis.error_reply('ERR no'), 'x'}",0]`: `[1,"error: ERR no","x"]`,
	} {
		expect(t, s, "", query, `{"result":`+want+`}`)
	}
	if _, err := execute(t.Context(), t, s, `["LRANGE","text",0,1]`); !failsWith(err, "LRANGE: WRONGTYPE") {
		t.Errorf("wrong type = %v", err)
	}
	do(t, s, "FLUSHALL")
}

func testSchema(t *testing.T, db *server) {
	s := open(t, config.Source{}, db)
	do(t, s, "SET greeting hello")
	for table, want := range map[string]string{
		"greeting": `{"engine":"redis","key":"greeting","type":"string","ttl":-1}`,
		"":         `{"engine":"redis","keyspace":"# Keyspace\r\ndb0:keys=1`,
	} {
		out := newEncoder("")
		if err := s.Schema(t.Context(), "", table, out); err != nil {
			t.Fatal(err)
		}
		if got := finish(t, out); !strings.HasPrefix(got, strings.ReplaceAll(want, "\r\n", `\r\n`)) {
			t.Errorf("schema of %q = %s, want %s", table, got, want)
		}
	}
}

func testRedaction(t *testing.T, db *server) {
	plain := open(t, config.Source{}, db)
	do(t, plain, "HSET u password hunter2 age 3")
	do(t, plain, "XADD s 1-1 password hunter2")
	do(t, plain, "HSET sorted:1 password hunter2")
	do(t, plain, "RPUSH ids 1")
	queries := []string{
		"HGETALL u", "HGET u password", "HMGET u age password", "HVALS u", "HSCAN u 0", "HRANDFIELD u 2 WITHVALUES",
		"XRANGE s - +", "XREVRANGE s + -", "XREAD STREAMS s 0", "XINFO STREAM s", "XINFO STREAM s FULL",
		"SORT_RO ids BY nosort GET sorted:*->password",
	}
	for _, mode := range []config.PIIMode{config.PIIRedact, config.PIIHash, config.PIIDrop} {
		s := open(t, config.Source{PII: &config.PIIRules{Mode: mode}}, db)
		for _, query := range queries {
			if got := do(t, s, query); strings.Contains(got, "hunter2") {
				t.Errorf("%s in mode %s leaks: %s", query, mode, got)
			}
		}
	}
}

func testDatabases(t *testing.T, db *server) {
	fields := open(t, config.Source{Database: "3"}, db)
	dsn := open(t, config.Source{DSN: "redis://original.example.com/3"}, db)
	overridden := open(t, config.Source{DSN: "redis://original.example.com/3", Database: "4"}, db)
	for _, index := range []string{"3", "4", "5"} {
		if _, err := executeIn(t.Context(), t, fields, index, `["SET","where",`+index+`]`); err != nil {
			t.Fatal(err)
		}
	}
	where := `["GET","where"]`
	expect(t, fields, "", where, `{"result":"3"}`)
	expect(t, dsn, "", where, `{"result":"3"}`)
	expect(t, overridden, "", where, `{"result":"4"}`)
	expect(t, dsn, "5", where, `{"result":"5"}`)
	expect(t, dsn, "", where, `{"result":"3"}`)
	if _, err := execute(t.Context(), t, dsn, `["SELECT","5"]`); !failsWith(err, "`database` argument") {
		t.Errorf("SELECT = %v", err)
	}
	expect(t, dsn, "", where, `{"result":"3"}`)
	if _, err := executeIn(t.Context(), t, dsn, "4000", where); !failsWith(err, "DB index is out of range") {
		t.Errorf("database 4000 = %v", err)
	}
}

func testCredentials(t *testing.T, db *server) {
	admin := open(t, config.Source{}, db)
	setUser := func(rules ...string) {
		t.Helper()
		if _, err := execute(t.Context(), t, admin, `["ACL","SETUSER","`+strings.Join(rules, `","`)+`"]`); err != nil {
			t.Fatal(err)
		}
	}
	setUser("limited", "on", ">"+awkwardPassword, "~*", "+get", "+acl|whoami", "+select")
	setUser("open", "on", "nopass", "~*", "+@all")
	for user, password := range map[string]string{"limited": awkwardPassword, "open": ""} {
		s := open(t, config.Source{User: user, Password: password, Database: "2"}, db)
		expect(t, s, "", `["ACL","WHOAMI"]`, `{"result":"`+user+`"}`)
		expect(t, s, "", `["ACL","WHOAMI"]`, `{"result":"`+user+`"}`)
	}
	wrong := open(t, config.Source{User: "limited", Password: "hunter2"}, db)
	if err := wrong.Ping(t.Context()); !failsWith(err, "WRONGPASS") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("a wrong password = %v", err)
	}
	setUser("default", ">"+awkwardPassword, "resetpass", ">"+awkwardPassword)
	anonymous := open(t, config.Source{}, db)
	if err := anonymous.Ping(t.Context()); !failsWith(err, "NOAUTH") {
		t.Errorf("no password = %v", err)
	}
	s := open(t, config.Source{Password: awkwardPassword}, db)
	if err := s.Ping(t.Context()); err != nil {
		t.Errorf("a password that needs escaping: %v", err)
	}
	do(t, s, "ACL SETUSER default nopass")
}

func testBlocking(t *testing.T, db *server) {
	s := open(t, config.Source{}, db)
	do(t, s, "SET k v")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queries := []string{`["XREAD","BLOCK",0,"STREAMS","nostream","$"]`, `["BLPOP","queue",0]`}
	ended := make(chan error, len(queries))
	for _, query := range queries {
		go func() {
			_, err := execute(ctx, t, s, query)
			ended <- err
		}()
	}
	awaitBlocked(t, s, "blocked_clients:2")
	started := time.Now()
	expect(t, s, "", `["GET","k"]`, `{"result":"v"}`)
	if took := time.Since(started); took > time.Second {
		t.Errorf("a call next to blocked ones took %s", took)
	}
	cancel()
	for range queries {
		if err := <-ended; !errors.Is(err, context.Canceled) {
			t.Errorf("a cancelled command = %v", err)
		}
	}
	awaitBlocked(t, s, "blocked_clients:0")
	do(t, s, "RPUSH queue job")
	expect(t, s, "", `["LPOP","queue"]`, `{"result":"job"}`)

	short, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if _, err := execute(short, t, s, queries[0]); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a timed out command = %v", err)
	}
	expect(t, s, "", `["GET","k"]`, `{"result":"v"}`)
}

func awaitBlocked(t *testing.T, s *Source, want string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if strings.Contains(do(t, s, "INFO clients"), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server never reported %s", want)
		}
	}
}

func testRestart(t *testing.T, db *server) {
	s := open(t, config.Source{}, db)
	do(t, s, "PING")
	ctx, cancel := context.WithTimeout(t.Context(), containerTimeout)
	defer cancel()
	if err := db.container.Stop(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(ctx); err == nil {
		t.Error("Ping succeeded while the server was down")
	}
	if err := db.container.Start(ctx); err != nil {
		t.Fatal(err)
	}
	db.locate(ctx, t)
	for open(t, config.Source{}, db).Ping(ctx) != nil {
		if ctx.Err() != nil {
			t.Fatal("the server did not come back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	expect(t, s, "", `["INCR","counter"]`, `{"result":1}`)
	expect(t, s, "", `["GET","counter"]`, `{"result":"1"}`)
}
