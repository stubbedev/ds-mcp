//go:build blackbox

package blackbox

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"
)

const (
	jsonrpcVersion  = "2.0"
	sessionProtocol = "2025-06-18"
	requestDeadline = 60 * time.Second

	methodInitialize    = "initialize"
	methodInitialized   = "notifications/initialized"
	methodRootsList     = "roots/list"
	methodRootsChanged  = "notifications/roots/list_changed"
	methodToolsCall     = "tools/call"
	methodToolsList     = "tools/list"
	methodResourcesList = "resources/list"
	methodResourcesRead = "resources/read"

	toolListSources = "list_sources"
	toolPing        = "ping"
	toolSchema      = "schema"
	toolQuery       = "query"
	toolExecute     = "execute"
	toolReadMore    = "read_more"
)

type outgoing struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id,omitzero"`
	Method  string         `json:"method,omitzero"`
	Params  object         `json:"params,omitzero"`
	Result  object         `json:"result,omitzero"`
}

type incoming struct {
	ID     jsontext.Value `json:"id"`
	Method string         `json:"method"`
	Result jsontext.Value `json:"result"`
	Error  *rpcError      `json:"error"`
}

func (m incoming) isRequest() bool { return m.Method != "" && m.ID != nil }

func (m incoming) answers(request outgoing) bool {
	return m.Method == "" && string(m.ID) == string(request.ID)
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("protocol error %d: %s", e.Code, e.Message) }

type transport interface {
	roundTrip(request outgoing) (incoming, error)
	notify(notification outgoing) error
}

// workspace is the client side of roots/list.
type workspace struct {
	mu   sync.Mutex
	dirs []string
}

func newWorkspace(dirs ...string) *workspace { return &workspace{dirs: dirs} }

func (w *workspace) move(dirs ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dirs = dirs
}

func (w *workspace) capabilities() object {
	if w == nil {
		return object{}
	}
	return object{"roots": object{"listChanged": true}}
}

func (w *workspace) answer(request incoming) (outgoing, error) {
	if w == nil || request.Method != methodRootsList {
		return outgoing{}, fmt.Errorf("the server sent an unexpected request %q", request.Method)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	roots := make([]any, len(w.dirs))
	for i, dir := range w.dirs {
		roots[i] = object{"uri": "file://" + dir, "name": dir}
	}
	return outgoing{JSONRPC: jsonrpcVersion, ID: request.ID, Result: object{"roots": roots}}, nil
}

func (w *workspace) handshake() object {
	return object{
		"protocolVersion": sessionProtocol,
		"capabilities":    w.capabilities(),
		"clientInfo":      object{"name": "blackbox", "version": "0"},
	}
}

type session struct {
	transport
	lastID int
}

func (s *session) initialize(client *workspace) error {
	result, err := s.request(methodInitialize, client.handshake())
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	var negotiated struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(result, &negotiated); err != nil {
		return fmt.Errorf("decode the initialize result: %w", err)
	}
	if negotiated.ProtocolVersion != sessionProtocol {
		return fmt.Errorf("negotiated protocol %q, want %q", negotiated.ProtocolVersion, sessionProtocol)
	}
	return s.notify(outgoing{JSONRPC: jsonrpcVersion, Method: methodInitialized})
}

func (s *session) request(method string, params object) (jsontext.Value, error) {
	s.lastID++
	id, err := encode(s.lastID)
	if err != nil {
		return nil, err
	}
	answer, err := s.roundTrip(outgoing{JSONRPC: jsonrpcVersion, ID: id, Method: method, Params: params})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	if answer.Error != nil {
		return nil, answer.Error
	}
	return answer.Result, nil
}

type reply struct {
	text    string
	isError bool
}

func (s *session) call(tool string, args object) (reply, error) {
	result, err := s.request(methodToolsCall, object{"name": tool, "arguments": args})
	if protocol, ok := errors.AsType[*rpcError](err); ok {
		return reply{}, fmt.Errorf("%s answered with a %w, want a tool result", tool, protocol)
	}
	if err != nil {
		return reply{}, err
	}
	var decoded struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent jsontext.Value `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(result, &decoded); err != nil {
		return reply{}, fmt.Errorf("decode the %s result: %w", tool, err)
	}
	if len(decoded.Content) != 1 || decoded.Content[0].Type != "text" {
		return reply{}, fmt.Errorf("%s returned %d content blocks, want one text block: %s", tool, len(decoded.Content), result)
	}
	answer := reply{text: decoded.Content[0].Text, isError: decoded.IsError}
	if answer.isError {
		return answer, nil
	}
	if !strings.HasPrefix(answer.text, "{") {
		if decoded.StructuredContent != nil {
			return reply{}, fmt.Errorf("%s returned structuredContent that is not an object: %s", tool, decoded.StructuredContent)
		}
		return answer, nil
	}
	if err := matchJSON(string(decoded.StructuredContent), answer.text); err != nil {
		return reply{}, fmt.Errorf("structuredContent of %s differs from its text: %w", tool, err)
	}
	return answer, nil
}

func (s *session) succeed(tool string, args object) (string, error) {
	answer, err := s.call(tool, args)
	if err != nil {
		return "", err
	}
	if answer.isError {
		return "", fmt.Errorf("%s failed: %s", tool, answer.text)
	}
	return answer.text, nil
}

func (s *session) expect(tool string, args object, golden string) error {
	text, err := s.succeed(tool, args)
	if err != nil {
		return err
	}
	return matchJSON(text, golden)
}

func (s *session) refuse(tool string, args object, mentions ...string) error {
	answer, err := s.call(tool, args)
	if err != nil {
		return err
	}
	if !answer.isError {
		return fmt.Errorf("%s succeeded, want an error result: %.500s", tool, answer.text)
	}
	for _, mention := range mentions {
		if !strings.Contains(answer.text, mention) {
			return fmt.Errorf("the %s error does not mention %q: %s", tool, mention, answer.text)
		}
	}
	return nil
}

func (s *session) expects(name, tool string, args object, golden string) check {
	return check{name: name, run: func() error { return s.expect(tool, args, golden) }}
}

func (s *session) refuses(name, tool string, args object, mentions ...string) check {
	return check{name: name, run: func() error { return s.refuse(tool, args, mentions...) }}
}

func onSource(source string, payload any) object {
	return object{"source": source, "query": payload}
}

func with(args object, key string, value any) object {
	extended := object{}
	maps.Copy(extended, args)
	extended[key] = value
	return extended
}

// conceal accepts any answer, result or error, that does not contain the secret.
func (s *session) conceal(tool string, args object, secret string) error {
	answer, err := s.call(tool, args)
	if err != nil {
		return err
	}
	if strings.Contains(answer.text, secret) {
		return fmt.Errorf("%s leaked %q: %s", tool, secret, answer.text)
	}
	return nil
}

func (s *session) conceals(name, tool string, args object, secret string) check {
	return check{name: name, run: func() error { return s.conceal(tool, args, secret) }}
}
