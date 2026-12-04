package main

import (
	"encoding/json"
	"os"
	"strings"
	"time"
)

// Structured pause requests (request_user_decision / request_user_input) are a
// Box-Agent private extension carried in tool_call_update.rawOutput. Standard
// ACP clients never see them as anything but tool text. When the client
// advertises form elicitation, the bridge translates the pause into a standard
// elicitation/create form inside the same client turn, then synthesizes the
// follow-up session/prompt (with _meta.userDecision for decisions) so the
// runtime resumes the same task. Clients without the capability keep the
// original text fallback.

const (
	decisionField = "decision"
	freeformField = "custom_response"
	inputField    = "response"
	// A form left unanswered must not pin the client turn forever. The
	// timeout only closes the elicitation; the task stays paused and the
	// user can still answer in the next ordinary prompt.
	elicitationTimeout = 10 * time.Minute
)

type decisionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type decisionPayload struct {
	Type            string           `json:"type"`
	RequestID       string           `json:"requestId"`
	Question        string           `json:"question"`
	DecisionKind    string           `json:"decisionKind"`
	Options         []decisionOption `json:"options"`
	AllowFreeform   bool             `json:"allowFreeform"`
	Reason          string           `json:"reason"`
	DefaultOptionID string           `json:"defaultOptionId"`
	Status          string           `json:"status"`
}

type inputPayload struct {
	Type          string   `json:"type"`
	Question      string   `json:"question"`
	MissingFields []string `json:"missingFields"`
	Reason        string   `json:"reason"`
	Status        string   `json:"status"`
}

// pauseRequest is the normalized form of either private payload.
type pauseRequest struct {
	kind       string // "decision" or "input"
	decision   decisionPayload
	input      inputPayload
	sessionID  string
	toolCallID string
}

// activePrompt tracks the client's in-flight session/prompt per session so a
// pause can be resolved inside the same turn. held marks a runtime response
// already swallowed while the elicitation form is open.
type activePrompt struct {
	clientID  json.RawMessage
	sessionID string
	cancelled bool
	held      bool
}

// elicitationWait tracks one bridge-initiated elicitation/create.
type elicitationWait struct {
	pause     pauseRequest
	startedAt time.Time
	timer     *time.Timer
}

// extractPause recognizes a structured pause payload in a session/update.
// It returns nil for every other frame, including the tools' initial
// tool_call (no rawOutput yet) and already-resolved requests.
func extractPause(rawParams json.RawMessage, sessionID string) *pauseRequest {
	var params struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			ToolCallID    string          `json:"toolCallId"`
			RawOutput     json.RawMessage `json:"rawOutput"`
		} `json:"update"`
	}
	if json.Unmarshal(rawParams, &params) != nil {
		return nil
	}
	if params.Update.SessionUpdate != "tool_call_update" || len(params.Update.RawOutput) == 0 {
		return nil
	}
	var probe struct {
		Type   string `json:"type"`
		Status string `json:"status"`
	}
	if json.Unmarshal(params.Update.RawOutput, &probe) != nil || probe.Status != "waiting" {
		return nil
	}
	sid := firstNonEmpty(params.SessionID, sessionID)
	if sid == "" {
		return nil
	}
	switch probe.Type {
	case "user_decision_request":
		var payload decisionPayload
		if json.Unmarshal(params.Update.RawOutput, &payload) != nil {
			return nil
		}
		if payload.RequestID == "" || payload.Question == "" || payload.DecisionKind == "" ||
			len(payload.Options) < 2 || len(payload.Options) > 6 {
			return nil
		}
		for _, option := range payload.Options {
			if option.ID == "" || option.Label == "" {
				return nil
			}
		}
		return &pauseRequest{kind: "decision", decision: payload, sessionID: sid, toolCallID: params.Update.ToolCallID}
	case "user_input_request":
		var payload inputPayload
		if json.Unmarshal(params.Update.RawOutput, &payload) != nil {
			return nil
		}
		if payload.Question == "" || len(payload.MissingFields) == 0 {
			return nil
		}
		return &pauseRequest{kind: "input", input: payload, sessionID: sid, toolCallID: params.Update.ToolCallID}
	}
	return nil
}

// elicitationParams builds the standard form-mode elicitation/create params.
// Decision options become a titled oneOf enum; freeform and missing-input
// answers are optional string fields. Field names are fixed so the answer
// mapping stays deterministic.
func elicitationParams(p pauseRequest) map[string]any {
	properties := map[string]any{}
	required := []string{}
	message := ""
	switch p.kind {
	case "decision":
		d := p.decision
		message = d.Question
		if d.Reason != "" {
			message += "\n\n" + d.Reason
		}
		oneOf := make([]map[string]any, 0, len(d.Options))
		for _, option := range d.Options {
			entry := map[string]any{"const": option.ID, "title": option.Label}
			if option.Description != "" {
				entry["description"] = option.Description
			}
			oneOf = append(oneOf, entry)
		}
		field := map[string]any{
			"type":  "string",
			"title": "选择",
			"oneOf": oneOf,
		}
		if d.DefaultOptionID != "" {
			field["default"] = d.DefaultOptionID
		}
		properties[decisionField] = field
		if d.AllowFreeform {
			properties[freeformField] = map[string]any{
				"type":      "string",
				"title":     "自定义回复（可选，填写后优先于上方选择）",
				"maxLength": 2000,
			}
		}
	case "input":
		message = p.input.Question
		if len(p.input.MissingFields) > 0 {
			message += "\n\n需要提供：" + strings.Join(p.input.MissingFields, "、")
		}
		if p.input.Reason != "" {
			message += "\n\n" + p.input.Reason
		}
		properties[inputField] = map[string]any{
			"type":      "string",
			"title":     "回复",
			"maxLength": 4000,
		}
		required = append(required, inputField)
	}
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	params := map[string]any{
		"mode":            "form",
		"sessionId":       p.sessionID,
		"message":         message,
		"requestedSchema": schema,
	}
	if p.toolCallID != "" {
		params["toolCallId"] = p.toolCallID
	}
	return params
}

// hasElicitation reports whether id belongs to a pending elicitation.
func (s *proxyState) hasElicitation(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.elicitations[id]
	return ok
}

// startElicitation sends elicitation/create to the client and arms the
// unanswered-form timeout. The caller holds no lock; state is guarded inside.
func (s *proxyState) startElicitation(p pauseRequest) {
	requestID := s.nextRequestID()
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      requestID,
		"method":  "elicitation/create",
		"params":  elicitationParams(p),
	})
	if err != nil {
		return
	}
	wait := &elicitationWait{pause: p, startedAt: time.Now()}
	s.mu.Lock()
	if prompt := s.prompts[p.sessionID]; prompt != nil && prompt.cancelled {
		// The user interrupted between the runtime's pause and the form
		// write; answer the held prompt instead of opening a dead form.
		s.mu.Unlock()
		s.releasePrompt(p.sessionID, "cancelled", "cancelled", true)
		return
	}
	s.elicitations[requestID] = wait
	s.mu.Unlock()
	wait.timer = time.AfterFunc(elicitationTimeout, func() { s.expireElicitation(requestID) })
	if os.Getenv("ACP_BRIDGE_DEBUG") != "" {
		debugFrame("elicit->", frame)
	}
	_, _ = s.out.Write(append(frame, '\n'))
}

// expireElicitation withdraws an unanswered form with $/cancel_request and
// releases the held client prompt as an ordinary waiting-for-user end.
func (s *proxyState) expireElicitation(requestID string) {
	s.mu.Lock()
	wait, ok := s.elicitations[requestID]
	if ok {
		delete(s.elicitations, requestID)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	note, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "$/cancel_request",
		"params":  map[string]any{"requestId": requestID},
	})
	_, _ = s.out.Write(append(note, '\n'))
	s.releasePrompt(wait.pause.sessionID, "end_turn", "waiting_for_user", true)
}

// handleElicitationAnswer maps the client's form answer to the runtime's
// resume contract and synthesizes the follow-up prompt.
func (s *proxyState) handleElicitationAnswer(requestID string, msg map[string]json.RawMessage) {
	s.mu.Lock()
	wait, ok := s.elicitations[requestID]
	if ok {
		delete(s.elicitations, requestID)
	}
	var cancelled bool
	if ok {
		if prompt := s.prompts[wait.pause.sessionID]; prompt != nil {
			cancelled = prompt.cancelled
		}
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	if wait.timer != nil {
		wait.timer.Stop()
	}
	if cancelled {
		// The user interrupted while the form was open; noteSessionCancel
		// released the hold, so the runtime's cancelled response is
		// forwarded by the ordinary response path.
		return
	}
	if _, failed := msg["error"]; failed {
		s.releasePrompt(wait.pause.sessionID, "end_turn", "waiting_for_user", true)
		return
	}
	var result struct {
		Action  string                     `json:"action"`
		Content map[string]json.RawMessage `json:"content"`
	}
	if json.Unmarshal(msg["result"], &result) != nil {
		s.releasePrompt(wait.pause.sessionID, "end_turn", "waiting_for_user", true)
		return
	}
	if result.Action != "accept" {
		// decline / cancel: leave the task paused; the user may answer later.
		s.releasePrompt(wait.pause.sessionID, "end_turn", "waiting_for_user", true)
		return
	}
	text, meta := s.resumeFromContent(wait.pause, result.Content)
	if text == "" && meta == nil {
		s.releasePrompt(wait.pause.sessionID, "end_turn", "waiting_for_user", true)
		return
	}
	s.sendResumePrompt(wait.pause.sessionID, text, meta)
}

// resumeFromContent converts form content into the follow-up prompt text and
// metadata. A decision with a selected option uses _meta.userDecision (the
// runtime's private resume contract); freeform and missing-input answers are
// ordinary user text.
func (s *proxyState) resumeFromContent(p pauseRequest, content map[string]json.RawMessage) (string, map[string]any) {
	stringField := func(name string) string {
		var value string
		if raw, ok := content[name]; ok {
			_ = json.Unmarshal(raw, &value)
		}
		return strings.TrimSpace(value)
	}
	switch p.kind {
	case "decision":
		if custom := stringField(freeformField); custom != "" {
			return custom, nil
		}
		selected := stringField(decisionField)
		if selected == "" {
			return "", nil
		}
		label := selected
		for _, option := range p.decision.Options {
			if option.ID == selected {
				label = option.Label
				break
			}
		}
		meta := map[string]any{
			"userDecision": map[string]any{
				"request_id":            p.decision.RequestID,
				"decision_kind":         p.decision.DecisionKind,
				"selected_option_id":    selected,
				"selected_option_label": label,
				"trigger":               "user",
			},
		}
		return "已选择：" + label, meta
	case "input":
		if answer := stringField(inputField); answer != "" {
			return answer, nil
		}
	}
	return "", nil
}

// sendResumePrompt synthesizes the continuation session/prompt toward the
// runtime. Its response is swallowed; the held client prompt is released only
// when the runtime turn actually ends.
func (s *proxyState) sendResumePrompt(sessionID, text string, extraMeta map[string]any) {
	requestID := s.nextRequestID()
	meta := map[string]any{}
	for key, value := range extraMeta {
		meta[key] = value
	}
	if s.models != nil {
		if binding := s.models.binding(sessionID); binding != nil {
			meta["llm_binding"] = binding
		}
		for key, value := range s.models.thoughtMeta(sessionID) {
			meta[key] = value
		}
		meta["permission_mode"] = s.models.permissionMode(sessionID)
	}
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      requestID,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": sessionID,
			"prompt":    []map[string]any{{"type": "text", "text": text}},
			"_meta":     meta,
		},
	})
	if err != nil {
		s.releasePrompt(sessionID, "end_turn", "waiting_for_user", true)
		return
	}
	s.mu.Lock()
	s.syntheticIDs[requestID] = true
	s.resumePrompts[requestID] = sessionID
	if prompt := s.prompts[sessionID]; prompt != nil {
		prompt.held = false
	}
	s.mu.Unlock()
	if os.Getenv("ACP_BRIDGE_DEBUG") != "" {
		debugFrame("resume->", frame)
	}
	select {
	case s.toVendor <- append(frame, '\n'):
	default:
		s.mu.Lock()
		delete(s.syntheticIDs, requestID)
		delete(s.resumePrompts, requestID)
		s.mu.Unlock()
		s.releasePrompt(sessionID, "end_turn", "waiting_for_user", true)
	}
}

// finishResumePrompt closes the client's original session/prompt when the
// resumed runtime turn ends. A resumed turn that pauses again keeps the
// client request open and opens another form.
func (s *proxyState) finishResumePrompt(sessionID string, msg map[string]json.RawMessage, pause *pauseRequest) {
	var result struct {
		StopReason string `json:"stopReason"`
		Meta       struct {
			RunStatus string `json:"runStatus"`
		} `json:"_meta"`
	}
	_, failed := msg["error"]
	if !failed {
		_ = json.Unmarshal(msg["result"], &result)
	}
	stopReason := firstNonEmpty(result.StopReason, "end_turn")
	runStatus := firstNonEmpty(result.Meta.RunStatus, "completed")
	if failed {
		runStatus = "error"
	}
	s.mu.Lock()
	prompt := s.prompts[sessionID]
	cancelled := prompt != nil && prompt.cancelled
	s.mu.Unlock()
	if pause != nil && !cancelled && runStatus == "waiting_for_user" {
		s.startElicitation(*pause)
		return
	}
	if cancelled && runStatus == "waiting_for_user" {
		runStatus = "cancelled"
	}
	s.releasePrompt(sessionID, stopReason, runStatus, !failed)
}

// releasePrompt answers the client's held session/prompt. runStatus mirrors
// the runtime's private metadata so capable clients can distinguish a pause
// from a completed turn; standard stopReason stays protocol-valid.
func (s *proxyState) releasePrompt(sessionID, stopReason, runStatus string, ok bool) {
	s.mu.Lock()
	prompt := s.prompts[sessionID]
	if prompt != nil {
		delete(s.prompts, sessionID)
	}
	s.mu.Unlock()
	if prompt == nil || len(prompt.clientID) == 0 {
		return
	}
	result := map[string]any{
		"stopReason": stopReason,
		"_meta": map[string]any{
			"runStatus":      runStatus,
			"lastStopReason": runStatus,
			"completed":      runStatus == "completed",
			"ok":             ok,
		},
	}
	body, err := json.Marshal(result)
	if err != nil {
		return
	}
	_, _ = s.out.Write(jsonAnswer(prompt.clientID, body))
}

// trackPrompt registers the client's session/prompt so a structured pause can
// be resolved within the same turn. A second prompt for a session that already
// has one in flight (running or waiting on a form) is rejected as busy instead
// of overwriting the request the eventual answer belongs to.
func (s *proxyState) trackPrompt(id json.RawMessage, rawParams json.RawMessage) bool {
	var params struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(rawParams, &params) != nil || params.SessionID == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prompts[params.SessionID] != nil {
		return false
	}
	s.prompts[params.SessionID] = &activePrompt{clientID: id, sessionID: params.SessionID}
	return true
}

// capturePause records a structured pause for the session. Without form
// elicitation support, or with no active client prompt, the update keeps its
// original text fallback behaviour and nothing is stored.
func (s *proxyState) capturePause(p *pauseRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.clientFormElicitation || s.prompts[p.sessionID] == nil {
		return
	}
	s.pendingPauses[p.sessionID] = p
}

// holdOrReleasePrompt intercepts the runtime's session/prompt response. When a
// pause was captured for the session, the response is swallowed and an
// elicitation starts; the client's original request stays pending until the
// user answers (or the form times out).
func (s *proxyState) holdOrReleasePrompt(id json.RawMessage, msg map[string]json.RawMessage) []byte {
	var result struct {
		StopReason string `json:"stopReason"`
		Meta       struct {
			RunStatus string `json:"runStatus"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(msg["result"], &result)
	s.mu.Lock()
	var sessionID string
	for sid, prompt := range s.prompts {
		if string(prompt.clientID) == string(id) {
			sessionID = sid
			break
		}
	}
	if sessionID == "" {
		s.mu.Unlock()
		return nil
	}
	pause := s.pendingPauses[sessionID]
	if pause != nil {
		delete(s.pendingPauses, sessionID)
	}
	prompt := s.prompts[sessionID]
	cancelled := prompt != nil && prompt.cancelled
	if pause != nil && !cancelled && prompt != nil && result.Meta.RunStatus == "waiting_for_user" {
		prompt.held = true
	}
	s.mu.Unlock()
	if pause == nil || cancelled || result.Meta.RunStatus != "waiting_for_user" {
		// Ordinary end (or the user cancelled): forward the real response.
		s.mu.Lock()
		delete(s.prompts, sessionID)
		delete(s.pendingPauses, sessionID)
		s.mu.Unlock()
		out, err := json.Marshal(msg)
		if err != nil {
			return nil
		}
		return append(out, '\n')
	}
	s.startElicitation(*pause)
	return nil
}

// noteSessionCancel marks the active prompt cancelled and withdraws any
// unanswered elicitation for that session, so a user interrupt is never
// blocked behind a form.
func (s *proxyState) noteSessionCancel(rawParams json.RawMessage) {
	var params struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(rawParams, &params) != nil || params.SessionID == "" {
		return
	}
	s.mu.Lock()
	var held bool
	if prompt := s.prompts[params.SessionID]; prompt != nil {
		prompt.cancelled = true
		held = prompt.held
		prompt.held = false
	}
	delete(s.pendingPauses, params.SessionID)
	var expired []string
	for id, wait := range s.elicitations {
		if wait.pause.sessionID == params.SessionID {
			expired = append(expired, id)
		}
	}
	for _, id := range expired {
		if wait := s.elicitations[id]; wait != nil && wait.timer != nil {
			wait.timer.Stop()
		}
		delete(s.elicitations, id)
	}
	s.mu.Unlock()
	for _, id := range expired {
		note, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "$/cancel_request",
			"params":  map[string]any{"requestId": id},
		})
		_, _ = s.out.Write(append(note, '\n'))
	}
	if held {
		// The runtime already answered this prompt (that is why a form was
		// open); no later response can arrive, so answer it now.
		s.releasePrompt(params.SessionID, "cancelled", "cancelled", true)
	}
}

// recordClientCapabilities remembers whether the client advertised form
// elicitation during initialize.
func recordClientCapabilities(rawParams json.RawMessage) bool {
	var params struct {
		ClientCapabilities struct {
			Elicitation *struct {
				Form json.RawMessage `json:"form"`
			} `json:"elicitation"`
		} `json:"clientCapabilities"`
	}
	if json.Unmarshal(rawParams, &params) != nil {
		return false
	}
	e := params.ClientCapabilities.Elicitation
	return e != nil && len(e.Form) > 0 && string(e.Form) != "null"
}
