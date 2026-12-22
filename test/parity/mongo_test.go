//go:build parity

package parity

import (
	"fmt"
	"strings"
	"testing"
)

const (
	issueFirstBatch = 33

	manyDocuments = 300
)

const mongoTypes = `{
	"columns":["_id","int","long","double","nan","decimal","bool","null","text","array","object","date","date_whole","old_date","binary","uuid","regex","timestamp","min"],
	"rows":[[
		{"$oid":"507f1f77bcf86cd799439011"},1,9223372036854775807,1.5,{"$numberDouble":"NaN"},{"$numberDecimal":"12.50"},true,null,"blåbær",[1,"x"],{"b":1,"a":2},
		{"$date":"2026-01-02T03:04:05.12Z"},{"$date":"2026-01-02T03:04:05Z"},{"$date":{"$numberLong":"-1000"}},
		{"$binary":{"base64":"/wA=","subType":"00"}},{"$binary":{"base64":"Ej5FZ+ibEtOkVkJmVUQAAA==","subType":"04"}},
		{"$regularExpression":{"pattern":"^a","options":"i"}},{"$timestamp":{"t":1,"i":2}},{"$minKey":1}
	]],
	"row_count":1,"truncated":false
}`

func TestMongoDB(t *testing.T) {
	t.Parallel()
	const user = "admin"
	c := startContainer(t, image{
		name: imageMongoDB, port: portMongoDB, memory: 768 * megabyte, tmpfs: "/data/db",
		env:   map[string]string{"MONGO_INITDB_ROOT_USERNAME": user, "MONGO_INITDB_ROOT_PASSWORD": "simple"},
		cmd:   []string{"--wiredTigerCacheSizeGB", "0.25"},
		ready: logged("Waiting for connections", 2),
	})
	numbered := make([]string, manyDocuments)
	for i := range numbered {
		numbered[i] = fmt.Sprintf(`{"_id":%d}`, i)
	}
	const people = `{"find":"people","filter":{},"sort":{"_id":1}}`
	columns := `["_id","email","note"]`
	e := engine{
		kind:       engineMongoDB,
		connection: object{"host": c.host, "port": c.port, "user": user, "password": "simple", "default_database": databaseName},
		container:  c.GetContainerID(),
		setup: []any{
			raw(`{"insert":"people","documents":[{"_id":1,"email":"a@b.co","note":"hi"},{"_id":2,"email":null,"note":"` + noteWithPII + `"}]}`),
			raw(`{"insert":"mixed","documents":[{"_id":1,"a":1},{"_id":2,"b":{"email":"a@b.co"}}]}`),
			raw(`{"insert":"types","documents":[{
				"_id":{"$oid":"507f1f77bcf86cd799439011"},"int":1,"long":{"$numberLong":"9223372036854775807"},"double":1.5,"nan":{"$numberDouble":"NaN"},
				"decimal":{"$numberDecimal":"12.50"},"bool":true,"null":null,"text":"blåbær","array":[1,"x"],"object":{"b":1,"a":2},
				"date":{"$date":"2026-01-02T03:04:05.120Z"},"date_whole":{"$date":"2026-01-02T03:04:05Z"},"old_date":{"$date":{"$numberLong":"-1000"}},
				"binary":{"$binary":{"base64":"/wA=","subType":"00"}},"uuid":{"$uuid":"123e4567-e89b-12d3-a456-426655440000"},
				"regex":{"$regularExpression":{"pattern":"^a","options":"i"}},"timestamp":{"$timestamp":{"t":1,"i":2}},"min":{"$minKey":1}
			}]}`),
			raw(`{"createIndexes":"people","indexes":[{"key":{"email":1},"name":"by_email","unique":true}]}`),
			raw(`{"insert":"many","documents":[` + strings.Join(numbered, ",") + `]}`),
			raw(`{"create":"written"}`),
		},
		contents:    `{"engine":"mongodb","collections":["many","mixed","people","types","written"]}`,
		table:       "people",
		description: `{"engine":"mongodb","collection":"people","indexes":[{"key":{"_id":1},"name":"_id_","v":2},{"key":{"email":1},"name":"by_email","unique":true,"v":2}]}`,
		read:        exchange{payload: raw(people), want: tabular(columns, `[[1,"a@b.co","hi"],[2,null,"`+noteWithPII+`"]]`, 2, false)},
		limited:     &exchange{payload: raw(people), want: tabular(columns, `[[1,"a@b.co","hi"]]`, 1, true)},
		reads: []exchange{
			{name: "of every type", payload: raw(`{"find":"types"}`), want: mongoTypes},
			{name: "of mixed documents", payload: raw(`{"find":"mixed","sort":{"_id":1}}`), want: `{"documents":[{"_id":1,"a":1},{"_id":2,"b":{"email":"a@b.co"}}],"count":2,"has_more":false}`},
			{name: "without a match", payload: raw(`{"find":"people","filter":{"_id":9}}`), want: `{"documents":[],"count":0,"has_more":false}`},
			{name: "with an aggregate", payload: raw(`{"aggregate":"people","pipeline":[{"$group":{"_id":null,"n":{"$sum":1}}}]}`), want: tabular(`["_id","n"]`, "[[null,2]]", 1, false)},
			{name: "with a count", payload: raw(`{"count":"people","query":{"_id":1}}`), want: `{"n":1,"ok":1}`},
			{name: "with distinct", payload: raw(`{"distinct":"people","key":"_id"}`), want: `{"values":[1,2],"ok":1}`},
			{name: "with a smaller batchSize", payload: raw(`{"find":"people","batchSize":10}`), want: tabular(columns, `[[1,"a@b.co","hi"],[2,null,"`+noteWithPII+`"]]`, 2, false)},
		},
		write:       raw(`{"insert":"written","documents":[{"_id":1}]}`),
		writeResult: `{"n":1,"ok":1}`,
		written:     raw(`{"count":"written"}`),
		before:      `{"n":0,"ok":1}`,
		after:       `{"n":1,"ok":1}`,
		sensitive:   raw(people),
		redacted:    tabular(columns, `[[1,"[redacted]","hi"],[2,null,"call [redacted] or [redacted]"]]`, 2, false),
		hashed:      tabular(columns, `[[1,"`+hashedEmail+`","hi"],[2,null,"call `+hashedPhone+` or `+hashedOther+`"]]`, 2, false),
		absent:      tabular(`["_id","note"]`, `[[1,"hi"],[2,"call [redacted] or [redacted]"]]`, 2, false),
	}
	s := e.run(t)
	runChecks(
		t,
		s.returnsRows("find returns every document under the limit", `{"find":"many"}`, 1000, manyDocuments, false).forIssue(issueFirstBatch),
		s.returnsRows("aggregate returns every document under the limit", `{"aggregate":"many","pipeline":[]}`, 1000, manyDocuments, false).forIssue(issueFirstBatch),
		s.returnsRows("find stops at the limit", `{"find":"many"}`, 200, 200, true).forIssue(issueFirstBatch),
		s.returnsRows("find keeps its own limit", `{"find":"many","limit":5}`, 1000, 5, false).forIssue(issueFirstBatch),
		s.returnsRows("find with a limit inside the first batch", `{"find":"many"}`, 50, 50, true),
		s.refuses("query refuses $out", toolQuery, onSource(sourceWritable, raw(`{"aggregate":"people","pipeline":[{"$out":"copy"}]}`)), toolExecute),
		s.refuses("query refuses a nested $merge", toolQuery, onSource(sourceWritable, raw(`{"aggregate":"people","pipeline":[{"$unionWith":{"coll":"y","pipeline":[{"$merge":"copy"}]}}]}`)), toolExecute),
		s.refuses("query of an unknown command", toolQuery, onSource(sourceWritable, raw(`{"frobnicate":1}`))),
		s.refuses("query with an invalid operator", toolQuery, onSource(sourceWritable, raw(`{"find":"people","filter":{"$nope":1}}`)), "$nope"),
		s.refuses("query of an empty document", toolQuery, onSource(sourceWritable, raw(`{}`))),
		s.refuses("query payload that is not a document", toolQuery, onSource(sourceWritable, "find people")),
		s.expects("query in another database", toolQuery, with(onSource(sourceWritable, raw(`{"count":"people"}`)), "database", "other"), `{"n":0,"ok":1}`),
		s.expects("schema of another database", toolSchema, object{"source": sourceWritable, "database": "other"}, `{"engine":"mongodb","collections":[]}`),
		s.expects("pii inside documents", toolQuery, onSource(sourceRedact, raw(`{"find":"mixed","filter":{"_id":2}}`)), tabular(`["_id","b"]`, `[[2,{"email":"[redacted]"}]]`, 1, false)),
	)

	createUser, err := encode(object{"createUser": awkwardUser, "pwd": awkwardPassword, "roles": []string{"root"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.succeed(toolExecute, with(onSource(sourceWritable, raw(string(createUser))), "database", "admin")); err != nil {
		t.Fatal(err)
	}
	named := startConfigured(t, sources(object{
		"dsn":     object{"engine": engineMongoDB, "dsn": fmt.Sprintf("mongodb://%s:simple@%s/%s?authSource=admin", user, c.address(), databaseName)},
		"nowhere": object{"engine": engineMongoDB, "host": c.host, "port": c.port, "user": user, "password": "simple"},
		"escaped": e.source(object{"user": awkwardUser, "password": awkwardPassword}),
	}))
	runChecks(
		t,
		named.expects("a DSN with a database", toolQuery, onSource("dsn", raw(`{"count":"people"}`)), `{"n":2,"ok":1}`),
		named.refuses("query without any database", toolQuery, onSource("nowhere", raw(`{"count":"people"}`)), "database"),
		named.expects("a password that needs escaping", toolQuery, onSource("escaped", raw(`{"count":"people"}`)), `{"n":2,"ok":1}`).forIssue(issueCredentials),
	)
}

func (s *session) returnsRows(name, command string, limit, count int, truncated bool) check {
	return check{name: name, run: func() error {
		rows := make([]string, count)
		for i := range rows {
			rows[i] = fmt.Sprintf("[%d]", i)
		}
		return s.expect(toolQuery, with(onSource(sourceWritable, raw(command)), "limit", limit),
			tabular(`["_id"]`, "["+strings.Join(rows, ",")+"]", count, truncated))
	}}
}
