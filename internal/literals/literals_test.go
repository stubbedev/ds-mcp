// Package literals checks that no string is spelled out twice in the code base.
package literals

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const moduleRoot = "../.."

// homonyms are spelled alike but mean different things, so each owner names its own.
var homonyms = map[string]string{
	"BY":          "an SQL keyword and a Redis option",
	"DUMP":        "an SQL keyword and a Redis command",
	"EXEC":        "an SQL keyword and a Redis command",
	"MEMORY":      "an SQL keyword and a Redis command",
	"TIME":        "an SQL type and a Redis command",
	"server":      "a log key and an ADO.NET key",
	"JSON":        "a MySQL column type and a keyword of the guard",
	"mode":        "a config field and an SQLite parameter",
	"options":     "a Postgres parameter and a MongoDB field",
	"table":       "a kind of result container and a schema member",
	"SELECT":      "an SQL keyword and a Redis command",
	"CONFIG":      "a DS_MCP_* variable and a Redis command",
	"count":       "a MongoDB command and a member of the documents result",
	"docker":      "the docker command and a config field",
	"ping":        "an MCP tool and a MongoDB command",
	"private":     "an MCP cache scope and an SQLite option",
	"port":        "a docker subcommand and a config field",
	"collection":  "a MongoDB command field and the schema member of Qdrant",
	"collections": "the schema member of MongoDB and a Qdrant path segment",
	"http":        "a transport and a URL scheme",
	"source":      "a log key and an Elasticsearch parameter",
	"columns":     "the PII column patterns of a source and the columns of a result",
	"readonly":    "a source setting and a ClickHouse setting",
}

type site struct {
	position string
	constant bool
}

var (
	formatVerb = regexp.MustCompile(`%[-+# 0]*(\[\d+\])?[\d.*]*[a-zA-Z%]`)
	word       = regexp.MustCompile(`\pL{2,}`)
)

func TestNoStringIsRepeated(t *testing.T) {
	t.Parallel()

	sites := map[string][]site{}
	files := token.NewFileSet()
	collect := func(path string) error {
		file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		constants := map[*ast.BasicLit]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.GenDecl:
				if n.Tok == token.CONST {
					ast.Inspect(n, func(n ast.Node) bool {
						if literal, ok := n.(*ast.BasicLit); ok {
							constants[literal] = true
						}
						return true
					})
				}
			case *ast.ImportSpec:
				return false
			case *ast.Field:
				n.Tag = nil
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					return false
				}
				value, err := strconv.Unquote(n.Value)
				if err != nil {
					t.Errorf("%s: %v", files.Position(n.Pos()), err)
					return false
				}
				if word.MatchString(formatVerb.ReplaceAllString(value, "")) {
					sites[value] = append(sites[value], site{files.Position(n.Pos()).String(), constants[n]})
				}
			}
			return true
		})
		return nil
	}

	if err := collect(filepath.Join(moduleRoot, "main.go")); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(filepath.Join(moduleRoot, "internal"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		return collect(path)
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, value := range slices.Sorted(maps.Keys(sites)) {
		found := sites[value]
		if _, known := homonyms[value]; known && !slices.ContainsFunc(found, func(s site) bool { return !s.constant }) {
			continue
		}
		if len(found) > 1 {
			positions := make([]string, len(found))
			for i, s := range found {
				positions[i] = s.position
			}
			t.Errorf("%q is written %d times; name it once and use the constant:\n\t%s",
				value, len(found), strings.Join(positions, "\n\t"))
		}
	}
}
