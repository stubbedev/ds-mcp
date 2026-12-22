//go:build perf && linux && amd64

package perf

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	source      = "measured"
	rowsPerRead = 100
)

type object = map[string]any

type call struct {
	tool      string
	arguments object
}

func run(tool string, payload any) call {
	return call{tool, object{"source": source, "query": payload}}
}

type workload struct {
	engine     string
	connection func(*testing.T) object
	setup      []call
	calls      []call
}

func (w workload) prepare(t *testing.T) string {
	t.Helper()
	connection := w.connection(t)
	connection["engine"] = w.engine
	connection["pii"] = true
	text, err := json.Marshal(object{"sources": object{source: connection}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, text, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var workloads = []workload{sqlite(), qdrant()}

func mixed(schemaOf string, read any) []call {
	return []call{
		{"list_sources", nil},
		{"ping", object{"source": source}},
		{"schema", object{"source": source}},
		{"schema", object{"source": source, "table": schemaOf}},
		run("query", read),
	}
}

func sqlite() workload {
	rows := make([]string, rowsPerRead)
	for i := range rows {
		rows[i] = fmt.Sprintf("(%d, 'user%d@example.com', 'a note about widget %d', %d.5, x'ff00')", i, i, i, i)
	}
	return workload{
		engine: "sqlite",
		connection: func(t *testing.T) object {
			t.Helper()
			path := filepath.Join(t.TempDir(), "measured.db")
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return object{"path": path}
		},
		setup: []call{
			run("execute", "CREATE TABLE people (id INTEGER, email TEXT, note TEXT, score REAL, raw BLOB)"),
			run("execute", "INSERT INTO people VALUES "+strings.Join(rows, ", ")),
		},
		calls: mixed("people", "SELECT id, email, note, score, raw FROM people WHERE id >= 0 ORDER BY id"),
	}
}

func qdrant() workload {
	points := make([]string, rowsPerRead)
	for i := range points {
		points[i] = fmt.Sprintf(`{"id":%d,"payload":{"email":"user%d@example.com","note":"a note about widget %d","score":%d.5}}`, i, i, i, i)
	}
	page := `{"result":{"points":[` + strings.Join(points, ",") + `]},"status":"ok"}`
	return workload{
		engine: "qdrant",
		connection: func(t *testing.T) object {
			t.Helper()
			stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, page)
			}))
			t.Cleanup(stub.Close)
			address, _ := stub.Listener.Addr().(*net.TCPAddr)
			return object{"host": address.IP.String(), "port": address.Port}
		},
		calls: mixed("people", object{
			"method": http.MethodPost, "path": "/collections/people/points/scroll", "body": object{"limit": rowsPerRead},
		}),
	}
}
