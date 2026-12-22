package redis

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source"
)

var errNotACommand = errors.New(`redis sources take a command array, e.g. ["GET", "key"]`)

type command []string

func (c command) name() string { return c.word(0) }

// word returns "" for an argument the command lacks: the server, not ds-mcp, reports a wrong argument count.
func (c command) word(i int) string {
	if i >= len(c) {
		return ""
	}
	return strings.ToUpper(c[i])
}

func (c command) from(i int) command { return c[min(i, len(c)):] }

func (c command) unreadable(err error) error {
	return fmt.Errorf("read the reply to %s: %w", c[0], err)
}

func parseCommand(query jsontext.Value) (command, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(source.Structured(query)))
	if opening, err := dec.ReadToken(); err != nil || opening.Kind() != jsontext.KindBeginArray {
		return nil, errNotACommand
	}
	var cmd command
	for dec.PeekKind() != jsontext.KindEndArray {
		arg, err := dec.ReadToken()
		if err != nil {
			return nil, fmt.Errorf("parse redis command: %w", err)
		}
		switch arg.Kind() {
		case jsontext.KindString, jsontext.KindNumber, jsontext.KindTrue, jsontext.KindFalse:
			cmd = append(cmd, arg.String())
		default:
			return nil, errors.New("redis command arguments must be strings or numbers")
		}
	}
	if len(cmd) == 0 {
		return nil, errors.New("command is empty")
	}
	return cmd, cmd.checkStateless()
}

func (c command) rule() rule {
	r := commandRules[c.name()]
	if sub, found := r.subcommands[c.word(1)]; found {
		return sub
	}
	return r
}

func (c command) checkRead() error {
	if c.rule().access != reads {
		return fmt.Errorf("%s is not a read command; use execute", c[0])
	}
	return nil
}

func (c command) checkStateless() error {
	if c.rule().access != bindsConnection {
		return nil
	}
	if c.name() == selectDatabase {
		return fmt.Errorf("%s would not affect later calls, which use other connections; pass the `%s` argument instead", selectDatabase, config.FieldDatabase)
	}
	name := c.name()
	if commandRules[name].subcommands != nil {
		name += " " + c.word(1)
	}
	return fmt.Errorf("%s is not supported: it changes the state of one connection, and calls do not share connections", name)
}

func (c command) layout() layout {
	if own := c.rule().layout; own != nil {
		return own
	}
	return (*writer).value
}

// redactedLayout tells the encoder the field names that only the command or the position in the reply gives away.
func (c command) redactedLayout() layout {
	if own := c.rule().redacted; own != nil {
		return own(c)
	}
	return c.layout()
}

// namingFields asks for the field names that HVALS leaves out, so that values can be redacted by them.
func (c command) namingFields() command {
	if sentAs := c.rule().sentAs; sentAs != "" {
		return append(command{sentAs}, c[1:]...)
	}
	return c
}
