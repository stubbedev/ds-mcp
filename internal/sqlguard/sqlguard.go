// Package sqlguard decides whether a piece of SQL is exactly one read statement.
package sqlguard

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	sqlerrors "github.com/ajitpratap0/GoSQLX/pkg/errors"
	"github.com/ajitpratap0/GoSQLX/pkg/sql/ast"
	"github.com/ajitpratap0/GoSQLX/pkg/sql/parser"

	"github.com/stubbedev/ds-mcp/internal/config"
)

type Report struct {
	readOnly   bool
	refusal    error
	tables     []string
	sql        string
	tokens     []token
	unscanned  bool
	openings   keywordSet
	clientCopy bool
}

var (
	errNotInspected = errors.New("the SQL was not inspected")
	errUnparseable  = errors.New("the parser does not accept it")
)

func (r Report) ReadOnly() error {
	if r.readOnly {
		return nil
	}
	if r.refusal == nil {
		return errNotInspected
	}
	return fmt.Errorf("not a single read-only statement: %w; use execute on a writable source if this is intentional", r.refusal)
}

func (r Report) Tables() []string { return r.tables }

func Inspect(engine config.Engine, sql string) Report {
	g, ok := grammars[engine]
	if !ok {
		return Report{refusal: fmt.Errorf("engine %q does not take SQL", engine)}
	}
	tokens, err := g.lexicon.scan(sql)
	report := Report{sql: sql, tokens: tokens, openings: g.openings, clientCopy: g.clientCopy}
	if err != nil {
		report.refusal, report.unscanned = err, true
		return report
	}
	if len(tokens) == 0 {
		report.refusal = errEmpty
		return report
	}
	refusal := g.refuseTokens(tokens)
	if refusal == nil {
		refusal = g.refuseAlternates(sql)
	}
	tables, unread := g.inspectTree(g.render(tokens))
	if refusal == nil {
		refusal = unread
	}
	report.readOnly, report.refusal, report.tables = refusal == nil, refusal, tables
	return report
}

func (g grammar) inspectTree(source rendering) ([]string, error) {
	tree, err := parser.ParseWithDialect(source.sql, g.dialect)
	if err != nil {
		return nil, parseFailure(err)
	}
	defer ast.ReleaseAST(tree)
	i := inspector{names: source.names}
	for _, statement := range tree.Statements {
		ast.Inspect(statement, i.visit)
	}
	if err := refuseIncomplete(tree, source.sql); err != nil {
		i.refusal = err
	}
	slices.Sort(i.tables)
	return slices.Compact(i.tables), i.refusal
}

func parseFailure(err error) error {
	if syntax, ok := errors.AsType[*sqlerrors.Error](err); ok {
		return fmt.Errorf("%w: %s", errUnparseable, syntax.Message)
	}
	return fmt.Errorf("%w: %w", errUnparseable, err)
}

func refuseIncomplete(tree *ast.AST, sql string) error {
	if len(tree.Statements) != 1 {
		return errManyStatements
	}
	if len(tree.StatementEnds) != 1 || tree.StatementEnds[0].Line != 1 || tree.StatementEnds[0].Column != len(sql)+1 {
		return errors.New("the parser stopped before the end")
	}
	return nil
}

type inspector struct {
	names   map[string]string
	tables  []string
	refusal error
}

func (i *inspector) visit(node ast.Node) bool {
	if node == nil {
		return false
	}
	i.addTable(node)
	if i.refusal == nil {
		i.refusal = refuseNode(node)
	}
	return true
}

func (i *inspector) addTable(node ast.Node) {
	name := tableName(node)
	if name == "" || strings.HasPrefix(name, openParen) {
		return
	}
	name = name[strings.LastIndex(name, dot)+1:]
	if original, ok := i.names[name]; ok {
		name = original
	}
	i.tables = append(i.tables, name)
}

func tableName(node ast.Node) string {
	switch n := node.(type) {
	case *ast.TableReference:
		return n.Name
	case *ast.DescribeStatement:
		return n.TableName
	case *ast.InsertStatement:
		return n.TableName
	case *ast.ReplaceStatement:
		return n.TableName
	case *ast.UpdateStatement:
		return n.TableName
	case *ast.DeleteStatement:
		return n.TableName
	default:
		return ""
	}
}
