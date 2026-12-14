package main

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// enginePart mirrors the engine's MessageV2.Part discriminated union; only the
// fields the bridge forwards to ACP are declared.
type enginePart struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionID"`
	MessageID string `json:"messageID"`
	Type      string `json:"type"`
	Text      string `json:"text"`
	CallID    string `json:"callID"`
	Tool      string `json:"tool"`
	State     struct {
		Status   string          `json:"status"`
		Input    map[string]any  `json:"input"`
		Output   json.RawMessage `json:"output"`
		Title    string          `json:"title"`
		Error    string          `json:"error"`
		Metadata map[string]any  `json:"metadata"`
	} `json:"state"`
	Synthetic bool `json:"synthetic"`
	Ignored   bool `json:"ignored"`
}

type messageErrorInfo struct {
	Name string `json:"name"`
	Data struct {
		Message string `json:"message"`
	} `json:"data"`
}

type permissionRequest struct {
	ID         string         `json:"id"`
	SessionID  string         `json:"sessionID"`
	Permission string         `json:"permission"`
	Patterns   []string       `json:"patterns"`
	Metadata   map[string]any `json:"metadata"`
	Always     []string       `json:"always"`
	Tool       *struct {
		MessageID string `json:"messageID"`
		CallID    string `json:"callID"`
	} `json:"tool"`
}

type questionItem struct {
	Question string `json:"question"`
	Header   string `json:"header"`
	Options  []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
	Multiple bool `json:"multiple"`
	Custom   bool `json:"custom"`
}

type questionRequest struct {
	ID        string         `json:"id"`
	SessionID string         `json:"sessionID"`
	Questions []questionItem `json:"questions"`
}

// sessionState holds per-session translation state: which engine messages are
// assistant turns, how much of each text part has already been sent, tool call
// cards, and whether a prompt turn is currently in flight.
type sessionState struct {
	id  string
	cwd string

	mu             sync.Mutex
	cancelled      bool
	done           chan struct{}
	turnOpen       bool
	eventSeen      bool
	roles          map[string]string
	turnMessages   map[string]bool
	textSent       map[string]int
	thoughtSent    map[string]int
	toolState      map[string]map[string]any
	toolOrder      []string
	lastTool       string
	lastCallID     string
	httpFailure    string
	turnErrMessage string
	turnErrName    string
}

func newSessionState(id, cwd string) *sessionState {
	return &sessionState{
		id:           id,
		cwd:          cwd,
		done:         make(chan struct{}),
		roles:        map[string]string{},
		turnMessages: map[string]bool{},
		textSent:     map[string]int{},
		thoughtSent:  map[string]int{},
		toolState:    map[string]map[string]any{},
	}
}

func (s *sessionState) beginTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnOpen {
		return
	}
	s.turnOpen = true
	s.cancelled = false
	s.eventSeen = false
	s.done = make(chan struct{})
	s.turnMessages = map[string]bool{}
	s.textSent = map[string]int{}
	s.thoughtSent = map[string]int{}
	s.toolState = map[string]map[string]any{}
	s.toolOrder = nil
	s.httpFailure = ""
	s.turnErrMessage = ""
	s.turnErrName = ""
}

func (s *sessionState) endTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.turnOpen {
		return
	}
	s.turnOpen = false
	close(s.done)
}

func (s *sessionState) markCancelled() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnOpen {
		s.cancelled = true
	}
}

// markSawEvent records that any engine event for this session arrived while the
// turn is open. The prompt handler uses it to tell an errored prompt_async POST
// that never started a turn apart from one whose turn is still running.
func (s *sessionState) markSawEvent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnOpen {
		s.eventSeen = true
	}
}

func (s *sessionState) sawEvent() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.eventSeen
}

// waitDone blocks until the turn ends or the timeout elapses, reporting whether
// the turn finished. It snapshots the channel under the lock so the read does
// not race with beginTurn replacing it.
func (s *sessionState) waitDone(d time.Duration) bool {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (s *sessionState) setHTTPFailure(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnOpen {
		s.httpFailure = msg
	}
}

func (s *sessionState) recordMessage(id, role string, errInfo *messageErrorInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.roles[id] = role
	if role == "assistant" && s.turnOpen {
		s.turnMessages[id] = true
		if errInfo != nil {
			s.turnErrName = errInfo.Name
			s.turnErrMessage = errInfo.Data.Message
		}
	}
}

// stopReason maps the finished turn onto ACP's vocabulary. Engine errors were
// already streamed as message text; only the stopReason differs. A provider,
// model or engine failure is not a user refusal: ending with end_turn keeps
// WebMux's queue running, and hiddenFailure() surfaces the text first.
func (s *sessionState) stopReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.cancelled:
		return "cancelled"
	case s.turnErrName == "MessageOutputLengthError":
		return "max_tokens"
	case s.turnErrName != "":
		return "end_turn"
	default:
		return "end_turn"
	}
}

// hiddenFailure returns the engine's failure text only when the turn produced
// no assistant message. The prompt handler shows it before answering, so an
// early engine failure is not silent.
func (s *sessionState) hiddenFailure() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.turnMessages) > 0 {
		return ""
	}
	if s.turnErrMessage != "" {
		return s.turnErrMessage
	}
	return s.httpFailure
}

func (s *sessionState) lastToolCallID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCallID
}

func (s *sessionState) lastToolTitle() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTool
}

// translatePart converts one engine part update into zero or more ACP
// session/update params (without the outer sessionId envelope). Live updates
// diff against the previously seen text so clients get incremental chunks;
// replay sends everything at once, including the user's own messages.
func (s *sessionState) translatePart(part enginePart, replay bool) []map[string]any {
	if part.Synthetic || part.Ignored {
		return nil
	}
	switch part.Type {
	case "text", "reasoning":
		s.mu.Lock()
		role := s.roles[part.MessageID]
		if replay && role == "user" {
			s.mu.Unlock()
			if strings.TrimSpace(part.Text) == "" {
				return nil
			}
			return []map[string]any{{
				"sessionUpdate": "user_message_chunk",
				"content":       map[string]any{"type": "text", "text": part.Text},
			}}
		}
		if !replay && role == "user" {
			s.mu.Unlock()
			return nil
		}
		sentMap := s.textSent
		if part.Type == "reasoning" {
			sentMap = s.thoughtSent
		}
		var chunk string
		if replay {
			chunk = part.Text
		} else {
			prev := sentMap[part.ID]
			if len(part.Text) > prev {
				chunk = part.Text[prev:]
			}
		}
		sentMap[part.ID] = len(part.Text)
		s.mu.Unlock()
		if chunk == "" {
			return nil
		}
		kind := "agent_message_chunk"
		if part.Type == "reasoning" {
			kind = "agent_thought_chunk"
		}
		return []map[string]any{{
			"sessionUpdate": kind,
			"content":       map[string]any{"type": "text", "text": chunk},
		}}
	case "tool":
		return s.translateTool(part, replay)
	default:
		// step-start/step-finish/snapshot/patch/agent/retry/compaction and the
		// fork's suggestions/subtask parts have no ACP counterpart.
		return nil
	}
}

func (s *sessionState) translateTool(part enginePart, replay bool) []map[string]any {
	card := map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    part.CallID,
	}
	status := part.State.Status
	switch status {
	case "pending":
		card["status"] = "pending"
	case "running":
		card["status"] = "in_progress"
	case "completed":
		card["status"] = "completed"
	case "error":
		card["status"] = "failed"
	default:
		card["status"] = "in_progress"
	}

	if title := part.State.Title; title != "" {
		card["title"] = title
	} else {
		card["title"] = toolTitle(part.Tool, part.State.Input)
	}
	if kind := toolKind(part.Tool); kind != "other" {
		card["kind"] = kind
	}
	if len(part.State.Input) > 0 {
		card["rawInput"] = part.State.Input
	}

	s.mu.Lock()
	existing, seen := s.toolState[part.CallID]
	if !seen {
		s.toolState[part.CallID] = map[string]any{"status": status}
		s.toolOrder = append(s.toolOrder, part.CallID)
		s.lastTool = card["title"].(string)
		s.lastCallID = part.CallID
		// First sighting carries the full card (even a completed one, as on
		// replay); later updates for the same callID are deltas.
		card["sessionUpdate"] = "tool_call"
	} else if !replay && existing["status"] == status && status == "running" {
		// repeated running updates carry nothing new; skip the noise
		s.mu.Unlock()
		return nil
	}
	output := part.State.Output
	var content []map[string]any
	if status == "completed" && len(output) > 0 && string(output) != "null" {
		var text string
		if json.Unmarshal(output, &text) == nil {
			if strings.TrimSpace(text) != "" {
				content = append(content, map[string]any{
					"type":    "content",
					"content": map[string]any{"type": "text", "text": text},
				})
			}
		} else {
			content = append(content, map[string]any{
				"type":    "content",
				"content": map[string]any{"type": "text", "text": string(output)},
			})
		}
	}
	if status == "error" && part.State.Error != "" {
		content = append(content, map[string]any{
			"type":    "content",
			"content": map[string]any{"type": "text", "text": part.State.Error},
		})
	}
	if len(content) > 0 {
		card["content"] = content
		card["rawOutput"] = json.RawMessage(output)
	}
	s.toolState[part.CallID]["status"] = status
	s.mu.Unlock()

	return []map[string]any{card}
}

// toolKind maps engine tool names onto ACP's ToolKind vocabulary.
func toolKind(tool string) string {
	switch tool {
	case "read", "multiedit_read":
		return "read"
	case "write", "edit", "multiedit", "patch":
		return "edit"
	case "bash", "task", "python":
		return "execute"
	case "glob", "grep", "list", "search":
		return "search"
	case "webfetch", "search_web":
		return "fetch"
	case "todowrite", "todoread", "plan":
		return "think"
	case "rm", "remove":
		return "delete"
	case "mv", "rename":
		return "move"
	default:
		return "other"
	}
}

// toolTitle builds a human title when the engine has not set one.
func toolTitle(tool string, input map[string]any) string {
	if tool == "" {
		return "tool"
	}
	if command, ok := input["command"].(string); ok && strings.TrimSpace(command) != "" {
		trimmed := strings.TrimSpace(command)
		if len(trimmed) > 80 {
			trimmed = trimmed[:80] + "…"
		}
		return tool + ": " + trimmed
	}
	if path, ok := input["filePath"].(string); ok && path != "" {
		return tool + ": " + path
	}
	return tool
}

// permissionParams renders an engine permission request as ACP
// session/request_permission params (sessionId added by the caller).
func permissionParams(req permissionRequest, fallbackTitle string) map[string]any {
	options := []map[string]any{{
		"optionId": "once",
		"name":     "Allow once",
		"kind":     "allow_once",
	}}
	if len(req.Always) > 0 {
		options = append(options, map[string]any{
			"optionId": "always",
			"name":     "Always allow",
			"kind":     "allow_always",
		})
	}
	options = append(options, map[string]any{
		"optionId": "reject",
		"name":     "Reject",
		"kind":     "reject_once",
	})

	title := fallbackTitle
	if raw, ok := req.Metadata["title"].(string); ok && raw != "" {
		title = raw
	} else if raw, ok := req.Metadata["command"].(string); ok && raw != "" {
		title = raw
	} else if title == "" {
		title = strings.TrimSpace(req.Permission + " " + strings.Join(req.Patterns, " "))
	}

	params := map[string]any{
		"options": options,
		"kind":    toolKind(req.Permission),
		"title":   title,
	}
	if len(req.Patterns) > 0 {
		params["rawInput"] = map[string]any{"permission": req.Permission, "patterns": req.Patterns}
	}
	if req.Tool != nil && req.Tool.CallID != "" {
		params["toolCall"] = map[string]any{"toolCallId": req.Tool.CallID}
		if title != "" {
			params["toolCall"].(map[string]any)["title"] = title
		}
	}
	return params
}

// partToUpdates renders a stored part for session/load replay.
func partToUpdates(part enginePart, role string, replay bool) []map[string]any {
	switch part.Type {
	case "text", "reasoning", "tool":
		if part.Synthetic || part.Ignored {
			return nil
		}
		return (&sessionState{
			roles:       map[string]string{part.MessageID: role},
			textSent:    map[string]int{},
			thoughtSent: map[string]int{},
			toolState:   map[string]map[string]any{},
		}).translatePart(part, replay)
	default:
		return nil
	}
}
