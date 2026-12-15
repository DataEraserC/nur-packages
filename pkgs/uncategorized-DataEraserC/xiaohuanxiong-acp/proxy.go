package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const listLimit = 200

type sessionInfo struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type listResponse struct {
	Sessions   []sessionInfo `json:"sessions"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type sessionContext struct {
	Cwd        string          `json:"cwd"`
	MCPServers json.RawMessage `json:"mcpServers,omitempty"`
}

type proxyState struct {
	mu            sync.Mutex
	initID        string
	resumeID      string
	resumeDone    bool
	out           *frameWriter
	models        *modelStore
	pending       map[string]string
	pendingParams map[string]json.RawMessage
	sessionCtx    map[string]sessionContext
	syntheticIDs  map[string]bool
	toVendor      chan []byte
	steer         map[string]json.RawMessage
	nextSteer     int

	clientFormElicitation bool
	prompts               map[string]*activePrompt
	pendingPauses         map[string]*pauseRequest
	elicitations          map[string]*elicitationWait
	resumePrompts         map[string]string
}

func (s *proxyState) nextRequestID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	syntheticIDCounter++
	return fmt.Sprintf("acp-proxy-%d", syntheticIDCounter)
}

var syntheticIDCounter int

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

func newProxyState(out io.Writer, resumeID string, models *modelStore) *proxyState {
	state := &proxyState{
		out:           &frameWriter{w: out},
		resumeID:      resumeID,
		models:        models,
		pending:       map[string]string{},
		pendingParams: map[string]json.RawMessage{},
		sessionCtx:    map[string]sessionContext{},
		syntheticIDs:  map[string]bool{},
		toVendor:      make(chan []byte, 32),
		prompts:       map[string]*activePrompt{},
		pendingPauses: map[string]*pauseRequest{},
		elicitations:  map[string]*elicitationWait{},
		resumePrompts: map[string]string{},
		steer:         map[string]json.RawMessage{},
	}
	if models != nil {
		go models.models()
	}
	return state
}

func serve(real, configDir string) error {
	cmd := exec.Command(real)
	cmd.Env = hostRuntimeEnv(os.Environ())
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	pgid := cmd.Process.Pid
	stopSignals := make(chan struct{})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case <-signals:
			_ = syscall.Kill(-pgid, syscall.SIGTERM)
		case <-stopSignals:
			return
		}
		select {
		case <-time.After(3 * time.Second):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		case <-stopSignals:
		}
	}()
	err = proxyProcess(os.Stdin, os.Stdout, stdin, stdout, cmd.Wait, configDir)
	close(stopSignals)
	signal.Stop(signals)
	return err
}

func proxyProcess(
	clientIn io.ReadCloser,
	clientOut io.Writer,
	vendorIn io.WriteCloser,
	vendorOut io.Reader,
	waitVendor func() error,
	configDir string,
) error {
	state := newProxyState(clientOut, os.Getenv("XIAOHUANXIONG_ACP_RESUME_SESSION"), newModelStore(configDir))
	vendorWriter := &frameWriter{w: vendorIn}
	var closeVendorIn sync.Once
	closeInput := func() {
		closeVendorIn.Do(func() { _ = vendorIn.Close() })
	}
	go func() {
		for frame := range state.toVendor {
			writeAll(vendorWriter, frame)
		}
	}()
	go func() {
		forward(clientIn, vendorWriter, state.interceptClient, "client")
		closeInput()
	}()
	forward(vendorOut, state.out, state.rewriteServer, "vendor")
	close(state.toVendor)
	_ = clientIn.Close()
	closeInput()
	return waitVendor()
}

func forward(src io.Reader, dst io.Writer, transform func(line []byte) []byte, label string) {
	debug := os.Getenv("ACP_BRIDGE_DEBUG") != ""
	r := bufio.NewReaderSize(src, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			if debug {
				debugFrame(label+"<-", line)
			}
			if out := transform(line); len(out) > 0 {
				if debug {
					debugFrame(label+"->", out)
				}
				writeAll(dst, out)
			}
		}
		if err != nil {
			return
		}
	}
}

func debugFrame(direction string, line []byte) {
	const limit = 4000
	trimmed := strings.TrimRight(string(line), "\n")
	if len(trimmed) > limit {
		trimmed = trimmed[:limit] + "…"
	}
	fmt.Fprintf(os.Stderr, "acp-bridge %s %s\n", direction, trimmed)
}

func writeAll(dst io.Writer, p []byte) {
	for len(p) > 0 {
		n, err := dst.Write(p)
		p = p[n:]
		if err != nil || n == 0 {
			return
		}
	}
}

func (s *proxyState) interceptClient(line []byte) []byte {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return line
	}
	if msg.Method == "session/cancel" {
		s.noteSessionCancel(msg.Params)
		return line
	}
	if len(msg.ID) == 0 {
		return line
	}
	if msg.Method == "" {
		// A response to a bridge-initiated elicitation/create. It must not
		// reach the runtime: the id belongs to the bridge, not the vendor.
		var idText string
		if json.Unmarshal(msg.ID, &idText) != nil {
			idText = string(msg.ID)
		}
		if s.hasElicitation(idText) {
			var frame map[string]json.RawMessage
			if json.Unmarshal(line, &frame) == nil {
				s.handleElicitationAnswer(idText, frame)
			}
			return nil
		}
		return line
	}
	switch msg.Method {
	case "initialize":
		s.mu.Lock()
		s.initID = string(msg.ID)
		s.clientFormElicitation = recordClientCapabilities(msg.Params)
		s.mu.Unlock()
		return line
	case "session/list":
		var params struct {
			Cwd    string `json:"cwd"`
			Cursor string `json:"cursor"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		_, _ = s.out.Write(listAnswer(msg.ID, params.Cwd, params.Cursor))
		return nil
	case "session/new", "session/load", "session/resume":
		s.mu.Lock()
		s.pending[string(msg.ID)] = msg.Method
		s.pendingParams[string(msg.ID)] = msg.Params
		s.mu.Unlock()
		out := line
		if msg.Method == "session/new" {
			s.mu.Lock()
			resumeID := s.resumeID
			rewrite := resumeID != "" && !s.resumeDone
			if rewrite {
				s.resumeDone = true
			}
			s.mu.Unlock()
			if rewrite {
				if rewritten, err := rewriteNewAsLoad(out, resumeID); err == nil {
					out = rewritten
					var rewrittenMsg struct {
						Params json.RawMessage `json:"params"`
					}
					if json.Unmarshal(rewritten, &rewrittenMsg) == nil && len(rewrittenMsg.Params) > 0 {
						s.mu.Lock()
						s.pendingParams[string(msg.ID)] = rewrittenMsg.Params
						s.mu.Unlock()
					}
				}
			}
		}
		return s.injectSessionMeta(out)
	case "session/set_config_option":
		if answer := s.setConfigOption(msg.ID, msg.Params); answer != nil {
			_, _ = s.out.Write(answer)
		}
		return nil
	case "session/prompt":
		if !s.trackPrompt(msg.ID, msg.Params) {
			_, _ = s.out.Write(errorAnswer(msg.ID, -32600, "session is waiting for user input"))
			return nil
		}
		return s.injectBinding(line, msg.Params)
	case "_session/steering":
		return s.steeringRequest(msg.ID, msg.Params)
	}
	return line
}

// setConfigOption answers the ACP model picker locally: box-agent has no
// session/set_config_option, so the choice is stored and applied on prompts.
func (s *proxyState) setConfigOption(id json.RawMessage, rawParams json.RawMessage) []byte {
	if s.models == nil {
		return errorAnswer(id, -32601, "config options are unavailable")
	}
	var params struct {
		SessionID string          `json:"sessionId"`
		ConfigID  string          `json:"configId"`
		Value     json.RawMessage `json:"value"`
	}
	if json.Unmarshal(rawParams, &params) != nil || params.SessionID == "" {
		return errorAnswer(id, -32602, "invalid config option request")
	}
	value := configValueString(params.Value)
	if value == "" {
		return errorAnswer(id, -32602, "config option value must be a string")
	}
	switch params.ConfigID {
	case modelOptionID:
		if _, ok := s.models.selectModel(params.SessionID, value); !ok {
			return errorAnswer(id, -32602, "unknown model")
		}
	case permissionModeOptionID:
		if !s.models.selectPermissionMode(params.SessionID, value) {
			return errorAnswer(id, -32602, "unknown permission mode")
		}
		s.emitSessionResume(params.SessionID)
	case thoughtLevelOptionID:
		if !s.models.selectThoughtLevel(params.SessionID, value) {
			return errorAnswer(id, -32602, "unknown thought level")
		}
		s.emitSessionResume(params.SessionID)
	default:
		return errorAnswer(id, -32602, "unknown config option")
	}
	body, err := json.Marshal(map[string]any{"configOptions": s.models.configOptions(params.SessionID)})
	if err != nil {
		return errorAnswer(id, -32603, "config option update failed")
	}
	return jsonAnswer(id, body)
}

// emitSessionResume applies a permission/thinking change to an existing ACP
// session. Box-Agent reads these values at session creation, so the only
// in-place mechanism is session/resume with updated metadata. SESSION_BUSY
// from a busy turn is non-fatal: the choice is persisted and injected on the
// next session/new or session/load.
func (s *proxyState) emitSessionResume(sessionID string) {
	if s.models == nil {
		return
	}
	requestID := s.nextRequestID()
	s.mu.Lock()
	s.syntheticIDs[requestID] = true
	ctx := s.sessionCtx[sessionID]
	s.mu.Unlock()
	meta := map[string]any{"permission_mode": s.models.permissionMode(sessionID)}
	if binding := s.models.binding(sessionID); binding != nil {
		meta["llm_binding"] = binding
	}
	for key, value := range s.models.thoughtMeta(sessionID) {
		meta[key] = value
	}
	params := map[string]any{
		"sessionId": sessionID,
		"_meta":     meta,
	}
	if ctx.Cwd != "" {
		params["cwd"] = ctx.Cwd
	}
	if len(ctx.MCPServers) > 0 && string(ctx.MCPServers) != "null" {
		params["mcpServers"] = ctx.MCPServers
	}
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      requestID,
		"method":  "session/resume",
		"params":  params,
	})
	if err != nil {
		return
	}
	if os.Getenv("ACP_BRIDGE_DEBUG") != "" {
		debugFrame("synthetic->", frame)
	}
	select {
	case s.toVendor <- append(frame, '\n'):
	default:
	}
}

// configValueString accepts both ACP's plain select value and an object form.
func configValueString(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return strings.TrimSpace(value)
	}
	var object struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	if json.Unmarshal(raw, &object) == nil {
		return strings.TrimSpace(firstNonEmpty(object.ID, object.Value))
	}
	return ""
}

// injectBinding adds the desktop client's per-prompt llm_binding to a prompt
// when the session selected a model. The runtime ignores unknown metadata.
func (s *proxyState) injectBinding(line []byte, rawParams json.RawMessage) []byte {
	if s.models == nil {
		return line
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(rawParams, &params) != nil {
		return line
	}
	var sessionID string
	if json.Unmarshal(params["sessionId"], &sessionID) != nil || sessionID == "" {
		return line
	}
	binding := s.models.binding(sessionID)
	if binding == nil {
		return line
	}
	meta := map[string]json.RawMessage{}
	if raw, ok := params["_meta"]; ok && len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &meta) != nil {
			return line
		}
	}
	if _, exists := meta["llm_binding"]; exists {
		return line
	}
	encoded, err := json.Marshal(binding)
	if err != nil {
		return line
	}
	meta["llm_binding"] = encoded
	encodedMeta, err := json.Marshal(meta)
	if err != nil {
		return line
	}
	params["_meta"] = encodedMeta
	encodedParams, err := json.Marshal(params)
	if err != nil {
		return line
	}
	var message map[string]json.RawMessage
	if json.Unmarshal(line, &message) != nil {
		return line
	}
	message["params"] = encodedParams
	out, err := json.Marshal(message)
	if err != nil {
		return line
	}
	return append(out, '\n')
}

// injectSessionMeta adds _meta.permission_mode and the session's thinking
// choice to every call where Box-Agent reads them.
func (s *proxyState) injectSessionMeta(line []byte) []byte {
	if s.models == nil {
		return line
	}
	// The thinking capability comes from the catalog; make sure a cached or
	// fetched catalog (and its generated model profile) is available.
	s.models.models()
	var message map[string]json.RawMessage
	if json.Unmarshal(line, &message) != nil {
		return line
	}
	var params map[string]json.RawMessage
	if raw, ok := message["params"]; ok && len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &params) != nil {
			return line
		}
	}
	sessionID := ""
	if raw, ok := params["sessionId"]; ok {
		_ = json.Unmarshal(raw, &sessionID)
	}
	meta := map[string]json.RawMessage{}
	if raw, ok := params["_meta"]; ok && len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &meta) != nil {
			return line
		}
	}
	encoded, err := json.Marshal(s.models.permissionMode(sessionID))
	if err != nil {
		return line
	}
	meta["permission_mode"] = encoded
	if _, exists := meta["raccoon_thinking_level"]; !exists {
		if _, exists := meta["reasoning_effort"]; !exists {
			for key, value := range s.models.thoughtMeta(sessionID) {
				encodedValue, err := json.Marshal(value)
				if err != nil {
					continue
				}
				meta[key] = encodedValue
			}
		}
	}
	if _, exists := meta["llm_binding"]; !exists {
		if binding := s.models.binding(sessionID); binding != nil {
			if encodedBinding, err := json.Marshal(binding); err == nil {
				meta["llm_binding"] = encodedBinding
			}
		}
	}
	encodedMeta, err := json.Marshal(meta)
	if err != nil {
		return line
	}
	params["_meta"] = encodedMeta
	encodedParams, err := json.Marshal(params)
	if err != nil {
		return line
	}
	message["params"] = encodedParams
	out, err := json.Marshal(message)
	if err != nil {
		return line
	}
	return append(out, '\n')
}

func rewriteNewAsLoad(line []byte, sessionID string) ([]byte, error) {
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil, err
	}
	if _, ok := msg["id"]; !ok {
		return nil, errors.New("session/new has no id")
	}
	params := map[string]json.RawMessage{}
	if raw, ok := msg["params"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(sessionID)
	if err != nil {
		return nil, err
	}
	params["sessionId"] = encoded
	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	msg["method"] = json.RawMessage(`"session/load"`)
	msg["params"] = rawParams
	out, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func (s *proxyState) rewriteServer(line []byte) []byte {
	var msg map[string]json.RawMessage
	if json.Unmarshal(line, &msg) != nil {
		return line
	}
	if method, ok := msg["method"]; ok && string(method) == `"session/update"` {
		if dropInternalToolUpdate(msg["params"]) {
			return nil
		}
		if pause := extractPause(msg["params"], ""); pause != nil {
			// Keep the tool card: its text is the readable fallback. The
			// form opens when the runtime turn ends (holdOrReleasePrompt).
			s.capturePause(pause)
		}
	}
	id, ok := msg["id"]
	if !ok {
		return line
	}
	var idText string
	if json.Unmarshal(id, &idText) != nil {
		idText = string(id)
	}

	if clientID, found := s.takeSteer(idText); found {
		return steeringAnswer(clientID, msg["result"], msg["error"])
	}

	s.mu.Lock()
	if s.initID != "" && string(id) == s.initID {
		_, hasResult := msg["result"]
		_, hasError := msg["error"]
		if !hasResult && !hasError {
			s.mu.Unlock()
			return line
		}
		s.initID = ""
		s.mu.Unlock()
		if !hasResult {
			return line
		}
		patched, err := patchInitializeResult(msg["result"])
		if err != nil {
			return line
		}
		msg["result"] = patched
		out, err := json.Marshal(msg)
		if err != nil {
			return line
		}
		return append(out, '\n')
	}
	method := s.pending[string(id)]
	if method != "" {
		delete(s.pending, string(id))
	}
	if s.syntheticIDs[idText] {
		delete(s.syntheticIDs, idText)
		sessionID, isResume := s.resumePrompts[idText]
		delete(s.resumePrompts, idText)
		var pause *pauseRequest
		if isResume {
			pause = s.pendingPauses[sessionID]
			delete(s.pendingPauses, sessionID)
		}
		s.mu.Unlock()
		if isResume {
			s.finishResumePrompt(sessionID, msg, pause)
		}
		if os.Getenv("ACP_BRIDGE_DEBUG") != "" {
			debugFrame("synthetic<-", line)
		}
		return nil
	}
	// A client session/prompt response may need to be held while a form
	// elicitation resolves the runtime's structured pause.
	var isPromptResponse, held bool
	for _, prompt := range s.prompts {
		if string(prompt.clientID) == string(id) {
			isPromptResponse = true
			held = prompt.held
			break
		}
	}
	s.mu.Unlock()
	if isPromptResponse {
		if held {
			// The elicitation flow owns this prompt now; the final answer
			// comes from releasePrompt after the user responds.
			return nil
		}
		if _, hasResult := msg["result"]; hasResult {
			return s.holdOrReleasePrompt(id, msg)
		}
		s.mu.Lock()
		for sid, prompt := range s.prompts {
			if string(prompt.clientID) == string(id) {
				delete(s.prompts, sid)
				delete(s.pendingPauses, sid)
			}
		}
		s.mu.Unlock()
		return line
	}
	s.mu.Lock()
	rawParams := s.pendingParams[string(id)]
	delete(s.pendingParams, string(id))
	s.mu.Unlock()

	if method == "" || s.models == nil {
		return line
	}
	result, ok := msg["result"]
	if !ok {
		return line
	}
	var res map[string]json.RawMessage
	if json.Unmarshal(result, &res) != nil {
		return line
	}
	var sessionID string
	_ = json.Unmarshal(res["sessionId"], &sessionID)
	var ctx sessionContext
	if len(rawParams) > 0 {
		var params map[string]json.RawMessage
		if json.Unmarshal(rawParams, &params) == nil {
			_ = json.Unmarshal(params["cwd"], &ctx.Cwd)
			ctx.MCPServers = params["mcpServers"]
			if sessionID == "" {
				_ = json.Unmarshal(params["sessionId"], &sessionID)
			}
		}
	}
	if sessionID == "" {
		return line
	}
	// session/load may answer without a sessionId; ACP clients (Martty and
	// WebMux) need it to keep the same identity across a switch.
	if _, ok := res["sessionId"]; !ok {
		encodedID, err := json.Marshal(sessionID)
		if err != nil {
			return line
		}
		res["sessionId"] = encodedID
	}
	s.mu.Lock()
	s.sessionCtx[sessionID] = ctx
	s.mu.Unlock()
	options, err := json.Marshal(s.models.configOptions(sessionID))
	if err != nil {
		return line
	}
	res["configOptions"] = options
	encoded, err := json.Marshal(res)
	if err != nil {
		return line
	}
	msg["result"] = encoded
	out, err := json.Marshal(msg)
	if err != nil {
		return line
	}
	return append(out, '\n')
}

// dropInternalToolUpdate filters box-agent's internal progress markers. They
// arrive as tool_call/tool_call_update with a synthetic toolCallId but no
// title, status or content, so ACP clients (WebMux) render them as tool cards
// that stay pending forever.
func dropInternalToolUpdate(rawParams json.RawMessage) bool {
	var params struct {
		Update struct {
			SessionUpdate string            `json:"sessionUpdate"`
			ToolCallID    string            `json:"toolCallId"`
			Title         *string           `json:"title"`
			Status        *string           `json:"status"`
			Content       []json.RawMessage `json:"content"`
			RawOutput     struct {
				Type string `json:"type"`
			} `json:"rawOutput"`
		} `json:"update"`
	}
	if json.Unmarshal(rawParams, &params) != nil {
		return false
	}
	update := params.Update
	if update.SessionUpdate != "tool_call" && update.SessionUpdate != "tool_call_update" {
		return false
	}
	if update.Title != nil && strings.TrimSpace(*update.Title) != "" {
		return false
	}
	if update.Status != nil || len(update.Content) > 0 {
		return false
	}
	switch update.RawOutput.Type {
	case "llm_output", "turn_usage", "agent_activity_v1":
		return true
	}
	for _, prefix := range []string{"llm-output-", "turn-usage-", "agent-activity-"} {
		if strings.HasPrefix(update.ToolCallID, prefix) {
			return true
		}
	}
	return false
}

func addListCapability(result json.RawMessage) (json.RawMessage, error) {
	var res map[string]json.RawMessage
	if err := json.Unmarshal(result, &res); err != nil {
		return nil, err
	}
	if res == nil {
		return nil, errors.New("initialize result is null")
	}
	caps := map[string]json.RawMessage{}
	if rawCaps, ok := res["agentCapabilities"]; ok && len(rawCaps) > 0 && string(rawCaps) != "null" {
		if err := json.Unmarshal(rawCaps, &caps); err != nil {
			return nil, err
		}
	}
	sessions := map[string]json.RawMessage{}
	if raw, ok := caps["sessionCapabilities"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &sessions); err != nil {
			return nil, err
		}
	}
	if _, ok := sessions["list"]; !ok {
		sessions["list"] = json.RawMessage(`{}`)
	}
	encoded, err := json.Marshal(sessions)
	if err != nil {
		return nil, err
	}
	caps["sessionCapabilities"] = encoded
	encoded, err = json.Marshal(caps)
	if err != nil {
		return nil, err
	}
	res["agentCapabilities"] = encoded
	return json.Marshal(res)
}

type sessionCursor struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	UpdatedAt string `json:"updatedAt"`
}

func listAnswer(id json.RawMessage, cwd, cursor string) []byte {
	sessions := listSessions(cwd)
	if sessions == nil {
		sessions = []sessionInfo{}
	}
	page, nextCursor, err := paginateSessions(sessions, cursor)
	if err != nil {
		return errorAnswer(id, -32602, "invalid session/list cursor")
	}
	resp := map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`),
		"id":      id,
	}
	body, err := json.Marshal(listResponse{Sessions: page, NextCursor: nextCursor})
	if err != nil {
		return errorAnswer(id, -32603, "session/list failed")
	}
	resp["result"] = body
	out, err := json.Marshal(resp)
	if err != nil {
		return errorAnswer(id, -32603, "session/list failed")
	}
	return append(out, '\n')
}

func errorAnswer(id json.RawMessage, code int, message string) []byte {
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{JSONRPC: "2.0", ID: id}
	resp.Error.Code = code
	resp.Error.Message = message
	out, err := json.Marshal(resp)
	if err != nil {
		return []byte("{\"jsonrpc\":\"2.0\",\"id\":null,\"error\":{\"code\":-32603,\"message\":\"session/list failed\"}}\n")
	}
	return append(out, '\n')
}

func jsonAnswer(id json.RawMessage, result json.RawMessage) []byte {
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{JSONRPC: "2.0", ID: id, Result: result}
	out, err := json.Marshal(resp)
	if err != nil {
		return errorAnswer(id, -32603, "response encoding failed")
	}
	return append(out, '\n')
}

func paginateSessions(sessions []sessionInfo, cursor string) ([]sessionInfo, string, error) {
	start := 0
	if cursor != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			return nil, "", err
		}
		var marker sessionCursor
		if err := json.Unmarshal(decoded, &marker); err != nil {
			return nil, "", err
		}
		if marker.SessionID == "" || marker.Cwd == "" || marker.UpdatedAt == "" {
			return nil, "", errors.New("incomplete cursor")
		}
		found := false
		for i, session := range sessions {
			if session.SessionID == marker.SessionID && session.Cwd == marker.Cwd && session.UpdatedAt == marker.UpdatedAt {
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
	encoded, err := json.Marshal(sessionCursor{
		SessionID: last.SessionID,
		Cwd:       last.Cwd,
		UpdatedAt: last.UpdatedAt,
	})
	if err != nil {
		return nil, "", err
	}
	return page, base64.RawURLEncoding.EncodeToString(encoded), nil
}
