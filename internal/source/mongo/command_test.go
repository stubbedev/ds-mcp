package mongo

import (
	"encoding/json/jsontext"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func parsed(t *testing.T, query string) command {
	t.Helper()
	cmd, err := parseCommand(jsontext.Value(query))
	if err != nil {
		t.Fatalf("parse %s: %v", query, err)
	}
	return cmd
}

func TestReads(t *testing.T) {
	t.Parallel()
	tests := map[string]bool{
		`{"find":"t","filter":{}}`:                     true,
		`{"FIND":"t"}`:                                 true,
		`{"count":"t"}`:                                true,
		`{"distinct":"t","key":"a"}`:                   true,
		`{"listCollections":1}`:                        true,
		`{"collStats":"t"}`:                            true,
		`{"explain":{"find":"t"}}`:                     true,
		`{"getMore":1,"collection":"t"}`:               true,
		`{"aggregate":"t","pipeline":[{"$match":{}}]}`: true,
		`{"aggregate":"t","pipeline":[]}`:              true,
		`{"aggregate":"t","pipeline":[{"$unionWith":{"coll":"y","pipeline":[{"$match":{"a":1}}]}}]}`:         true,
		`{"find":"t","filter":{"$where":"true"}}`:                                                            true,
		`{"aggregate":"t","pipeline":[{"$project":{"a":{"$function":{"body":"f","args":[],"lang":"js"}}}}]}`: true,
		`{"insert":"t","documents":[]}`:                                                                      false,
		`{"update":"t"}`:                                                                                     false,
		`{"delete":"t"}`:                                                                                     false,
		`{"findAndModify":"t"}`:                                                                              false,
		`{"createIndexes":"t"}`:                                                                              false,
		`{"drop":"t"}`:                                                                                       false,
		`{"eval":"1"}`:                                                                                       false,
		`{"mapReduce":"t","map":"f","reduce":"g","out":{"inline":1}}`:                                        false,
		`{"mapReduce":"t","map":"f","reduce":"g","out":"dest"}`:                                              false,
		`{"insert":"t","find":"t"}`:                                                                          false,
		`{"$oid":"507f1f77bcf86cd799439011"}`:                                                                false,
		`{"aggregate":"t","pipeline":[{"$out":"dest"}]}`:                                                     false,
		`{"aggregate":"t","pipeline":[{"$unionWith":{"coll":"y","pipeline":[{"$merge":"victim"}]}}]}`:     false,
		`{"aggregate":"t","pipeline":[{"$lookup":{"from":"y","pipeline":[{"$out":"victim"}],"as":"j"}}]}`: false,
		`{"aggregate":"t","pipeline":[{"$facet":{"a":[{"$merge":"victim"}]}}]}`:                           false,
		`{"aggregate":"t","pipeline":[[[{"$merge":"victim"}]]]}`:                                          false,
		`{"aggregate":"t","pipeline":"nope"}`:                                                             false,
		`{"aggregate":"t","pipeline":{"$out":"dest"}}`:                                                    false,
		`{"aggregate":"t"}`: false,
		`"{\"aggregate\":\"t\",\"pipeline\":[{\"$out\":\"dest\"}]}"`:                                                  false,
		`{"aggregate":"t","pipeline":[{"$lookup":{"from":"y","let":{},"pipeline":[{"$facet":{"x":[{"$out":1}]}}]}}]}`: false,
	}
	for query, want := range tests {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			if got := parsed(t, query).reads(); got != want {
				t.Errorf("reads() = %v, want %v", got, want)
			}
		})
	}
}

func TestParseCommandKeepsKeyOrder(t *testing.T) {
	t.Parallel()
	cmd := parsed(t, `"{\"find\":\"t\",\"zeta\":1,\"alpha\":{\"y\":1,\"b\":2}}"`)
	want := bson.D{
		{Key: "find", Value: "t"},
		{Key: "zeta", Value: int32(1)},
		{Key: "alpha", Value: bson.D{{Key: "y", Value: int32(1)}, {Key: "b", Value: int32(2)}}},
	}
	if !reflect.DeepEqual(cmd.document, want) {
		t.Errorf("document = %v, want %v", cmd.document, want)
	}
}

func TestParseCommandReadsExtendedJSON(t *testing.T) {
	t.Parallel()
	id := bson.ObjectID{0x50, 0x7f, 0x1f, 0x77, 0xbc, 0xf8, 0x6c, 0xd7, 0x99, 0x43, 0x90, 0x11}
	tests := map[string]any{
		`{"$oid":"507f1f77bcf86cd799439011"}`:              id,
		`{"$date":"2026-01-02T03:04:05.12Z"}`:              bson.DateTime(1767323045120),
		`{"$numberLong":"5"}`:                              int64(5),
		`{"$uuid":"123e4567-e89b-12d3-a456-426655440000"}`: bson.Binary{Subtype: 4, Data: []byte("\x12\x3e\x45\x67\xe8\x9b\x12\xd3\xa4\x56\x42\x66\x55\x44\x00\x00")},
		`{"$regex":"^a","$options":"i"}`:                   bson.D{{Key: "$regex", Value: "^a"}, {Key: "$options", Value: "i"}},
		`2147483648`:                                       int64(math.MaxInt32) + 1,
		`1.0`:                                              1.0,
		`18446744073709551615`:                             18446744073709551615.0,
		`null`:                                             nil,
	}
	for text, want := range tests {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			if got := parsed(t, `{"find":"t","v":`+text+`}`).field("v"); !reflect.DeepEqual(got, want) {
				t.Errorf("value = %#v, want %#v", got, want)
			}
		})
	}
}

func TestParseCommandRefuses(t *testing.T) {
	t.Parallel()
	const shape = `mongodb sources take a command document, e.g. {"find": "coll", "filter": {}}`
	tests := map[string]string{
		`[1,2]`:                           shape,
		`"find people"`:                   shape,
		`1`:                               shape,
		`{"find":"t","_id":{"$oid":"x"}}`: shape,
		`{"aggregate":"t","pipeline":[],"pipeline":[{"$out":"x"}]}`: shape,
		`{}`: "empty command document",
	}
	for query, want := range tests {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			if _, err := parseCommand(jsontext.Value(query)); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error = %v, want prefix %q", err, want)
			}
		})
	}
}

func TestCollections(t *testing.T) {
	t.Parallel()
	tests := map[string][]string{
		`{"find":"people"}`:                                             {"people"},
		`{"listCollections":1}`:                                         nil,
		`{"getMore":1,"collection":"people"}`:                           {"people"},
		`{"explain":{"aggregate":"a","pipeline":[{"$unionWith":"b"}]}}`: {"b"},
		`{"aggregate":"a","pipeline":[
			{"$lookup":{"from":"b","pipeline":[{"$unionWith":"c"}],"as":"x"}},
			{"$lookup":{"from":{"db":"other","coll":"d"},"as":"x"}},
			{"$facet":{"f":[{"$graphLookup":{"from":"e"}},{"$unionWith":{"coll":"f"}}]}},
			{"$lookup":{"pipeline":[]}}
		]}`: {"a", "b", "c", "d", "e", "f"},
	}
	for query, want := range tests {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			if got := parsed(t, query).collections(); !slices.Equal(got, want) {
				t.Errorf("collections() = %q, want %q", got, want)
			}
		})
	}
}

func TestCapped(t *testing.T) {
	t.Parallel()
	const limit = 10
	tests := map[string]string{
		`{"find":"t"}`:                              `{"find":"t","limit":11}`,
		`{"find":"t","limit":0}`:                    `{"find":"t","limit":11}`,
		`{"find":"t","limit":5,"skip":1}`:           `{"find":"t","limit":5,"skip":1}`,
		`{"find":"t","limit":5.0}`:                  `{"find":"t","limit":5}`,
		`{"find":"t","limit":10}`:                   `{"find":"t","limit":10}`,
		`{"find":"t","limit":500}`:                  `{"find":"t","limit":11}`,
		`{"find":"t","limit":-5}`:                   `{"find":"t","limit":5,"singleBatch":true}`,
		`{"find":"t","limit":-9223372036854775808}`: `{"find":"t","limit":11,"singleBatch":true}`,
		`{"find":"t","limit":"5"}`:                  `{"find":"t","limit":"5"}`,
		`{"find":"t","limit":1.5}`:                  `{"find":"t","limit":1.5}`,
		`{"aggregate":"t","pipeline":[]}`:           `{"aggregate":"t","pipeline":[{"$limit":11}],"cursor":{}}`,
		`{"aggregate":"t","pipeline":[{"$limit":3}],"cursor":{"batchSize":2}}`: `{"aggregate":"t","pipeline":[{"$limit":3},{"$limit":11}],"cursor":{"batchSize":2}}`,
		`{"aggregate":"t","pipeline":[{"$out":"x"}]}`:                          `{"aggregate":"t","pipeline":[{"$out":"x"}],"cursor":{}}`,
		`{"aggregate":"t","pipeline":[{"$changeStream":{}}]}`:                  `{"aggregate":"t","pipeline":[{"$changeStream":{}}],"cursor":{}}`,
		`{"aggregate":"t","pipeline":"x"}`:                                     `{"aggregate":"t","pipeline":"x","cursor":{}}`,
	}
	for query, want := range tests {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			got, err := bson.MarshalExtJSON(parsed(t, query).capped(limit), false, false)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != want {
				t.Errorf("capped() = %s, want %s", got, want)
			}
		})
	}
}

func TestBatchSize(t *testing.T) {
	t.Parallel()
	tests := map[string]int32{
		`{"find":"t"}`:                                             0,
		`{"find":"t","batchSize":7}`:                               7,
		`{"find":"t","batchSize":9999999999}`:                      math.MaxInt32,
		`{"aggregate":"t","pipeline":[]}`:                          0,
		`{"aggregate":"t","pipeline":[],"cursor":{"batchSize":8}}`: 8,
	}
	for query, want := range tests {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			if got := parsed(t, query).batchSize(); got != want {
				t.Errorf("batchSize() = %d, want %d", got, want)
			}
		})
	}
}
