package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SessionInfo is the engine's Session.Info subset the bridge consumes.
type SessionInfo struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	Directory string  `json:"directory"`
	ParentID  *string `json:"parentID"`
	Time      struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var debugServeFrames = os.Getenv("MOBILECLAW_ACP_DEBUG_FRAMES") != ""

type acpProxy struct {
	engine        *Engine
	state         localState
	resumeSession string

	models *modelStore

	writeMu sync.Mutex
	out     io.Writer

	nextID  int64
	idMu    sync.Mutex
	pending map[string]chan json.RawMessage

	mu       sync.Mutex
	sessions map[string]*sessionState

	// elicitationForm records whether the client advertised form-mode
	// elicitation in initialize. initialize and question.asked are handled on
	// different goroutines, so the flag is guarded by mu.
	elicitationForm bool
}

func newACPProxy(engine *Engine, state localState) *acpProxy {
	return &acpProxy{
		engine:   engine,
		state:    state,
		models:   newModelStore(engine, state),
		pending:  make(map[string]chan json.RawMessage),
		sessions: make(map[string]*sessionState),
	}
}

func (p *acpProxy) serve(in io.Reader, out io.Writer) error {
	p.out = out
	reader := bufio.NewReaderSize(in, 1<<20)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var msg rpcMessage
		if json.Unmarshal(line, &msg) != nil || msg.JSONRPC != "2.0" {
			if debugServeFrames {
				fmt.Fprintln(os.Stderr, "DBG serve rejected:", string(line)[:min(120, len(line))])
			}
			continue
		}
		if debugServeFrames {
			fmt.Fprintln(os.Stderr, "DBG serve got:", msg.Method, string(msg.ID))
		}
		switch {
		case msg.Method != "" && len(msg.ID) > 0:
			// Client request; handled concurrently so a long turn never
			// blocks cancel or permission responses.
			go p.handleClientRequest(msg)
		case msg.Method != "":
			p.handleClientNotification(msg)
		case len(msg.ID) > 0:
			p.resolvePending(unquoteJSONString(string(msg.ID)), msg)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return nil
}

func (p *acpProxy) handleClientRequest(msg rpcMessage) {
	switch msg.Method {
	case "initialize":
		p.setClientCapabilities(msg.Params)
		p.answer(msg.ID, map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"loadSession": true,
				"promptCapabilities": map[string]any{
					"embeddedContext": false,
					"image":           true,
					"audio":           false,
				},
				"sessionCapabilities": map[string]any{
					"list": map[string]any{},
				},
			},
			"authMethods": []any{},
		})
	case "session/new":
		var params struct {
			Cwd        string `json:"cwd"`
			MCPServers []any  `json:"mcpServers"`
		}
		if json.Unmarshal(msg.Params, &params) != nil {
			p.fail(msg.ID, -32602, "invalid session/new params")
			return
		}
		// Martty's --session-id only resumes its own durable JSONL sessions;
		// an ACP session created by WebMux has no such file, so Martty opens
		// the bridge with --acp --resume <id> and immediately sends
		// session/new. Bind that new session to the requested engine session
		// instead of creating a fresh one, so the terminal resumes the chat's
		// history and context. A stale id falls back to a fresh session.
		p.mu.Lock()
		resumeID := p.resumeSession
		p.mu.Unlock()
		if resumeID != "" {
			if err := p.replaySession(resumeID, params.Cwd); err != nil {
				fmt.Fprintf(os.Stderr, "mobileclaw-acp: resume session %s failed: %v\n", resumeID, err)
				p.mu.Lock()
				p.resumeSession = ""
				p.mu.Unlock()
			} else {
				p.mu.Lock()
				p.resumeSession = ""
				p.mu.Unlock()
				p.answer(msg.ID, map[string]any{
					"sessionId":     resumeID,
					"configOptions": p.models.configOptions(resumeID, params.Cwd),
				})
				return
			}
		}
		info, err := p.engine.createSession(params.Cwd)
		if err != nil {
			p.fail(msg.ID, -32000, fmt.Sprintf("engine session create failed: %v", err))
			return
		}
		p.session(info.ID, params.Cwd)
		p.answer(msg.ID, map[string]any{
			"sessionId":     info.ID,
			"configOptions": p.models.configOptions(info.ID, params.Cwd),
		})
	case "session/load":
		var params struct {
			SessionID  string `json:"sessionId"`
			Cwd        string `json:"cwd"`
			MCPServers []any  `json:"mcpServers"`
		}
		if json.Unmarshal(msg.Params, &params) != nil || params.SessionID == "" {
			p.fail(msg.ID, -32602, "invalid session/load params")
			return
		}
		if err := p.replaySession(params.SessionID, params.Cwd); err != nil {
			p.fail(msg.ID, -32000, fmt.Sprintf("engine session load failed: %v", err))
			return
		}
		st := p.session(params.SessionID, params.Cwd)
		p.mu.Lock()
		if p.resumeSession == params.SessionID {
			p.resumeSession = ""
		}
		p.mu.Unlock()
		p.answer(msg.ID, map[string]any{
			"configOptions": p.models.configOptions(params.SessionID, params.Cwd),
		})
		_ = st
	case "session/list":
		var params struct {
			Cwd    string `json:"cwd"`
			Cursor string `json:"cursor"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		sessions, err := p.listSessions(params.Cwd)
		if err != nil {
			p.fail(msg.ID, -32000, fmt.Sprintf("engine session list failed: %v", err))
			return
		}
		page, next, err := paginateSessions(sessions, params.Cursor)
		if err != nil {
			p.fail(msg.ID, -32602, "invalid session/list cursor")
			return
		}
		p.answer(msg.ID, map[string]any{
			"sessions":   page,
			"nextCursor": next,
		})
	case "session/prompt":
		go p.handlePrompt(msg)
	case "session/set_config_option":
		var params struct {
			SessionID string          `json:"sessionId"`
			ConfigID  string          `json:"configId"`
			Value     json.RawMessage `json:"value"`
		}
		if json.Unmarshal(msg.Params, &params) != nil || params.SessionID == "" {
			p.fail(msg.ID, -32602, "invalid config option request")
			return
		}
		if params.ConfigID != modelOptionID {
			p.fail(msg.ID, -32602, "unknown config option")
			return
		}
		model := configValueString(params.Value)
		if model == "" {
			p.fail(msg.ID, -32602, "model value must be a string")
			return
		}
		if !p.models.selectModel(params.SessionID, model) {
			p.fail(msg.ID, -32602, "unknown model")
			return
		}
		p.answer(msg.ID, map[string]any{
			"configOptions": p.models.configOptions(params.SessionID, p.session(params.SessionID, "").cwd),
		})
	default:
		p.fail(msg.ID, -32601, fmt.Sprintf("method not supported: %s", msg.Method))
	}
}

func (p *acpProxy) handleClientNotification(msg rpcMessage) {
	switch msg.Method {
	case "session/cancel":
		var params struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(msg.Params, &params) != nil || params.SessionID == "" {
			return
		}
		st := p.lookup(params.SessionID)
		if st == nil {
			return
		}
		st.markCancelled()
		_, _ = p.engine.do("POST", "/session/"+params.SessionID+"/abort", map[string]any{})
	case "session/set_mode":
		// The engine picks the agent per prompt; WebMux does not send this.
	default:
	}
}

func (p *acpProxy) handlePrompt(msg rpcMessage) {
	var params struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			URI      string `json:"uri"`
			Name     string `json:"name"`
		} `json:"prompt"`
	}
	if json.Unmarshal(msg.Params, &params) != nil || params.SessionID == "" {
		p.fail(msg.ID, -32602, "invalid session/prompt params")
		return
	}
	st := p.lookup(params.SessionID)
	if st == nil {
		p.fail(msg.ID, -32002, "unknown session: "+params.SessionID)
		return
	}

	parts := make([]map[string]any, 0, len(params.Prompt))
	for _, block := range params.Prompt {
		switch block.Type {
		case "text":
			parts = append(parts, map[string]any{"type": "text", "text": block.Text})
		case "image":
			parts = append(parts, map[string]any{
				"type":     "file",
				"mime":     block.MimeType,
				"url":      "data:" + block.MimeType + ";base64," + block.Data,
				"filename": "image",
			})
		case "resource_link":
			parts = append(parts, map[string]any{"type": "text", "text": block.Name + "\n" + block.URI})
		case "resource":
			parts = append(parts, map[string]any{"type": "text", "text": block.URI})
		default:
			parts = append(parts, map[string]any{"type": "text", "text": ""})
		}
	}

	body := map[string]any{"parts": parts}
	if model := p.models.binding(params.SessionID); model != "" {
		if providerID, modelID, ok := splitModelID(model); ok {
			body["model"] = map[string]string{"providerID": providerID, "modelID": modelID}
		}
	}

	st.beginTurn()
	_, err := p.engine.do("POST", "/session/"+params.SessionID+"/prompt_async", body)
	if err != nil {
		msg404 := strings.Contains(err.Error(), ": 404 ")
		if msg404 {
			st.endTurn()
			p.fail(msg.ID, -32000, fmt.Sprintf("engine prompt failed: %v", err))
			return
		}
		// The engine streams early failures (e.g. provider auth) as events
		// and answers the async POST with an error status; give the event
		// stream a grace window to deliver the turn end before surfacing.
		st.setHTTPFailure(engineFailureText(err))
		// The engine can also answer prompt_async with a non-2xx while it is
		// still running the turn and streaming events. Wait the no-event grace
		// first: if it expires after an event was seen, the turn is live and we
		// must wait for its real end (session.idle) instead of answering now.
		if !st.waitDone(promptPostNoEventGrace) && st.sawEvent() {
			st.waitDone(promptTurnTimeout)
		}
	} else {
		st.waitDone(promptTurnTimeout)
	}

	// An engine failure that produced no assistant text would otherwise be
	// invisible: WebMux only sees a stop reason. Show the provider/model
	// message, then end the turn normally instead of reporting a refusal.
	if text := st.hiddenFailure(); text != "" {
		p.notifySession(params.SessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": text},
		})
	}

	stop := st.stopReason()
	p.answer(msg.ID, map[string]any{"stopReason": stop})
}

// engineFailureText extracts the human message from an engine error body.
// Providers return {"message": ...}, {"error": "..."} or
// {"error": {"message": ...}}; fall back to the raw body.
func engineFailureText(err error) string {
	var ee *EngineError
	if !errors.As(err, &ee) {
		return err.Error()
	}
	var body struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal([]byte(ee.Body), &body) == nil {
		if body.Message != "" {
			return body.Message
		}
		if len(body.Error) > 0 {
			var text string
			if json.Unmarshal(body.Error, &text) == nil && text != "" {
				return text
			}
			var nested struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(body.Error, &nested) == nil && nested.Message != "" {
				return nested.Message
			}
		}
	}
	return strings.TrimSpace(ee.Body)
}

// promptPostNoEventGrace bounds how long an errored prompt_async POST waits for
// the first engine event before deciding the turn never started.
var promptPostNoEventGrace = 30 * time.Second

// promptTurnTimeout bounds how long a running turn is allowed to stream before
// the handler gives up waiting for session.idle.
const promptTurnTimeout = 30 * time.Minute

// replaySession fetches the stored messages and pushes them as session/update
// notifications so the client rebuilds the transcript before its load result.
func (p *acpProxy) replaySession(sessionID, cwd string) error {
	data, err := p.engine.do("GET", "/session/"+sessionID+"/message", nil)
	if err != nil {
		return err
	}
	var history []struct {
		Info struct {
			ID   string `json:"id"`
			Role string `json:"role"`
		} `json:"info"`
		Parts []enginePart `json:"parts"`
	}
	if err := json.Unmarshal(data, &history); err != nil {
		return err
	}
	p.session(sessionID, cwd)
	for _, msg := range history {
		for _, part := range msg.Parts {
			for _, update := range partToUpdates(part, msg.Info.Role, true) {
				p.notifySession(sessionID, update)
			}
		}
	}
	return nil
}

func (p *acpProxy) listSessions(cwd string) ([]sessionInfo, error) {
	path := "/session?roots=true"
	if cwd != "" {
		path = "/session?roots=true&directory=" + url.QueryEscape(cwd)
	}
	data, err := p.engine.do("GET", path, nil)
	if err != nil {
		return nil, err
	}
	var engineSessions []SessionInfo
	if err := json.Unmarshal(data, &engineSessions); err != nil {
		return nil, err
	}
	out := make([]sessionInfo, 0, len(engineSessions))
	for _, s := range engineSessions {
		if s.ParentID != nil && *s.ParentID != "" {
			continue
		}
		if cwd != "" && s.Directory != cwd {
			continue
		}
		out = append(out, sessionInfo{
			SessionID: s.ID,
			Cwd:       s.Directory,
			Title:     s.Title,
			UpdatedAt: millisToRFC3339(s.Time.Updated),
		})
	}
	return out, nil
}

func millisToRFC3339(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func (p *acpProxy) lookup(sessionID string) *sessionState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[sessionID]
}

func (p *acpProxy) session(sessionID, cwd string) *sessionState {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.sessions[sessionID]
	if !ok {
		st = newSessionState(sessionID, cwd)
		p.sessions[sessionID] = st
	} else if cwd != "" && st.cwd == "" {
		st.cwd = cwd
	}
	return st
}

// --- outbound frames ---------------------------------------------------------

func (p *acpProxy) answer(id json.RawMessage, result any) {
	encoded, err := json.Marshal(result)
	if err != nil {
		p.fail(id, -32603, "result encoding failed")
		return
	}
	p.writeFrame(rpcMessage{JSONRPC: "2.0", ID: id, Result: encoded})
}

func (p *acpProxy) fail(id json.RawMessage, code int, message string) {
	p.writeFrame(rpcMessage{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}

func (p *acpProxy) notifySession(sessionID string, update any) {
	encoded, err := json.Marshal(update)
	if err != nil {
		return
	}
	p.writeFrame(rpcMessage{
		JSONRPC: "2.0",
		Method:  "session/update",
		Params:  mustJSON(map[string]any{"sessionId": sessionID, "update": json.RawMessage(encoded)}),
	})
}

func (p *acpProxy) writeFrame(msg rpcMessage) {
	encoded, err := json.Marshal(msg)
	if err != nil {
		return
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, _ = p.out.Write(append(encoded, '\n'))
}

func mustJSON(v any) json.RawMessage {
	encoded, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return encoded
}

// --- requests the bridge sends to the client ---------------------------------

func (p *acpProxy) requestClient(method string, params any) (json.RawMessage, error) {
	p.idMu.Lock()
	p.nextID++
	id := fmt.Sprintf("bridge-%d", p.nextID)
	ch := make(chan json.RawMessage, 1)
	p.pending[id] = ch
	p.idMu.Unlock()

	p.writeFrame(rpcMessage{JSONRPC: "2.0", ID: json.RawMessage(strconv.Quote(id)), Method: method, Params: mustJSON(params)})

	select {
	case result := <-ch:
		return result, nil
	case <-time.After(10 * time.Minute):
		p.idMu.Lock()
		delete(p.pending, id)
		p.idMu.Unlock()
		return nil, errors.New("client did not answer " + method + " in time")
	}
}

// unquoteJSONString strips the JSON string quoting from a raw id, so the
// pending-request map keys match regardless of how the client echoes them.
func unquoteJSONString(raw string) string {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		var out string
		if json.Unmarshal([]byte(raw), &out) == nil {
			return out
		}
		return raw[1 : len(raw)-1]
	}
	return raw
}

func (p *acpProxy) resolvePending(id string, msg rpcMessage) {
	p.idMu.Lock()
	ch, ok := p.pending[id]
	delete(p.pending, id)
	p.idMu.Unlock()
	if !ok {
		return
	}
	if msg.Error != nil {
		encoded, _ := json.Marshal(msg.Error)
		ch <- encoded
		close(ch)
		return
	}
	ch <- msg.Result
	close(ch)
}

// setClientCapabilities records the optional client capabilities the bridge
// can use. Only form-mode elicitation changes behavior: it lets question asks
// open a real form instead of a permission request.
func (p *acpProxy) setClientCapabilities(params json.RawMessage) {
	var request struct {
		ClientCapabilities struct {
			Elicitation struct {
				Form json.RawMessage `json:"form"`
			} `json:"elicitation"`
		} `json:"clientCapabilities"`
	}
	if json.Unmarshal(params, &request) != nil {
		return
	}
	form := strings.TrimSpace(string(request.ClientCapabilities.Elicitation.Form))
	enabled := form != "" && form != "null" && form != "false"
	p.mu.Lock()
	p.elicitationForm = enabled
	p.mu.Unlock()
}

func (p *acpProxy) supportsElicitationForm() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.elicitationForm
}

// elicitQuestion surfaces a single engine question as a form-mode
// elicitation/create. Clients with an auto permission mode answer
// session/request_permission silently, but forms always ask.
func (p *acpProxy) elicitQuestion(sessionID string, question questionItem, toolCallID string) (selected string, cancelled bool, err error) {
	choices := make([]map[string]any, 0, len(question.Options))
	for _, opt := range question.Options {
		choice := map[string]any{"const": opt.Label, "title": opt.Label}
		if opt.Description != "" {
			choice["description"] = opt.Description
		}
		choices = append(choices, choice)
	}
	message := question.Header
	if message == "" {
		message = question.Question
	}
	params := map[string]any{
		"mode":      "form",
		"sessionId": sessionID,
		"message":   message,
		"requestedSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"answer": map[string]any{
					"type":  "string",
					"title": question.Question,
					"oneOf": choices,
				},
			},
			"required": []string{"answer"},
		},
	}
	if toolCallID != "" {
		params["toolCallId"] = toolCallID
	}
	result, rerr := p.requestClient("elicitation/create", params)
	if rerr != nil {
		return "", true, rerr
	}
	var response struct {
		Action  string                     `json:"action"`
		Content map[string]json.RawMessage `json:"content"`
	}
	if json.Unmarshal(result, &response) != nil {
		return "", true, errors.New("malformed elicitation result")
	}
	if response.Action != "accept" {
		return "", true, nil
	}
	if json.Unmarshal(response.Content["answer"], &selected) != nil || selected == "" {
		return "", true, errors.New("elicitation answer missing")
	}
	return selected, false, nil
}

// requestPermission surfaces an engine permission/question to the ACP client
// and maps the answer back to the engine's reply vocabulary.
func (p *acpProxy) requestPermission(sessionID string, params map[string]any) (selected string, cancelled bool, err error) {
	params["sessionId"] = sessionID
	result, rerr := p.requestClient("session/request_permission", params)
	if rerr != nil {
		return "", true, rerr
	}
	var outcome struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	if json.Unmarshal(result, &outcome) != nil {
		return "", true, errors.New("malformed permission outcome")
	}
	if outcome.Outcome.Outcome != "selected" {
		return "", true, nil
	}
	return outcome.Outcome.OptionID, false, nil
}

// pumpEvents drains the engine bus into the ACP session states. A closed
// channel (engine death, SSE loss) finishes every active turn so prompts do
// not hang forever on a dead engine.
func (p *acpProxy) pumpEvents(events <-chan Event) {
	for ev := range events {
		p.dispatch(ev)
	}
	p.mu.Lock()
	states := make([]*sessionState, 0, len(p.sessions))
	for _, st := range p.sessions {
		states = append(states, st)
	}
	p.mu.Unlock()
	for _, st := range states {
		st.endTurn()
	}
}

func (p *acpProxy) dispatch(ev Event) {
	switch ev.Type {
	case "message.updated":
		var props struct {
			Info struct {
				ID        string            `json:"id"`
				Role      string            `json:"role"`
				SessionID string            `json:"sessionID"`
				Error     *messageErrorInfo `json:"error"`
			} `json:"info"`
		}
		if json.Unmarshal(ev.Properties, &props) != nil {
			return
		}
		st := p.lookup(props.Info.SessionID)
		if st == nil {
			return
		}
		st.markSawEvent()
		st.recordMessage(props.Info.ID, props.Info.Role, props.Info.Error)
	case "message.part.updated":
		var props struct {
			Part enginePart `json:"part"`
		}
		if json.Unmarshal(ev.Properties, &props) != nil {
			return
		}
		st := p.lookup(props.Part.SessionID)
		if st == nil {
			return
		}
		st.markSawEvent()
		for _, update := range st.translatePart(props.Part, false) {
			p.notifySession(props.Part.SessionID, update)
		}
	case "session.idle":
		var props struct {
			SessionID string `json:"sessionID"`
		}
		if json.Unmarshal(ev.Properties, &props) != nil {
			return
		}
		if st := p.lookup(props.SessionID); st != nil {
			st.endTurn()
		}
	case "session.status":
		var props struct {
			SessionID string `json:"sessionID"`
			Status    struct {
				Type string `json:"type"`
			} `json:"status"`
		}
		if json.Unmarshal(ev.Properties, &props) != nil {
			return
		}
		if props.Status.Type == "idle" {
			if st := p.lookup(props.SessionID); st != nil {
				st.endTurn()
			}
		}
	case "permission.asked":
		var req permissionRequest
		if json.Unmarshal(ev.Properties, &req) != nil {
			return
		}
		p.handlePermissionAsk(req)
	case "question.asked":
		var req questionRequest
		if json.Unmarshal(ev.Properties, &req) != nil {
			return
		}
		p.handleQuestionAsk(req)
	}
}

// handlePermissionAsk maps the engine's permission dialog onto ACP
// request_permission. The session is looked up by the engine session id; asks
// for sessions the client never opened are approved "once" so background
// tasks (scheduler, compaction) do not wedge on an invisible dialog.
func (p *acpProxy) handlePermissionAsk(req permissionRequest) {
	st := p.lookup(req.SessionID)
	if st == nil {
		_, _ = p.engine.do("POST", "/permission/"+req.ID+"/reply", map[string]any{"reply": "once"})
		return
	}
	params := permissionParams(req, st.lastToolTitle())
	optionID, cancelled, err := p.requestPermission(req.SessionID, params)
	reply := "reject"
	if err == nil && !cancelled {
		switch optionID {
		case "always":
			reply = "always"
		case "once":
			reply = "once"
		}
	}
	_, _ = p.engine.do("POST", "/permission/"+req.ID+"/reply", map[string]any{"reply": reply})
}

// handleQuestionAsk maps a single-question ask onto ACP. When the client
// advertised form elicitation, the question opens an elicitation/create form,
// which clients show even in auto permission mode. Otherwise it falls back to
// request_permission with the question's options as choices. Multi-question
// prompts and custom input have no equivalent here, so they are rejected (the
// model falls back to making its own assumption).
func (p *acpProxy) handleQuestionAsk(req questionRequest) {
	st := p.lookup(req.SessionID)
	if st == nil || len(req.Questions) != 1 {
		_, _ = p.engine.do("POST", "/question/"+req.ID+"/reject", map[string]any{})
		return
	}
	question := req.Questions[0]
	if p.supportsElicitationForm() {
		selected, cancelled, err := p.elicitQuestion(req.SessionID, question, st.lastToolCallID())
		if err != nil || cancelled || selected == "" {
			_, _ = p.engine.do("POST", "/question/"+req.ID+"/reject", map[string]any{})
			return
		}
		body := map[string]any{"answers": [][]string{{selected}}}
		_, _ = p.engine.do("POST", "/question/"+req.ID+"/reply", body)
		return
	}
	options := make([]map[string]any, 0, len(question.Options)+1)
	for _, opt := range question.Options {
		name := opt.Label
		if opt.Description != "" {
			name = opt.Label + " — " + opt.Description
		}
		options = append(options, map[string]any{
			"optionId": opt.Label,
			"name":     name,
			"kind":     "allow_once",
		})
	}
	options = append(options, map[string]any{
		"optionId": "__reject__",
		"name":     "Reject question",
		"kind":     "reject_once",
	})
	params := map[string]any{
		"options": options,
		"kind":    "other",
		"title":   question.Header,
		"rawInput": map[string]any{
			"question": question.Question,
			"header":   question.Header,
		},
	}
	if st.lastToolCallID() != "" {
		params["toolCall"] = map[string]any{
			"toolCallId": st.lastToolCallID(),
		}
	}
	optionID, _, err := p.requestPermission(req.SessionID, params)
	if err != nil || optionID == "" || optionID == "__reject__" {
		_, _ = p.engine.do("POST", "/question/"+req.ID+"/reject", map[string]any{})
		return
	}
	answers := []string{optionID}
	body := map[string]any{"answers": [][]string{answers}}
	_, _ = p.engine.do("POST", "/question/"+req.ID+"/reply", body)
}

// --- session/list pagination --------------------------------------------------

type sessionInfo struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type sessionCursor struct {
	SessionID string `json:"sessionId"`
	UpdatedAt string `json:"updatedAt"`
}

const listLimit = 200

func paginateSessions(sessions []sessionInfo, cursor string) ([]sessionInfo, string, error) {
	start := 0
	if cursor != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			return nil, "", err
		}
		var marker sessionCursor
		if json.Unmarshal(decoded, &marker) != nil || marker.SessionID == "" {
			return nil, "", errors.New("incomplete cursor")
		}
		found := false
		for i, session := range sessions {
			if session.SessionID == marker.SessionID && session.UpdatedAt == marker.UpdatedAt {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return nil, "", errors.New("cursor session not found")
		}
	}

	end := min(start+listLimit, len(sessions))
	page := sessions[start:end]
	if end == len(sessions) {
		return page, "", nil
	}
	last := page[len(page)-1]
	encoded, err := json.Marshal(sessionCursor{SessionID: last.SessionID, UpdatedAt: last.UpdatedAt})
	if err != nil {
		return nil, "", err
	}
	return page, base64.RawURLEncoding.EncodeToString(encoded), nil
}
