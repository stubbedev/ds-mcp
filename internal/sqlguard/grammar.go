package sqlguard

import (
	"github.com/ajitpratap0/GoSQLX/pkg/sql/keywords"

	"github.com/stubbedev/ds-mcp/internal/config"
)

type keywordSet map[string]struct{}

func setOf(words ...string) keywordSet {
	set := make(keywordSet, len(words))
	for _, word := range words {
		set[word] = struct{}{}
	}
	return set
}

func (s keywordSet) has(keyword string) bool {
	_, ok := s[keyword]
	return ok
}

type grammar struct {
	dialect        keywords.SQLDialect
	lexicon        lexicon
	alternates     []lexicon
	nameQuote      byte
	joinsLiterals  bool
	openings       keywordSet
	refusedWords   keywordSet
	escapingCalls  keywordSet
	tableStatement bool
	clientCopy     bool
}

const commonSymbols = openParen + closeParen + comma + dot + statementEnd + "+-*/%<>=!|&^~:?"

const (
	brackets = "[]"
	braces   = "{}"
	atSign   = "@"
)

var (
	standardString  = delimiter{kind: literal, closing: singleQuote, doubled: true}
	backslashString = delimiter{kind: literal, closing: singleQuote, doubled: true, backslash: true}
	doubleQuoted    = delimiter{kind: quotedName, closing: doubleQuote, doubled: true}
	backtickQuoted  = delimiter{kind: quotedName, closing: backtick, doubled: true}
)

func mysqlLexicon(single, double delimiter) lexicon {
	return lexicon{
		delimiters:         map[byte]delimiter{singleQuote: single, doubleQuote: double, backtick: backtickQuoted},
		symbols:            commonSymbols + atSign,
		wordPart:           string(dollar),
		hashComments:       true,
		spacedDashComments: true,
		executableComments: true,
		digitWords:         true,
	}
}

func postgresLexicon(single delimiter) lexicon {
	return lexicon{
		delimiters:    map[byte]delimiter{singleQuote: single, doubleQuote: doubleQuoted},
		symbols:       commonSymbols + brackets + atSign + string(hash),
		wordPart:      string(dollar),
		dollarQuotes:  true,
		escapeStrings: true,
	}
}

func mysqlGrammar(dialect keywords.SQLDialect) grammar {
	plainDouble := delimiter{kind: literal, closing: doubleQuote, doubled: true}
	escapedDouble := delimiter{kind: literal, closing: doubleQuote, doubled: true, backslash: true}
	return grammar{
		dialect: dialect,
		lexicon: mysqlLexicon(backslashString, escapedDouble),
		alternates: []lexicon{
			mysqlLexicon(backslashString, plainDouble),
			mysqlLexicon(standardString, plainDouble),
		},
		nameQuote:      backtick,
		joinsLiterals:  true,
		openings:       setOf(kwSelect, kwWith, kwValues, kwTable, kwShow, kwDescribe, kwDesc, kwExplain),
		tableStatement: true,
	}
}

var grammars = map[config.Engine]grammar{
	config.MySQL:   mysqlGrammar(keywords.DialectMySQL),
	config.MariaDB: mysqlGrammar(keywords.DialectMariaDB),
	config.Postgres: {
		dialect:       keywords.DialectPostgreSQL,
		lexicon:       postgresLexicon(standardString),
		alternates:    []lexicon{postgresLexicon(backslashString)},
		nameQuote:     doubleQuote,
		joinsLiterals: true,
		openings:      setOf(kwSelect, kwWith, kwValues, kwTable, kwShow, kwExplain),
		escapingCalls: setOf(
			kwSetConfig, kwLoExport, kwDblink, kwDblinkExec, kwDblinkOpen, kwDblinkSendQuery,
			kwCrosstab, kwQueryToXml, kwQueryToXmlschema, kwQueryToXmlAndXmlschema, kwTsStat,
		),
		tableStatement: true,
		clientCopy:     true,
	},
	config.SQLite: {
		dialect: keywords.DialectSQLite,
		lexicon: lexicon{
			delimiters: map[byte]delimiter{
				singleQuote: standardString,
				doubleQuote: doubleQuoted,
				backtick:    backtickQuoted,
				openBracket: {kind: quotedName, closing: closeBracket},
			},
			symbols:  commonSymbols + atSign,
			wordPart: string(dollar),
		},
		nameQuote: doubleQuote,
		openings:  setOf(kwSelect, kwWith, kwValues, kwExplain),
	},
	config.MSSQL: {
		dialect: keywords.DialectSQLServer,
		lexicon: lexicon{
			delimiters: map[byte]delimiter{
				singleQuote: standardString,
				doubleQuote: doubleQuoted,
				openBracket: {kind: quotedName, closing: closeBracket, doubled: true},
			},
			symbols:   commonSymbols,
			wordStart: atSign + string(hash),
			wordPart:  atSign + string(hash) + string(dollar),
		},
		nameQuote: doubleQuote,
		openings:  setOf(kwSelect, kwWith),
		refusedWords: setOf(
			kwAdd, kwAlter, kwAuthorization, kwBackup, kwBegin, kwBreak, kwBulk, kwCascade, kwCheck, kwCheckpoint, kwClose,
			kwClustered, kwCommit, kwCompute, kwConstraint, kwContinue, kwCreate, kwCursor, kwDatabase, kwDbcc,
			kwDeallocate, kwDeclare, kwDefault, kwDelete, kwDeny, kwDisk, kwDistributed, kwDrop, kwDump, kwErrlvl, kwExec,
			kwExecute, kwExit, kwExternal, kwFile, kwFillfactor, kwForeign, kwFunction, kwGoto, kwGrant, kwIdentity,
			kwIdentityInsert, kwIf, kwInsert, kwInto, kwKey, kwKill, kwLineno, kwLoad, kwMerge, kwNocheck, kwNonclustered,
			kwOffsets, kwOpen, kwPrimary, kwPrint, kwProc, kwProcedure, kwPublic, kwRaiserror, kwRead, kwReadtext,
			kwReconfigure, kwReferences, kwReplication, kwRestore, kwRestrict, kwReturn, kwRevert, kwRevoke, kwRollback,
			kwRule, kwSave, kwSchema, kwSecurityaudit, kwSet, kwSetuser, kwShutdown, kwStatistics, kwTable, kwTextsize,
			kwTran, kwTransaction, kwTrigger, kwTruncate, kwTsequal, kwUnique, kwUpdate, kwUpdatetext, kwUse, kwView,
			kwWaitfor, kwWhile, kwWritetext,
		),
		escapingCalls: setOf(kwOpenquery, kwOpenrowset),
	},
	config.ClickHouse: {
		dialect: keywords.DialectClickHouse,
		lexicon: lexicon{
			delimiters: map[byte]delimiter{
				singleQuote: backslashString,
				doubleQuote: {kind: quotedName, closing: doubleQuote, doubled: true, backslash: true},
				backtick:    {kind: quotedName, closing: backtick, doubled: true, backslash: true},
			},
			symbols: commonSymbols + brackets + braces + atSign,
		},
		nameQuote: backtick,
		openings:  setOf(kwSelect, kwWith, kwShow, kwDescribe, kwDesc, kwExplain),
	},
}
