package mongo

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/x/bsonx/bsoncore"

	"github.com/stubbedev/ds-mcp/internal/result"
)

const (
	documentsKey = "documents"
	countKey     = "count"

	maxLookAheadBytes = 16 << 20
)

// documents reads at most limit documents; next returns nil after the last.
type documents struct {
	fetch func(context.Context) (bson.Raw, error)
	limit int
	read  int
}

func (d *documents) next(ctx context.Context) (bson.Raw, error) {
	if d.read == d.limit {
		return nil, nil
	}
	document, err := d.fetch(ctx)
	if document != nil {
		d.read++
	}
	return document, err
}

func (d *documents) truncated(ctx context.Context) (bool, error) {
	if d.read < d.limit {
		return false, nil
	}
	beyond, err := d.fetch(ctx)
	return beyond != nil, err
}

func (d *documents) write(ctx context.Context, out *result.Encoder) error {
	seen, err := d.lookAhead(ctx)
	if err != nil {
		return err
	}
	if seen.columns == nil {
		return d.writeList(ctx, seen.documents, out)
	}
	truncated, err := d.truncated(ctx)
	if err != nil {
		return err
	}
	return writeTable(seen, truncated, out)
}

// lookahead holds the documents read to choose the shape of the result; columns
// is nil unless these are all documents and they share one set of fields.
type lookahead struct {
	documents []bson.Raw
	columns   *columns
}

func (d *documents) lookAhead(ctx context.Context) (lookahead, error) {
	document, err := d.next(ctx)
	if err != nil || document == nil {
		return lookahead{}, err
	}
	shared, err := columnsOf(document)
	if err != nil {
		return lookahead{}, err
	}
	seen := lookahead{documents: []bson.Raw{document}}
	if shared == nil {
		return seen, nil
	}
	for size := len(document); size <= maxLookAheadBytes; size += len(document) {
		document, err = d.next(ctx)
		if err != nil {
			return lookahead{}, err
		}
		if document == nil {
			seen.columns = shared
			return seen, nil
		}
		seen.documents = append(seen.documents, document)
		fits, err := shared.arrange(document)
		if err != nil {
			return lookahead{}, err
		}
		if !fits {
			return seen, nil
		}
	}
	return seen, nil
}

func (d *documents) writeList(ctx context.Context, held []bson.Raw, out *result.Encoder) error {
	out.BeginObject()
	out.Key(documentsKey)
	out.BeginArray()
	for _, document := range held {
		if err := writeDocument(out, document); err != nil {
			return err
		}
	}
	for {
		document, err := d.next(ctx)
		if err != nil {
			return err
		}
		if document == nil {
			break
		}
		if err := writeDocument(out, document); err != nil {
			return err
		}
	}
	out.EndArray()
	more, err := d.truncated(ctx)
	if err != nil {
		return err
	}
	out.Key(countKey)
	out.Int(int64(d.read))
	out.Key(result.HasMoreKey)
	out.Bool(more)
	out.EndObject()
	return nil
}

func writeTable(seen lookahead, truncated bool, out *result.Encoder) error {
	out.BeginTable(seen.columns.names)
	for _, document := range seen.documents {
		if _, err := seen.columns.arrange(document); err != nil {
			return err
		}
		out.BeginRow()
		for _, cell := range seen.columns.cells {
			if err := writeValue(out, cell); err != nil {
				return err
			}
		}
		out.EndRow()
	}
	out.EndTable(truncated)
	return nil
}

type columns struct {
	names     []string
	positions map[string]int
	cells     []bson.RawValue
}

// columnsOf returns nil for a document that cannot be the first row of a table:
// one without fields, or with a repeated field name.
func columnsOf(document bson.Raw) (*columns, error) {
	c := &columns{positions: map[string]int{}}
	for element, err := range elementsOf(document) {
		if err != nil {
			return nil, err
		}
		name := element.Key()
		c.positions[name] = len(c.names)
		c.names = append(c.names, name)
	}
	if len(c.names) == 0 || len(c.positions) < len(c.names) {
		return nil, nil
	}
	c.cells = make([]bson.RawValue, len(c.names))
	return c, nil
}

// arrange puts the values of a document into cells, in column order. It reports
// false when the document has other fields than the columns.
func (c *columns) arrange(document bson.Raw) (bool, error) {
	clear(c.cells)
	filled := 0
	for element, err := range elementsOf(document) {
		if err != nil {
			return false, err
		}
		if filled == len(c.names) {
			return false, nil
		}
		name := bsoncore.Element(element).KeyBytes()
		position, known := filled, true
		if string(name) != c.names[filled] {
			position, known = c.positions[string(name)]
		}
		if !known || !c.cells[position].IsZero() {
			return false, nil
		}
		c.cells[position] = element.Value()
		filled++
	}
	return filled == len(c.names), nil
}
