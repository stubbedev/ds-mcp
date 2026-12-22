//go:build parity

package parity

import (
	"fmt"
	"testing"
)

const (
	issueReconnect    = 34
	issueSharedLink   = 35
	issueCredentials  = 36
	awkwardUser       = "limited"
	awkwardPassword   = "p@ss:w/rd#1?x=%41"
	sourceProxied     = "proxied"
	sourceSwitched    = "switched"
	sourceBlocked     = "blocked"
	sourceDSNDatabase = "dsn_database"
	sourceDSNOther    = "dsn_overridden"
	sourceACL         = "acl"
)

func TestRedis(t *testing.T) {
	t.Parallel()
	testRedis(t, engineRedis, imageRedis, "redis-server")
}

func TestValkey(t *testing.T) {
	t.Parallel()
	testRedis(t, engineValkey, imageValkey, "valkey-server")
}

func result(value string) string { return `{"result":` + value + `}` }

func testRedis(t *testing.T, kind, imageName, server string) {
	c := startContainer(t, image{
		name: imageName, port: portRedis, memory: 256 * megabyte,
		cmd:   []string{server, "--save", "", "--appendonly", "no"},
		ready: logged("Ready to accept connections", 1),
	})
	hash := func(flat, mapped string) string { return result(perImplementation(flat, mapped)) }
	e := engine{
		kind:       kind,
		connection: object{"host": c.host, "port": c.port},
		container:  c.GetContainerID(),
		setup: []any{
			raw(`["SET","greeting","hello"]`),
			raw(`["SET","note","call +45 12 34 56 78 or z@y.co"]`),
			raw(`["SET","binary","blåbær"]`),
			raw(`["SET","count",41]`),
			raw(`["HSET","u:1","password","hunter2","age","3"]`),
			raw(`["RPUSH","list","a","b"]`),
			raw(`["SADD","set","a"]`),
			raw(`["ZADD","ranks","1.5","a","2","b"]`),
			raw(`["GEOADD","places","13.361389","38.115556","p"]`),
			raw(`["XADD","stream","1-1","k","v"]`),
		},
		contents:    `{"engine":"` + kind + `","keyspace":"$any"}`,
		table:       "greeting",
		description: `{"engine":"` + kind + `","key":"greeting","type":"string","ttl":-1}`,
		read:        exchange{payload: raw(`["GET","greeting"]`), want: result(`"hello"`)},
		reads: []exchange{
			{name: "of text", payload: raw(`["GET","binary"]`), want: result(`"blåbær"`)},
			{name: "of an integer stored as text", payload: raw(`["GET","count"]`), want: result(`"41"`)},
			{name: "of a missing key", payload: raw(`["GET","nope"]`), want: result("null")},
			{name: "answered with an integer", payload: raw(`["STRLEN","greeting"]`), want: result("5")},
			{name: "answered with a status", payload: raw(`["PING"]`), want: result(`"PONG"`)},
			{name: "with a lower-case command", payload: raw(`["get","greeting"]`), want: result(`"hello"`)},
			{name: "MGET with a hole", payload: raw(`["MGET","greeting","nope"]`), want: result(`["hello",null]`)},
			{name: "LRANGE", payload: raw(`["LRANGE","list",0,-1]`), want: result(`["a","b"]`)},
			{name: "SMEMBERS", payload: raw(`["SMEMBERS","set"]`), want: result(`["a"]`)},
			{name: "SISMEMBER", payload: raw(`["SISMEMBER","set","a"]`), want: result("1")},
			{name: "HGETALL is an object under RESP3", payload: raw(`["HGETALL","u:1"]`), want: hash(`["password","hunter2","age","3"]`, `{"password":"hunter2","age":"3"}`)},
			{name: "HGETALL of a missing key", payload: raw(`["HGETALL","nope"]`), want: hash("[]", "{}")},
			{name: "CONFIG GET is an object under RESP3", payload: raw(`["CONFIG","GET","appendonly"]`), want: hash(`["appendonly","no"]`, `{"appendonly":"no"}`)},
			{name: "XRANGE", payload: raw(`["XRANGE","stream","-","+"]`), want: result(`[["1-1",["k","v"]]]`)},
			{name: "of a non-UTF-8 value", payload: raw(`["DUMP","nope"]`), want: result("null")},
		},
		write:       raw(`["SET","written","1"]`),
		writeResult: result(`"OK"`),
		written:     raw(`["EXISTS","written"]`),
		before:      result("0"),
		after:       result("1"),
		sensitive:   raw(`["GET","note"]`),
		redacted:    result(`"call [redacted] or [redacted]"`),
		hashed:      result(`"call ` + hashedPhone + ` or ` + hashedOther + `"`),
		absent:      result(`"call [redacted] or [redacted]"`),
	}
	s := e.run(t)
	runChecks(
		t,
		s.refuses("query refuses CONFIG SET", toolQuery, onSource(sourceWritable, raw(`["CONFIG","SET","maxmemory","0"]`)), toolExecute),
		s.refuses("query of the wrong type", toolQuery, onSource(sourceWritable, raw(`["LRANGE","greeting",0,1]`)), "WRONGTYPE"),
		s.refuses("query without a command", toolQuery, onSource(sourceWritable, raw(`[]`))),
		s.refuses("query payload that is not an array", toolQuery, onSource(sourceWritable, raw(`{"GET":"greeting"}`))),
		s.refuses("query with a nested argument", toolQuery, onSource(sourceWritable, raw(`["GET",["greeting"]]`))),
		s.expects("query in another database", toolQuery, with(onSource(sourceWritable, raw(`["GET","greeting"]`)), "database", "1"), result("null")),
		s.conceals("pii in HGETALL", toolQuery, onSource(sourceRedact, raw(`["HGETALL","u:1"]`)), "hunter2").forIssue(issueErrorPII),
		s.conceals("pii in HGET", toolQuery, onSource(sourceRedact, raw(`["HGET","u:1","password"]`)), "hunter2").forIssue(issueErrorPII),
		s.conceals("pii in HMGET", toolQuery, onSource(sourceRedact, raw(`["HMGET","u:1","age","password"]`)), "hunter2").forIssue(issueErrorPII),
	)
	testRedisConnections(t, e, c)
}

func testRedisConnections(t *testing.T, e engine, c runningContainer) {
	t.Helper()
	proxy := startProxy(t, c.address())
	named := object{
		sourceWritable:    e.source(nil),
		sourceProxied:     e.source(object{"port": proxy.port()}),
		sourceDSNDatabase: object{"engine": e.kind, "dsn": fmt.Sprintf("redis://%s/3", c.address())},
		sourceDSNOther:    object{"engine": e.kind, "dsn": fmt.Sprintf("redis://%s/3", c.address()), "database": "4"},
		"database_field":  e.source(object{"database": "3"}),
		sourceACL:         e.source(object{"user": awkwardUser, "password": "simple"}),
	}
	s := startConfigured(t, sources(named))
	execute := func(command string) error {
		_, err := s.succeed(toolExecute, onSource(sourceWritable, raw(command)))
		return err
	}
	if err := execute(`["ACL","SETUSER","` + awkwardUser + `","on",">simple","~*","+@all"]`); err != nil {
		t.Fatal(err)
	}
	for _, db := range []string{"3", "4"} {
		if _, err := s.succeed(toolExecute, with(onSource(sourceWritable, raw(`["SET","where","db`+db+`"]`)), "database", db)); err != nil {
			t.Fatal(err)
		}
	}
	where := raw(`["GET","where"]`)
	greeting := raw(`["GET","greeting"]`)
	runChecks(
		t,
		s.expects("the database field", toolQuery, onSource("database_field", where), result(`"db3"`)),
		s.expects("the DSN database", toolQuery, onSource(sourceDSNDatabase, where), result(`"db3"`)).forIssue(issueCredentials),
		s.expects("the database field beats the DSN", toolQuery, onSource(sourceDSNOther, where), result(`"db4"`)),
		s.expects("an ACL user", toolQuery, onSource(sourceACL, greeting), result(`"hello"`)).forIssue(issueCredentials),
		check{name: "a dropped connection is replaced", issue: issueReconnect, run: func() error {
			if err := s.expect(toolQuery, onSource(sourceProxied, greeting), result(`"hello"`)); err != nil {
				return setupFailure(err)
			}
			proxy.cut()
			return s.expect(toolQuery, onSource(sourceProxied, greeting), result(`"hello"`))
		}},
		s.expects("the source keeps working after a drop", toolQuery, onSource(sourceProxied, greeting), result(`"hello"`)).forIssue(issueReconnect),
	)

	alone := startConfigured(t, with(sources(object{sourceSwitched: e.source(nil), sourceBlocked: e.source(nil)}), "query_timeout_seconds", 2))
	runChecks(
		t,
		check{name: "SELECT does not move later calls", issue: issueSharedLink, run: func() error {
			if _, err := alone.call(toolExecute, onSource(sourceSwitched, raw(`["SELECT","3"]`))); err != nil {
				return setupFailure(err)
			}
			return alone.expect(toolQuery, onSource(sourceSwitched, greeting), result(`"hello"`))
		}},
		check{name: "a blocking command does not block later calls", issue: issueSharedLink, run: func() error {
			if _, err := alone.call(toolQuery, onSource(sourceBlocked, raw(`["XREAD","BLOCK","0","STREAMS","nostream","$"]`))); err != nil {
				return setupFailure(err)
			}
			return alone.expect(toolQuery, onSource(sourceBlocked, greeting), result(`"hello"`))
		}},
	)

	password, err := encode([]string{"ACL", "SETUSER", "default", ">" + awkwardPassword})
	if err != nil {
		t.Fatal(err)
	}
	if err := execute(string(password)); err != nil {
		t.Fatal(err)
	}
	locked := startConfigured(t, sources(object{sourceWritable: e.source(object{"password": awkwardPassword})}))
	runChecks(t, locked.expects("a password that needs escaping", toolQuery, onSource(sourceWritable, greeting), result(`"hello"`)).forIssue(issueCredentials))
}
