package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// settings is the slice of the kernel API the proxy needs. Keeping it an
// interface lets the protocol tests run without a kernel.
type settings interface {
	waitReady() error
	bashMode() (string, error)
	setBashMode(string) error
	networkPolicy() (string, error)
	setNetworkPolicy(string) error
	permissions() ([]permissionRule, error)
	setPermission(string, string) error
	whitelist() ([]string, error)
	setWhitelist([]string) error
	abortSession(string) error
	summarizeSession(string) error
	sessionTodo(string) (json.RawMessage, error)
	sessionDiff(string) (json.RawMessage, error)
}

// store keeps one preference snapshot per ACP session so a reload restores
// what the chat had, even though each proxy run starts from the account
// defaults.
type store interface {
	load(sessionID string) (prefs, bool)
	save(sessionID string, p prefs) error
}

type pendingCall struct {
	method    string
	sessionID string
}

type proxyState struct {
	out    *frameWriter
	kernel settings
	store  store

	mu       sync.Mutex
	pending  map[string]pendingCall
	prefs    map[string]prefs
	options  map[string]json.RawMessage
	ready    bool
	readyErr error
	seq      int
}

type frameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *frameWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	written := 0
	for len(p) > 0 {
		n, err := w.w.Write(p)
		written += n
		p = p[n:]
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

func newProxyState(out io.Writer, kernel settings, snapshots store) *proxyState {
	return &proxyState{
		out:     &frameWriter{w: out},
		kernel:  kernel,
		store:   snapshots,
		pending: map[string]pendingCall{},
		prefs:   map[string]prefs{},
		options: map[string]json.RawMessage{},
	}
}

// frame is the subset of a JSON-RPC frame the proxy inspects.
type frame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

// interceptClient records the session requests whose answers need the proxy's
// options, and answers the calls it owns itself. Every other frame passes.
func (s *proxyState) interceptClient(line []byte) []byte {
	var msg frame
	if json.Unmarshal(line, &msg) != nil || len(msg.ID) == 0 {
		return line
	}
	switch msg.Method {
	case "session/new", "session/load", "session/resume":
		var params struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		s.mu.Lock()
		s.pending[string(msg.ID)] = pendingCall{method: msg.Method, sessionID: params.SessionID}
		s.mu.Unlock()
		return line
	case "session/set_config_option":
		if s.setConfigOption(msg) {
			return nil
		}
		// The kernel answers a vendor option change with its own option list
		// only, so the answer has to be merged as well, or the client would
		// drop the proxy's options from its config panel.
		var params struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		s.mu.Lock()
		s.pending[string(msg.ID)] = pendingCall{method: msg.Method, sessionID: params.SessionID}
		s.mu.Unlock()
		return line
	case "session/prompt":
		if s.commandPrompt(msg) {
			return nil
		}
		return line
	}
	return line
}

// rewriteServer merges the proxy's options into the answers it caused and its
// commands into the kernel's command list. Every other frame passes.
//
// Frames are patched as decoded maps, not through frame, so fields the proxy
// does not model (jsonrpc, _meta, and anything a future kernel adds) survive
// the round trip byte for byte in meaning.
func (s *proxyState) rewriteServer(line []byte) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil || fields == nil {
		return line
	}
	if _, isNotification := fields["method"]; isNotification {
		return s.rewriteNotification(fields, line)
	}
	id, ok := fields["id"]
	if !ok || len(id) == 0 || string(id) == "null" {
		return line
	}

	s.mu.Lock()
	call, pending := s.pending[string(id)]
	if pending {
		delete(s.pending, string(id))
	}
	s.mu.Unlock()
	if !pending {
		return line
	}
	result, ok := fields["result"]
	if !ok || len(result) == 0 {
		return line
	}
	patched, err := s.mergeSessionResult(call, result)
	if err != nil {
		return line
	}
	fields["result"] = patched
	return appendFrame(fields, line)
}

func (s *proxyState) rewriteNotification(fields map[string]json.RawMessage, line []byte) []byte {
	var method string
	if json.Unmarshal(fields["method"], &method) != nil || method != "session/update" {
		return line
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(fields["params"], &params) != nil || params == nil {
		return line
	}
	var update map[string]json.RawMessage
	if json.Unmarshal(params["update"], &update) != nil || update == nil {
		return line
	}
	var kind string
	if json.Unmarshal(update["sessionUpdate"], &kind) != nil {
		return line
	}
	sessionID := ""
	if raw, ok := params["sessionId"]; ok {
		_ = json.Unmarshal(raw, &sessionID)
	}
	switch kind {
	case "available_commands_update":
		merged, err := mergeCommands(update["availableCommands"], proxyCommands)
		if err != nil {
			return line
		}
		update["availableCommands"] = merged
	case "config_option_update":
		merged, err := mergeOptions(update["configOptions"], s.prefsFor(sessionID).options())
		if err != nil {
			return line
		}
		update["configOptions"] = merged
		s.mu.Lock()
		s.options[sessionID] = merged
		s.mu.Unlock()
	default:
		return line
	}
	params["update"] = mustMarshal(update)
	fields["params"] = mustMarshal(params)
	return appendFrame(fields, line)
}

// appendFrame re-encodes a patched frame, or returns the original line when
// encoding fails, so a rewrite never loses a message.
func appendFrame(fields map[string]json.RawMessage, original []byte) []byte {
	encoded, err := json.Marshal(fields)
	if err != nil {
		return original
	}
	return append(encoded, '\n')
}

// mergeSessionResult attaches the proxy's options to a session/new, load or
// resume answer, restoring the session's snapshot first when it has one.
func (s *proxyState) mergeSessionResult(call pendingCall, result json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(result, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("empty session result")
	}
	sessionID := call.sessionID
	var fromResult string
	if raw, ok := fields["sessionId"]; ok {
		if err := json.Unmarshal(raw, &fromResult); err == nil && fromResult != "" {
			sessionID = fromResult
		}
	}
	if sessionID == "" {
		return nil, errors.New("session result without sessionId")
	}

	if call.method == "session/set_config_option" {
		merged, err := mergeOptions(fields["configOptions"], s.prefsFor(sessionID).options())
		if err != nil {
			return nil, err
		}
		fields["configOptions"] = merged
		s.mu.Lock()
		s.options[sessionID] = merged
		s.mu.Unlock()
		return json.Marshal(fields)
	}

	// The options must show up even when the kernel's HTTP API is not
	// answering yet: a missing option reads to the client as "this agent has
	// no such setting", which is the gap this proxy exists to close.
	p, stored := s.store.load(sessionID)
	if stored {
		p = p.normalized()
	}
	switch {
	case s.kernel.waitReady() != nil:
		if !stored {
			p = defaultPrefs()
		}
	case stored && call.method != "session/new":
		if err := p.apply(s.kernel); err != nil {
			return nil, err
		}
	default:
		current, err := readPrefs(s.kernel)
		if err != nil {
			if !stored {
				p = defaultPrefs()
			}
			break
		}
		p = current
		_ = s.store.save(sessionID, p)
	}

	merged, err := mergeOptions(fields["configOptions"], p.options())
	if err != nil {
		return nil, err
	}
	fields["configOptions"] = merged

	s.mu.Lock()
	s.prefs[sessionID] = p
	s.options[sessionID] = merged
	s.mu.Unlock()
	return json.Marshal(fields)
}

// setConfigOption answers the calls for the proxy's options and applies them
// to the kernel. It reports whether the option belongs to the proxy.
func (s *proxyState) setConfigOption(msg frame) bool {
	var params struct {
		SessionID string          `json:"sessionId"`
		ConfigID  string          `json:"configId"`
		Value     json.RawMessage `json:"value"`
	}
	if json.Unmarshal(msg.Params, &params) != nil {
		return false
	}
	if _, ok := specByID(params.ConfigID); !ok {
		return false
	}
	value, err := optionValue(params.Value)
	if err != nil {
		s.respondError(msg.ID, -32602, err.Error())
		return true
	}

	if err := s.kernel.waitReady(); err != nil {
		s.respondError(msg.ID, -32603, err.Error())
		return true
	}
	p, ok := s.sessionPrefs(params.SessionID)
	if !ok {
		current, err := readPrefs(s.kernel)
		if err != nil {
			s.respondError(msg.ID, -32603, err.Error())
			return true
		}
		p = current
	}
	owned, err := p.set(params.ConfigID, value)
	if !owned {
		return false
	}
	if err != nil {
		s.respondError(msg.ID, -32602, err.Error())
		return true
	}
	if err := p.apply(s.kernel); err != nil {
		s.respondError(msg.ID, -32603, err.Error())
		return true
	}
	if err := s.store.save(params.SessionID, p); err != nil {
		s.respondError(msg.ID, -32603, err.Error())
		return true
	}

	merged, err := mergeOptions(s.sessionOptions(params.SessionID), p.options())
	if err != nil {
		s.respondError(msg.ID, -32603, err.Error())
		return true
	}
	s.mu.Lock()
	s.prefs[params.SessionID] = p
	s.options[params.SessionID] = merged
	s.mu.Unlock()
	s.respond(msg.ID, map[string]json.RawMessage{"configOptions": merged})
	return true
}

// commandPrompt answers the proxy's slash commands. It reports whether the
// prompt was one of them.
func (s *proxyState) commandPrompt(msg frame) bool {
	var params struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if json.Unmarshal(msg.Params, &params) != nil {
		return false
	}
	text := ""
	for _, part := range params.Prompt {
		if part.Type == "text" {
			text += part.Text
		}
	}
	command, args, ok := parseCommand(text)
	if !ok {
		return false
	}
	if err := s.kernel.waitReady(); err != nil {
		s.respondError(msg.ID, -32603, err.Error())
		return true
	}
	reply := s.runCommand(params.SessionID, command, args)
	s.sendAgentText(params.SessionID, reply)
	s.respond(msg.ID, map[string]json.RawMessage{"stopReason": json.RawMessage(`"end_turn"`)})
	return true
}

func (s *proxyState) sendAgentText(sessionID, text string) {
	s.mu.Lock()
	s.seq++
	id := fmt.Sprintf("codearts-acp-proxy-%d", s.seq)
	s.mu.Unlock()
	if text != "" && text[len(text)-1] != '\n' {
		text += "\n"
	}
	s.emitUpdate(sessionID, map[string]json.RawMessage{
		"sessionUpdate": json.RawMessage(`"agent_message_chunk"`),
		"messageId":     mustMarshal(id),
		"content":       mustMarshal(map[string]string{"type": "text", "text": text}),
	})
}

// emitOptions tells the client that option values changed, so a slash command
// shows up in the config panel the way a UI-driven change does.
func (s *proxyState) emitOptions(sessionID string, p prefs) {
	merged, err := mergeOptions(s.sessionOptions(sessionID), p.options())
	if err != nil {
		return
	}
	s.mu.Lock()
	s.options[sessionID] = merged
	s.mu.Unlock()
	s.emitUpdate(sessionID, map[string]json.RawMessage{
		"sessionUpdate": json.RawMessage(`"config_option_update"`),
		"configOptions": merged,
	})
}

func (s *proxyState) emitUpdate(sessionID string, update map[string]json.RawMessage) {
	s.writeFrame(map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`),
		"method":  json.RawMessage(`"session/update"`),
		"params": mustMarshal(map[string]json.RawMessage{
			"sessionId": mustMarshal(sessionID),
			"update":    mustMarshal(update),
		}),
	})
}

func (s *proxyState) respond(id json.RawMessage, result any) {
	encoded, err := json.Marshal(result)
	if err != nil {
		s.respondError(id, -32603, "response encoding failed")
		return
	}
	s.writeFrame(map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`),
		"id":      id,
		"result":  encoded,
	})
}

func (s *proxyState) respondError(id json.RawMessage, code int, message string) {
	body := mustMarshal(map[string]json.RawMessage{
		"code":    mustMarshal(code),
		"message": mustMarshal(message),
	})
	s.writeFrame(map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`),
		"id":      id,
		"error":   body,
	})
}

func (s *proxyState) writeFrame(fields map[string]json.RawMessage) {
	encoded, err := json.Marshal(fields)
	if err != nil {
		return
	}
	_, _ = s.out.Write(append(encoded, '\n'))
}

func (s *proxyState) sessionPrefs(sessionID string) (prefs, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.prefs[sessionID]
	return p, ok
}

// prefsFor returns the session's preferences, falling back to its snapshot and
// then to the defaults, so every answer carries the proxy's options even
// before the kernel has been asked.
func (s *proxyState) prefsFor(sessionID string) prefs {
	if p, ok := s.sessionPrefs(sessionID); ok {
		return p
	}
	if p, ok := s.store.load(sessionID); ok {
		return p.normalized()
	}
	return defaultPrefs()
}

func (s *proxyState) sessionOptions(sessionID string) json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.options[sessionID]
}

// optionValue reads a select value from the two shapes ACP allows.
func optionValue(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("missing config value")
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, nil
	}
	return "", errors.New("config value must be a string")
}

func mustMarshal(v any) json.RawMessage {
	encoded, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return encoded
}

var errUnknownValueType = errors.New("unknown config value")

func errUnknownValue(id, value string) error {
	return fmt.Errorf("unknown value %q for config option %q", value, id)
}
