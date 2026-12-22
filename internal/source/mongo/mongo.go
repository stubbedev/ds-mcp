// Package mongo runs command documents on MongoDB.
package mongo

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	adminDatabase      = "admin"
	listIndexesCommand = "listIndexes"

	collectionsKey = "collections"
	indexesKey     = "indexes"

	schemeSeparator = "://"
	optionSeparator = "?"
	pathSeparator   = "/"
)

var (
	_ source.Source = (*Source)(nil)

	errNoDatabase = fmt.Errorf("no database given; pass `%s` or set `%s` on the source", config.FieldDatabase, config.FieldDefaultDatabase)
)

type Source struct {
	connection *connection
	database   string
}

func New(cfg config.Source, dialer dial.Dialer) (*Source, error) {
	database, err := defaultDatabase(cfg)
	if err != nil {
		return nil, err
	}
	return &Source{connection: newConnection(cfg, dialer), database: database}, nil
}

func (s *Source) Close() error {
	if err := s.connection.close(); err != nil {
		return fmt.Errorf("close the mongodb connection: %w", err)
	}
	return nil
}

func (s *Source) Ping(ctx context.Context) error {
	client, err := s.connection.open(ctx)
	if err != nil {
		return err
	}
	if err := client.Database(adminDatabase).RunCommand(ctx, bson.D{{Key: pingCommand, Value: 1}}).Err(); err != nil {
		return fmt.Errorf("ping mongodb: %w", err)
	}
	return nil
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	cmd, err := parseCommand(req.Query)
	if err != nil {
		return err
	}
	if !cmd.reads() {
		return errWrites
	}
	return s.run(ctx, cmd, req, out)
}

func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	cmd, err := parseCommand(req.Query)
	if err != nil {
		return err
	}
	return s.run(ctx, cmd, req, out)
}

func (s *Source) run(ctx context.Context, cmd command, req source.Request, out *result.Encoder) error {
	database, err := s.open(ctx, req.Database)
	if err != nil {
		return err
	}
	out.SetTables(cmd.collections()...)
	if cmd.returnsCursor() {
		err = readCursor(ctx, database, cmd, req.Limit, out)
	} else {
		err = reply(ctx, database, cmd, out)
	}
	if err != nil {
		return fmt.Errorf("run the mongodb command %s: %w", cmd.document[0].Key, err)
	}
	return nil
}

func reply(ctx context.Context, database *mongo.Database, cmd command, out *result.Encoder) error {
	answer, err := database.RunCommand(ctx, cmd.document).Raw()
	if _, partial := errors.AsType[mongo.WriteException](err); err != nil && (!partial || answer == nil) {
		return err
	}
	return writeDocument(out, answer)
}

func readCursor(ctx context.Context, database *mongo.Database, cmd command, limit int, out *result.Encoder) (err error) {
	cursor, err := database.RunCommandCursor(ctx, cmd.capped(limit))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, kill(ctx, cursor)) }()
	cursor.SetBatchSize(cmd.batchSize())
	advance := cursor.Next
	if cmd.waitsForMore() {
		advance = cursor.TryNext
	}
	read := documents{limit: limit, fetch: func(ctx context.Context) (bson.Raw, error) {
		if !advance(ctx) {
			return nil, cursor.Err()
		}
		return cursor.Current, nil
	}}
	return read.write(ctx, out)
}

// kill closes the cursor on the server, also when the query was cancelled.
func kill(ctx context.Context, cursor *mongo.Cursor) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	if err := cursor.Close(ctx); err != nil {
		return fmt.Errorf("close the cursor: %w", err)
	}
	return nil
}

func (s *Source) Schema(ctx context.Context, database, table string, out *result.Encoder) error {
	db, err := s.open(ctx, database)
	if err != nil {
		return err
	}
	if table == "" {
		return writeCollections(ctx, db, out)
	}
	out.SetTables(table)
	return writeIndexes(ctx, db, table, out)
}

func writeCollections(ctx context.Context, database *mongo.Database, out *result.Encoder) error {
	names, err := database.ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return fmt.Errorf("list the collections of %q: %w", database.Name(), err)
	}
	slices.Sort(names)
	beginSchema(out)
	out.Key(collectionsKey)
	out.BeginArray()
	for _, name := range names {
		out.String(name)
	}
	out.EndArray()
	out.EndObject()
	return nil
}

func writeIndexes(ctx context.Context, database *mongo.Database, collection string, out *result.Encoder) error {
	var indexes []bson.Raw
	cursor, err := database.RunCommandCursor(ctx, bson.D{{Key: listIndexesCommand, Value: collection}})
	if err == nil {
		err = cursor.All(ctx, &indexes)
	}
	if err != nil {
		return fmt.Errorf("list the indexes of %q: %w", collection, err)
	}
	beginSchema(out)
	out.Key(collectionField)
	out.String(collection)
	out.Key(indexesKey)
	out.BeginArray()
	for _, index := range indexes {
		if err := writeDocument(out, index); err != nil {
			return err
		}
	}
	out.EndArray()
	out.EndObject()
	return nil
}

func beginSchema(out *result.Encoder) {
	out.BeginObject()
	out.Key(config.FieldEngine)
	out.String(string(config.MongoDB))
}

func (s *Source) open(ctx context.Context, database string) (*mongo.Database, error) {
	name := cmp.Or(database, s.database)
	if name == "" {
		return nil, errNoDatabase
	}
	client, err := s.connection.open(ctx)
	if err != nil {
		return nil, err
	}
	return client.Database(name), nil
}

func defaultDatabase(cfg config.Source) (string, error) {
	if name := cmp.Or(cfg.DefaultDatabase, cfg.Database); name != "" {
		return name, nil
	}
	_, address, _ := strings.Cut(cfg.DSN, schemeSeparator)
	address, _, _ = strings.Cut(address, optionSeparator)
	_, path, _ := strings.Cut(address, pathSeparator)
	name, err := url.PathUnescape(path)
	if err != nil {
		return "", errors.New("the database in the mongodb dsn is not percent-encoded correctly")
	}
	return name, nil
}
