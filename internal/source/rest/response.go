package rest

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"mime"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

const jsonSuffix = "+json"

var (
	errColumnar = errors.New("this source redacts fields by name, which a result by column or by position hides; leave out `columnar`, use `/_sql` instead of `/_query`, or search with `_search`")
	errUnnamed  = errors.New("this source redacts fields by name, and these rows come without their column names, as later pages of a cursor do; read them in one page with a larger `fetch_size`, and leave `columns` in `filter_path`")
)

type response struct {
	engine    config.Engine
	mediaType string
	body      []byte
}

func (r response) isJSON() bool {
	if len(r.body) == 0 {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(r.mediaType)
	if err == nil && (mediaType == result.MediaType || strings.HasSuffix(mediaType, jsonSuffix)) {
		return true
	}
	kind := jsontext.Value(bytes.TrimSpace(r.body)).Kind()
	structured := kind == jsontext.KindBeginObject || kind == jsontext.KindBeginArray
	return structured && jsontext.Value(r.body).IsValid(jsontext.AllowDuplicateNames(true))
}

func (r response) write(out *result.Encoder) error {
	if !r.isJSON() {
		out.Bytes(r.body)
		return nil
	}
	if err := out.JSON(r.body); err != nil {
		return r.unreadable(err)
	}
	return nil
}

func (r response) unreadable(err error) error {
	return fmt.Errorf("read the %s response: %w", r.engine, err)
}

// checkNamesFields refuses the tabular shapes of the SQL, ES|QL and PPL
// endpoints whose cells the encoder cannot match with a column.
func (r response) checkNamesFields() error {
	if !r.isJSON() || jsontext.Value(r.body).Kind() != jsontext.KindBeginObject {
		return nil
	}
	var table struct {
		Columns  namedColumns `json:"columns"`
		Rows     list         `json:"rows"`
		Values   list         `json:"values"`
		DataRows list         `json:"datarows"`
	}
	if err := json.Unmarshal(r.body, &table, jsontext.AllowDuplicateNames(true)); err != nil {
		return r.unreadable(err)
	}
	switch {
	case bool(table.Values), bool(table.DataRows):
		return errColumnar
	case bool(table.Rows) && !bool(table.Columns):
		return errUnnamed
	default:
		return nil
	}
}

// list tells whether a member is an array, without keeping it.
type list bool

func (l *list) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*l = *l || dec.PeekKind() == jsontext.KindBeginArray
	return dec.SkipValue()
}

// namedColumns tells whether a member lists columns that all have a name.
type namedColumns bool

func (n *namedColumns) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*n = false
	if dec.PeekKind() != jsontext.KindBeginArray {
		return dec.SkipValue()
	}
	var columns []struct {
		Name string `json:"name"`
	}
	value, err := dec.ReadValue()
	if err != nil {
		return err
	}
	if json.Unmarshal(value, &columns) != nil {
		return nil
	}
	for _, column := range columns {
		if column.Name == "" {
			return nil
		}
	}
	*n = true
	return nil
}
