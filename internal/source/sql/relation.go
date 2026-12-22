package sql

import (
	"fmt"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	schemaSeparator = "."
	listSeparator   = ", "
)

// Relation is a table or view; without a schema it is what the server takes the name for.
type Relation struct{ Schema, Name string }

// Matches are the schemas that have a relation of the wanted name. When
// Resolved, the server takes the unqualified name for the one in the first.
type Matches struct {
	Schemas  []string
	Resolved bool
}

// Locate reads a dot as the end of a schema unless a relation has that very
// name. The advice ends the error about a name that several schemas have.
func (r Relation) Locate(engine config.Engine, advice string, find func(Relation) (Matches, error)) (Relation, error) {
	found, err := find(r)
	if err != nil {
		return Relation{}, err
	}
	schema, name, qualified := strings.Cut(r.Name, schemaSeparator)
	if len(found.Schemas) == 0 && r.Schema == "" && qualified {
		r = Relation{Schema: schema, Name: name}
		if found, err = find(r); err != nil {
			return Relation{}, err
		}
	}
	switch {
	case len(found.Schemas) == 0 && r.Schema != "":
		return Relation{}, fmt.Errorf("%s has no table %q in the schema %q", engine, r.Name, r.Schema)
	case len(found.Schemas) == 0:
		return Relation{}, missingTable(engine, r.Name)
	case len(found.Schemas) > 1 && !found.Resolved:
		return Relation{}, fmt.Errorf("the table %q exists in the schemas %s; %s",
			r.Name, strings.Join(found.Schemas, listSeparator), advice)
	}
	return Relation{Schema: found.Schemas[0], Name: r.Name}, nil
}

func missingTable(engine config.Engine, name string) error {
	return fmt.Errorf("%s has no table %q", engine, name)
}
