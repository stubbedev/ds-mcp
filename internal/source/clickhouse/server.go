package clickhouse

import (
	"cmp"
	"maps"
	"net/http"
	"net/url"
	"strconv"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
	"github.com/stubbedev/ds-mcp/internal/source/web"
)

const (
	headerUser        = "X-ClickHouse-User"
	headerPassword    = "X-ClickHouse-Key" //nolint:gosec // the name of a header
	headerFormat      = "X-ClickHouse-Format"
	headerIdempotency = "X-Idempotency-Key"

	settingFormat       = "default_format"
	settingReadOnly     = "readonly"
	settingMaxRows      = "max_result_rows"
	settingOverflow     = "result_overflow_mode"
	settingQuoteInt64   = "output_format_json_quote_64bit_integers"
	settingCancelReads  = "cancel_http_readonly_queries_on_client_close"
	settingWaitForEnd   = "wait_end_of_query"
	settingQueryID      = "query_id"
	overflowStops       = "break"
	enabled             = "1"
	disabled            = "0"
	formatRows          = "JSONCompact"
	formatNothing       = "Null"
	readOnlyStrict      = "1"
	readOnlyButSettings = "2"

	defaultUser = "default"
	portHTTPS   = 8443
)

// carried is what goes with a statement.
type carried struct {
	settings   url.Values
	repeatable bool
}

// server is where requests go and what each of them carries.
type server struct {
	address  string
	header   http.Header
	settings url.Values
}

// newServer takes the login and database out of the parameters of the DSN. All
// others are settings.
func newServer(cfg config.Source) (server, error) {
	endpoint, err := web.NewEndpoint(cfg, web.Ports{HTTP: cfg.Engine.DefaultPort(), HTTPS: portHTTPS})
	if err != nil {
		return server{}, err
	}
	user, password := endpoint.User, endpoint.Password
	s := server{address: endpoint.Origin + cmp.Or(endpoint.Path, "/"), header: http.Header{}, settings: url.Values{}}
	for _, parameter := range sql.ParseParameters(endpoint.Query) {
		switch parameter.Name {
		case config.FieldUser:
			user = cmp.Or(user, parameter.Value)
		case config.FieldPassword:
			password = cmp.Or(password, parameter.Value)
		default:
			s.settings.Set(parameter.Name, parameter.Value)
		}
	}
	if user != "" || password != "" {
		s.header.Set(headerUser, cmp.Or(user, defaultUser))
		s.header.Set(headerPassword, password)
	}
	if cfg.Database != "" {
		s.settings.Set(config.FieldDatabase, cfg.Database)
	}
	if cfg.ReadOnly {
		refuseWrites(s.settings)
	}
	return s, nil
}

func refuseWrites(settings url.Values) {
	if settings.Get(settingReadOnly) != readOnlyStrict {
		settings.Set(settingReadOnly, readOnlyButSettings)
	}
}

func (s server) in(database string) url.Values {
	settings := maps.Clone(s.settings)
	if database != "" {
		settings.Set(config.FieldDatabase, database)
	}
	return settings
}

// reading sets the format outside the SQL, which may end in a comment.
func (s server) reading(database string, limit int) carried {
	settings := s.in(database)
	refuseWrites(settings)
	settings.Set(settingFormat, formatRows)
	settings.Set(settingQuoteInt64, disabled)
	settings.Set(settingMaxRows, strconv.Itoa(limit+1))
	settings.Set(settingOverflow, overflowStops)
	settings.Set(settingCancelReads, enabled)
	return carried{settings: settings, repeatable: true}
}

func (s server) executing(database, id string) carried {
	settings := s.in(database)
	settings.Set(settingFormat, formatNothing)
	settings.Set(settingWaitForEnd, enabled)
	settings.Set(settingQueryID, id)
	return carried{settings: settings}
}
