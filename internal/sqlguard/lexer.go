package sqlguard

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind uint8

const (
	word tokenKind = iota + 1
	quotedName
	literal
	number
	symbol
	executableComment
)

type token struct {
	kind  tokenKind
	text  string
	key   string
	glued bool
}

func (t token) is(keyword string) bool { return t.kind == word && t.key == keyword }

func (t token) isSymbol(char string) bool { return t.kind == symbol && t.text == char }

type delimiter struct {
	kind      tokenKind
	closing   byte
	backslash bool
	doubled   bool
}

const (
	singleQuote  = '\''
	doubleQuote  = '"'
	backtick     = '`'
	openBracket  = '['
	closeBracket = ']'
	backslash    = '\\'
	dollar       = '$'
	hash         = '#'
	underscore   = '_'
	zero         = '0'
	exponentMark = 'e'
	hexMark      = 'x'
	binaryMark   = 'b'
	newline      = '\n'
	tab          = '\t'
	carriage     = '\r'

	lineSeparator      = '\u2028'
	paragraphSeparator = '\u2029'
	compatibilityForms = '\ufb00'

	lowerCaseBit  = 0x20
	bytesPerToken = 2

	openParen  = "("
	closeParen = ")"
	comma      = ","
	dot        = "."

	binaryDigits  = "01"
	decimalDigits = binaryDigits + "23456789"
	hexDigits     = decimalDigits + "abcdefABCDEF"
)

type lexicon struct {
	delimiters         map[byte]delimiter
	symbols            string
	wordStart          string
	wordPart           string
	hashComments       bool
	spacedDashComments bool
	executableComments bool
	digitWords         bool
	dollarQuotes       bool
	escapeStrings      bool
}

var errUnterminated = errors.New("unterminated string, quoted name or comment")

const (
	whitespace    = " \t\n\r"
	commentOpen   = "/*"
	commentClose  = "*/"
	lineComment   = "--"
	slashComment  = "//"
	statementEnd  = ";"
	escapePrefix  = "E"
	unicodePrefix = "U"
)

var (
	executableMarker = regexp.MustCompile(`^[Mm]?!`)
	unicodeQuote     = regexp.MustCompile(`^&['"]`)
)

type scanner struct {
	lexicon
	sql         string
	pos         int
	gap         bool
	afterEscape bool
	tokens      []token
}

func (l lexicon) scan(sql string) ([]token, error) {
	if strings.IndexByte(sql, 0) >= 0 {
		return nil, errors.New("the text holds a NUL byte")
	}
	if !utf8.ValidString(sql) {
		return nil, errors.New("the text is not valid UTF-8")
	}
	s := &scanner{lexicon: l, sql: sql, gap: true, tokens: make([]token, 0, len(sql)/bytesPerToken+1)}
	for s.pos < len(s.sql) {
		if err := s.next(); err != nil {
			return s.tokens, err
		}
	}
	return s.tokens, nil
}

func (s *scanner) rest() string { return s.sql[s.pos:] }

func (s *scanner) emit(kind tokenKind, text string, end int) {
	t := token{kind: kind, text: text, glued: !s.gap}
	if kind == word {
		t.key = strings.ToUpper(text)
	}
	s.tokens = append(s.tokens, t)
	s.pos, s.gap, s.afterEscape = end, false, false
}

func (s *scanner) next() error {
	rest := s.rest()
	char := rest[0]
	if strings.IndexByte(whitespace, char) >= 0 {
		s.pos++
		s.gap = true
		return nil
	}
	if strings.HasPrefix(rest, commentOpen) {
		return s.blockComment()
	}
	if s.startsLineComment(rest) {
		return s.skipLineComment()
	}
	if strings.HasPrefix(rest, lineComment) {
		s.emit(symbol, rest[:1], s.pos+1)
		s.gap = true
		return nil
	}
	if strings.HasPrefix(rest, slashComment) {
		return errors.New("// is an operator on no engine and a comment on some")
	}
	if d, ok := s.delimiters[char]; ok {
		return s.delimited(d, s.pos)
	}
	if char == dollar && s.dollarQuotes {
		return s.dollar()
	}
	if isDigit(char) {
		return s.number()
	}
	if end := s.wordEnd(s.pos); end > s.pos {
		return s.word(end)
	}
	if strings.IndexByte(s.symbols, char) >= 0 {
		s.emit(symbol, rest[:1], s.pos+1)
		return nil
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return unexpected(r)
}

func unexpected(char rune) error {
	return fmt.Errorf("unexpected character %q outside quotes", char)
}

func (s *scanner) startsLineComment(rest string) bool {
	if rest[0] == hash && s.hashComments {
		return true
	}
	if !strings.HasPrefix(rest, lineComment) {
		return false
	}
	after := rest[len(lineComment):]
	return !s.spacedDashComments || after == "" || strings.IndexByte(whitespace, after[0]) >= 0
}

func (s *scanner) skipLineComment() error {
	body, _, _ := strings.Cut(s.rest(), string(newline))
	for i, r := range body {
		lastReturn := r == carriage && i == len(body)-1
		if r != tab && !lastReturn && (unicode.IsControl(r) || r == lineSeparator || r == paragraphSeparator) {
			return fmt.Errorf("control character %q in a line comment", r)
		}
	}
	s.pos += len(body)
	s.gap = true
	return nil
}

func (s *scanner) blockComment() error {
	body, _, closed := strings.Cut(s.rest()[len(commentOpen):], commentClose)
	if !closed {
		return errUnterminated
	}
	if strings.Contains(commentOpen[1:]+body+commentClose[:1], commentClose) || strings.Contains(body+commentClose[:1], commentOpen) {
		return errors.New("nested comments end at different places on different servers")
	}
	end := s.pos + len(commentOpen) + len(body) + len(commentClose)
	if s.executableComments && executableMarker.MatchString(body) {
		s.emit(executableComment, "", end)
	}
	s.pos = end
	s.gap = true
	return nil
}

func (s *scanner) delimited(d delimiter, open int) error {
	if d.kind == literal && s.afterEscape {
		return errors.New("a string directly after an E'' string")
	}
	var unescaped strings.Builder
	copied := open + 1
	for i := copied; i < len(s.sql); i++ {
		char := s.sql[i]
		switch {
		case char == backslash && d.backslash, char == d.closing && d.doubled && i+1 < len(s.sql) && s.sql[i+1] == d.closing:
			unescaped.WriteString(s.sql[copied:i])
			i++
			copied = i
		case char == d.closing:
			text := s.sql[copied:i]
			if unescaped.Len() > 0 {
				unescaped.WriteString(text)
				text = unescaped.String()
			}
			s.emit(d.kind, text, i+1)
			return nil
		}
	}
	return errUnterminated
}

func (s *scanner) dollar() error {
	start := s.pos + 1
	end := start
	for end < len(s.sql) && isDigit(s.sql[end]) {
		end++
	}
	if end > start {
		if end < len(s.sql) && (s.sql[end] == dollar || s.wordEnd(end) > end) {
			return errors.New("text directly after a $n parameter")
		}
		s.emit(number, s.sql[s.pos:end], end)
		return nil
	}
	tag, body, opened := strings.Cut(s.sql[start:], string(dollar))
	if !opened || strings.ContainsFunc(tag, func(r rune) bool { return !isWordRune(r) }) {
		return unexpected(dollar)
	}
	fence := string(dollar) + tag + string(dollar)
	text, _, closed := strings.Cut(body, fence)
	if !closed {
		return errUnterminated
	}
	s.emit(literal, text, s.pos+len(text)+2*len(fence))
	return nil
}

func (s *scanner) number() error {
	end := numberEnd(s.sql, s.pos)
	next := s.wordEnd(end)
	if next == end {
		s.emit(number, s.sql[s.pos:end], end)
		return nil
	}
	if !s.digitWordAllowed(end) {
		return fmt.Errorf("a name directly after the number %s", s.sql[s.pos:end])
	}
	return s.word(next)
}

func (s *scanner) digitWordAllowed(end int) bool {
	if !s.digitWords || strings.ContainsFunc(s.sql[s.pos:end], func(r rune) bool { return !strings.ContainsRune(decimalDigits, r) }) {
		return false
	}
	if last := s.sql[end] | lowerCaseBit; last == exponentMark || (s.sql[s.pos] == zero && (last == hexMark || last == binaryMark)) {
		return false
	}
	count := len(s.tokens)
	if count == 0 || !s.tokens[count-1].isSymbol(dot) {
		return true
	}
	return count > 1 && (s.tokens[count-2].kind == word || s.tokens[count-2].kind == quotedName)
}

func (s *scanner) word(end int) error {
	text := s.sql[s.pos:end]
	after := s.sql[end:]
	if s.escapeStrings && strings.EqualFold(text, unicodePrefix) && unicodeQuote.MatchString(after) {
		return errors.New("quoting with U& is not supported")
	}
	if s.escapeStrings && strings.EqualFold(text, escapePrefix) && strings.HasPrefix(after, string(singleQuote)) {
		if err := s.delimited(delimiter{kind: literal, closing: singleQuote, backslash: true, doubled: true}, end); err != nil {
			return err
		}
		s.afterEscape = true
		return nil
	}
	s.emit(word, text, end)
	return nil
}

func (s *scanner) wordEnd(start int) int {
	for i, r := range s.sql[start:] {
		if r < utf8.RuneSelf && plainWordBytes[r] {
			continue
		}
		extra := s.wordPart
		if i == 0 && start == s.pos {
			extra = s.wordStart
		}
		if !isWordRune(r) && !strings.ContainsRune(extra, r) {
			return start + i
		}
	}
	return len(s.sql)
}

func numberEnd(sql string, start int) int {
	digits := func(i int, accepts string) int {
		for i < len(sql) && (strings.IndexByte(accepts, sql[i]) >= 0 || (sql[i] == underscore && i+1 < len(sql) && strings.IndexByte(accepts, sql[i+1]) >= 0)) {
			i++
		}
		return i
	}
	if len(sql) > start+1 && sql[start] == zero {
		accepts := ""
		switch sql[start+1] | lowerCaseBit {
		case hexMark:
			accepts = hexDigits
		case binaryMark:
			accepts = binaryDigits
		}
		if end := digits(start+2, accepts); accepts != "" && end > start+2 {
			return end
		}
	}
	end := digits(start, decimalDigits)
	if end < len(sql) && sql[end:end+1] == dot {
		end = digits(end+1, decimalDigits)
	}
	if end < len(sql) && sql[end]|lowerCaseBit == exponentMark {
		exponent := end + 1
		if exponent < len(sql) && (sql[exponent] == '+' || sql[exponent] == '-') {
			exponent++
		}
		if last := digits(exponent, decimalDigits); last > exponent {
			return last
		}
	}
	return end
}

func isDigit(char byte) bool { return '0' <= char && char <= '9' }

var plainWordBytes = func() (table [utf8.RuneSelf]bool) {
	for char := range table {
		letter := char | lowerCaseBit
		table[char] = char == underscore || isDigit(byte(char)) || (letter >= 'a' && letter <= 'z')
	}
	return table
}()

func isWordRune(r rune) bool {
	if r < utf8.RuneSelf {
		return plainWordBytes[r]
	}
	return unicode.IsLetter(r) && r < compatibilityForms &&
		unicode.ToUpper(r) >= utf8.RuneSelf && unicode.ToLower(r) >= utf8.RuneSelf
}
