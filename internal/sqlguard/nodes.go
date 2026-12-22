package sqlguard

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/ajitpratap0/GoSQLX/pkg/sql/ast"
)

const readOnlySetting = "readonly"

var explainOptions = setOf(
	kwAnalyze, kwVerbose, kwCosts, kwSettings, kwGenericPlan, kwBuffers, kwSerialize, kwNone, kwText, kwBinary,
	kwWal, kwTiming, kwSummary, kwMemory, kwFormat, kwXml, kwJson, kwYaml, kwTree, kwTraditional, kwTrue, kwFalse,
	kwOn, kwOff, kwExtended, kwPartitions, kwQuery, kwPlan, kwPipeline, kwAst, kwSyntax, kwEstimate, kwHeader,
	kwDescription, kwIndexes, kwProjections, kwActions, kwGraph, kwCompact,
)

func refuseNode(node ast.Node) error {
	switch n := node.(type) {
	case *ast.SelectStatement:
		return refuseSelect(n)
	case *ast.ExplainStatement:
		return refuseExplain(n)
	case *ast.UtilityStatement:
		if n.Kind == kwShow {
			return nil
		}
		return fmt.Errorf("%s is not a read", n.Kind)
	case *ast.SetOperation, *ast.QueryTail, *ast.Values, *ast.ShowStatement, *ast.DescribeStatement,
		*ast.WithClause, *ast.CommonTableExpr, *ast.CTECycleClause,
		*ast.TableReference, *ast.JoinClause, *ast.JoinGroup, *ast.TableSampleClause, *ast.SampleClause,
		*ast.ForSystemTimeClause, *ast.PivotClause, *ast.UnpivotClause,
		*ast.TopClause, *ast.FetchClause, *ast.ForClause, *ast.ForOutputClause, *ast.LimitByClause,
		*ast.OrderByExpression, *ast.WithFillClause, *ast.InterpolateClause,
		*ast.WindowSpec, *ast.WindowFrame, *ast.WindowFrameBound,
		*ast.RollupExpression, *ast.CubeExpression, *ast.GroupingSetsExpression,
		*ast.Identifier, *ast.LiteralValue, *ast.TypedLiteral, *ast.SystemVariable, *ast.StarExpression,
		*ast.AliasedExpression, *ast.FunctionCall, *ast.NamedArgument, *ast.KeywordArgument, *ast.ClauseArgument,
		*ast.JSONObjectEntry, *ast.MatchAgainstExpression, *ast.ExtractExpression, *ast.PositionExpression,
		*ast.SubstringExpression, *ast.IntervalExpression, *ast.CastExpression, *ast.CollateExpression,
		*ast.AtTimeZoneExpression, *ast.CaseExpression, *ast.WhenClause, *ast.TernaryExpression,
		*ast.BinaryExpression, *ast.UnaryExpression, *ast.BetweenExpression, *ast.InExpression,
		*ast.ExistsExpression, *ast.IsPredicateExpression, *ast.AnyExpression, *ast.AllExpression,
		*ast.AnyAllExpression, *ast.SubqueryExpression, *ast.ParenthesizedExpression, *ast.ListExpression,
		*ast.TupleExpression, *ast.ArrayConstructorExpression, *ast.ArraySubscriptExpression,
		*ast.ArraySliceExpression, *ast.FieldAccessExpression, *ast.ObjectLiteral, *ast.AssignmentExpression:
		return nil
	default:
		return fmt.Errorf("%s is not a known read", strings.TrimPrefix(fmt.Sprintf("%T", node), "*ast."))
	}
}

func refuseSelect(s *ast.SelectStatement) error {
	for _, setting := range s.Settings {
		if strings.EqualFold(setting.Name, readOnlySetting) {
			return errors.New("the readonly setting is not for the query to change")
		}
	}
	if s.Extras == nil {
		return nil
	}
	if s.Extras.Into != nil {
		return errors.New("SELECT INTO writes")
	}
	if s.Extras.Procedure != nil || s.Extras.Model != nil {
		return errors.New("PROCEDURE and MODEL clauses are not supported")
	}
	return nil
}

func refuseExplain(e *ast.ExplainStatement) error {
	if e.Statement == nil {
		return errors.New("EXPLAIN without a statement")
	}
	options := strings.FieldsFunc(e.Options, func(r rune) bool { return !unicode.IsLetter(r) && r != underscore })
	for _, option := range options {
		if !explainOptions.has(strings.ToUpper(option)) {
			return fmt.Errorf("unknown EXPLAIN option %s", option)
		}
	}
	return nil
}
