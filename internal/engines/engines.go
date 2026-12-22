// Package engines opens the source that implements a configured engine.
package engines

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/registry"
	"github.com/stubbedev/ds-mcp/internal/source"
	"github.com/stubbedev/ds-mcp/internal/source/clickhouse"
	"github.com/stubbedev/ds-mcp/internal/source/mongo"
	"github.com/stubbedev/ds-mcp/internal/source/mssql"
	"github.com/stubbedev/ds-mcp/internal/source/mysql"
	"github.com/stubbedev/ds-mcp/internal/source/postgres"
	"github.com/stubbedev/ds-mcp/internal/source/redis"
	"github.com/stubbedev/ds-mcp/internal/source/rest"
	"github.com/stubbedev/ds-mcp/internal/source/sqlite"
)

type constructor func(config.Source, dial.Dialer, *slog.Logger) (source.Source, error)

var constructors = map[config.Engine]constructor{
	config.MySQL:         logging(mysql.New),
	config.MariaDB:       logging(mysql.New),
	config.Postgres:      logging(postgres.New),
	config.SQLite:        silent(sqlite.New),
	config.MSSQL:         silent(mssql.New),
	config.ClickHouse:    logging(clickhouse.New),
	config.MongoDB:       silent(mongo.New),
	config.Redis:         silent(redis.New),
	config.Valkey:        silent(redis.New),
	config.Elasticsearch: silent(rest.New),
	config.OpenSearch:    silent(rest.New),
	config.Qdrant:        silent(rest.New),
}

func silent[S source.Source](open func(config.Source, dial.Dialer) (S, error)) constructor {
	return logging(func(cfg config.Source, dialer dial.Dialer, _ *slog.Logger) (S, error) {
		return open(cfg, dialer)
	})
}

func logging[S source.Source](open func(config.Source, dial.Dialer, *slog.Logger) (S, error)) constructor {
	return func(cfg config.Source, dialer dial.Dialer, log *slog.Logger) (source.Source, error) {
		src, err := open(cfg, dialer, log)
		if err != nil {
			return nil, err
		}
		return src, nil
	}
}

func Factory(log *slog.Logger) registry.Factory {
	return func(_ string, cfg config.Source) (source.Source, error) {
		open, known := constructors[cfg.Engine]
		if !known {
			return nil, fmt.Errorf("this build of %s has no support for the engine %q", config.AppName, cfg.Engine)
		}
		dialer, err := dial.New(cfg, log)
		if err != nil {
			return nil, err
		}
		src, err := open(cfg, dialer, log)
		if err != nil {
			return nil, errors.Join(err, dialer.Close())
		}
		return src, nil
	}
}
