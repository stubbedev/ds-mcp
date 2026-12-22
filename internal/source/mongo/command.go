package mongo

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	findCommand      = "find"
	aggregateCommand = "aggregate"
	getMoreCommand   = "getmore"
	explainCommand   = "explain"
	pingCommand      = "ping"
	countCommand     = "count"

	limitField      = "limit"
	batchSizeField  = "batchSize"
	collectionField = "collection"
	cursorField     = "cursor"
	pipelineField   = "pipeline"
	singleField     = "singleBatch"
	tailableField   = "tailable"
	fromField       = "from"
	collField       = "coll"

	limitStage        = "$limit"
	outStage          = "$out"
	mergeStage        = "$merge"
	changeStreamStage = "$changeStream"
)

var (
	readCommands = map[string]struct{}{
		findCommand:              {},
		aggregateCommand:         {},
		getMoreCommand:           {},
		countCommand:             {},
		"distinct":               {},
		"listcollections":        {},
		"listindexes":            {},
		"listdatabases":          {},
		"dbstats":                {},
		"collstats":              {},
		"estimateddocumentcount": {},
		explainCommand:           {},
		pingCommand:              {},
		"hello":                  {},
		"ismaster":               {},
		"buildinfo":              {},
		"serverstatus":           {},
		"connectionstatus":       {},
		"geosearch":              {},
	}

	joinedCollectionFields = map[string]string{
		"$lookup":      fromField,
		"$graphLookup": fromField,
		"$unionWith":   collField,
	}

	errWrites = errors.New("that command writes (or aggregates with $out/$merge); use execute")
)

type command struct {
	name     string
	document bson.D
}

func parseCommand(query jsontext.Value) (command, error) {
	document, err := parseDocument(source.Structured(query))
	if err != nil {
		return command{}, fmt.Errorf(`mongodb sources take a command document, e.g. {"find": "coll", "filter": {}} (%w)`, err)
	}
	if len(document) == 0 {
		return command{}, errors.New("empty command document")
	}
	return command{name: strings.ToLower(document[0].Key), document: document}, nil
}

func parseDocument(payload jsontext.Value) (bson.D, error) {
	var unambiguous jsontext.Value
	if err := json.Unmarshal(payload, &unambiguous); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if unambiguous.Kind() != jsontext.KindBeginObject {
		return nil, errors.New("expected a JSON object")
	}
	var document bson.D
	if err := bson.UnmarshalExtJSON(unambiguous, false, &document); err != nil {
		return nil, fmt.Errorf("invalid Extended JSON: %w", err)
	}
	return document, nil
}

func (c command) field(name string) any {
	if i := indexOf(c.document, name); i >= 0 {
		return c.document[i].Value
	}
	return nil
}

func indexOf(document bson.D, name string) int {
	return slices.IndexFunc(document, func(e bson.E) bool { return e.Key == name })
}

func (c command) reads() bool {
	if c.name != aggregateCommand {
		_, reads := readCommands[c.name]
		return reads
	}
	pipeline, inspectable := c.field(pipelineField).(bson.A)
	return inspectable && !writes(pipeline)
}

// Genuine MongoDB rejects a nested $out or $merge, but compatible servers may
// not. Stored field names cannot start with a dollar sign, so any depth counts.
func writes(value any) bool {
	switch value := value.(type) {
	case bson.D:
		return slices.ContainsFunc(value, func(e bson.E) bool {
			return e.Key == outStage || e.Key == mergeStage || writes(e.Value)
		})
	case bson.A:
		return slices.ContainsFunc(value, writes)
	default:
		return false
	}
}

func (c command) collections() []string {
	var names []string
	if name, ok := c.document[0].Value.(string); ok {
		names = append(names, name)
	}
	if c.name == getMoreCommand {
		if name, ok := c.field(collectionField).(string); ok {
			names = append(names, name)
		}
	}
	return appendJoined(names, c.document)
}

func appendJoined(names []string, value any) []string {
	switch value := value.(type) {
	case bson.D:
		for _, e := range value {
			if field, joins := joinedCollectionFields[e.Key]; joins {
				names = appendCollection(names, e.Value, field)
			}
			names = appendJoined(names, e.Value)
		}
	case bson.A:
		for _, item := range value {
			names = appendJoined(names, item)
		}
	}
	return names
}

func appendCollection(names []string, value any, field string) []string {
	if name, ok := value.(string); ok {
		return append(names, name)
	}
	stage, ok := value.(bson.D)
	if !ok {
		return names
	}
	i := indexOf(stage, field)
	if i < 0 {
		return names
	}
	if elsewhere, ok := stage[i].Value.(bson.D); ok {
		return appendCollection(names, elsewhere, collField)
	}
	return appendCollection(names, stage[i].Value, field)
}

func (c command) returnsCursor() bool {
	return c.name == findCommand || c.name == aggregateCommand && c.field(explainCommand) != true
}

// waitsForMore tells whether the cursor stays open for documents that do not
// exist yet, so that reading it to the end would never finish.
func (c command) waitsForMore() bool {
	return c.field(tailableField) == true || c.watches()
}

func (c command) watches() bool {
	pipeline, _ := c.field(pipelineField).(bson.A)
	if len(pipeline) == 0 {
		return false
	}
	first, _ := pipeline[0].(bson.D)
	return indexOf(first, changeStreamStage) >= 0
}

func (c command) batchSize() int32 {
	options := c.document
	if c.name == aggregateCommand {
		options, _ = c.field(cursorField).(bson.D)
	}
	i := indexOf(options, batchSizeField)
	if i < 0 {
		return 0
	}
	size, _ := wholeNumber(options[i].Value)
	return int32(max(0, min(size, math.MaxInt32)))
}

// capped asks the server for one document more than the limit, which tells
// whether the result was cut.
func (c command) capped(limit int) bson.D {
	fetched := int64(limit) + 1
	if c.name == findCommand {
		return capFind(c.document, fetched)
	}
	return c.capAggregate(fetched)
}

func capFind(document bson.D, fetched int64) bson.D {
	i := indexOf(document, limitField)
	if i < 0 {
		return with(document, limitField, fetched)
	}
	own, ok := wholeNumber(document[i].Value)
	switch {
	case !ok:
		return document
	case own == 0:
		return with(document, limitField, fetched)
	case own > 0:
		return with(document, limitField, min(own, fetched))
	default:
		return with(with(document, limitField, min(-max(own, -math.MaxInt64), fetched)), singleField, true)
	}
}

func (c command) capAggregate(fetched int64) bson.D {
	document := c.document
	if indexOf(document, cursorField) < 0 {
		document = with(document, cursorField, bson.D{})
	}
	pipeline, ok := c.field(pipelineField).(bson.A)
	if !ok || writes(pipeline) || c.watches() {
		return document
	}
	return with(document, pipelineField, append(slices.Clone(pipeline), bson.D{{Key: limitStage, Value: fetched}}))
}

func with(document bson.D, name string, value any) bson.D {
	i := indexOf(document, name)
	if i < 0 {
		return append(slices.Clone(document), bson.E{Key: name, Value: value})
	}
	changed := slices.Clone(document)
	changed[i].Value = value
	return changed
}

func wholeNumber(value any) (int64, bool) {
	switch n := value.(type) {
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		const beyondInt64 = 1 << 63
		if n != math.Trunc(n) || n < -beyondInt64 || n >= beyondInt64 {
			return 0, false
		}
		return int64(n), true
	default:
		return 0, false
	}
}
