package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	testSessionID = "acp-v1-test"
	testPromptID  = `2`
)

func newFormState(t *testing.T, form bool) (*proxyState, *strings.Builder) {
	t.Helper()
	var out strings.Builder
	state := newProxyState(&out, "", nil)
	caps := ""
	if form {
		caps = `"elicitation":{"form":{}}`
	}
	state.interceptClient([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientCapabilities":{` + caps + `}}}` + "\n"))
	return state, &out
}

func startTestPrompt(t *testing.T, state *proxyState) {
	t.Helper()
	line := []byte(`{"jsonrpc":"2.0","id":` + testPromptID + `,"method":"session/prompt","params":{"sessionId":"` + testSessionID + `","prompt":[{"type":"text","text":"hi"}]}}` + "\n")
	if got := state.interceptClient(line); len(got) == 0 {
		t.Fatal("session/prompt was not forwarded")
	}
}

func decisionPause(question, first, second string) []byte {
	return []byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + testSessionID + `","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc1","rawOutput":{"type":"user_decision_request","schemaVersion":1,"requestId":"decision_1","status":"waiting","question":"` + question + `","decisionKind":"delivery_scope","options":[{"id":"a","label":"` + first + `"},{"id":"b","label":"` + second + `"}],"allowFreeform":true}}}}` + "\n")
}

func promptPaused() []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + testPromptID + `,"result":{"stopReason":"end_turn","_meta":{"runStatus":"waiting_for_user"}}}` + "\n")
}

func lastFrame(t *testing.T, out *strings.Builder) map[string]json.RawMessage {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) == 0 || lines[len(lines)-1] == "" {
		t.Fatal("no frame written")
	}
	var frame map[string]json.RawMessage
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &frame); err != nil {
		t.Fatalf("frame = %q: %v", lines[len(lines)-1], err)
	}
	return frame
}

func frameString(t *testing.T, frame map[string]json.RawMessage, key string) string {
	t.Helper()
	var value string
	if err := json.Unmarshal(frame[key], &value); err != nil {
		t.Fatalf("%s = %q", key, frame[key])
	}
	return value
}

// reachElicitation drives initialize, prompt, pause and the runtime's paused
// prompt response, returning the elicitation/create id.
func reachElicitation(t *testing.T, state *proxyState, out *strings.Builder) string {
	t.Helper()
	startTestPrompt(t, state)
	if got := state.rewriteServer(decisionPause("pick one", "first", "second")); len(got) == 0 {
		t.Fatal("tool card was not forwarded")
	}
	if got := state.rewriteServer(promptPaused()); len(got) != 0 {
		t.Fatalf("paused prompt response leaked: %q", got)
	}
	frame := lastFrame(t, out)
	if method := frameString(t, frame, "method"); method != "elicitation/create" {
		t.Fatalf("method = %q", method)
	}
	var params struct {
		SessionID       string `json:"sessionId"`
		ToolCallID      string `json:"toolCallId"`
		Mode            string `json:"mode"`
		Message         string `json:"message"`
		RequestedSchema struct {
			Properties map[string]struct {
				OneOf []struct {
					Const string `json:"const"`
					Title string `json:"title"`
				} `json:"oneOf"`
			} `json:"properties"`
		} `json:"requestedSchema"`
	}
	if err := json.Unmarshal(frame["params"], &params); err != nil {
		t.Fatal(err)
	}
	if params.SessionID != testSessionID || params.ToolCallID != "tc1" || params.Mode != "form" {
		t.Fatalf("params = %+v", params)
	}
	options := params.RequestedSchema.Properties["decision"].OneOf
	if len(options) != 2 || options[0].Const != "a" || options[0].Title != "first" {
		t.Fatalf("decision options = %+v", options)
	}
	return frameString(t, frame, "id")
}

func TestElicitationDecisionAcceptReleasesPrompt(t *testing.T) {
	state, out := newFormState(t, true)
	requestID := reachElicitation(t, state, out)

	// A second prompt while the form is open is rejected locally.
	second := state.interceptClient([]byte(`{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"` + testSessionID + `","prompt":[]}}` + "\n"))
	if len(second) != 0 {
		t.Fatalf("busy prompt was forwarded: %q", second)
	}
	if got := lastFrame(t, out); string(got["error"]) == "" {
		t.Fatalf("busy prompt got no error: %+v", got)
	}

	answer := `{"jsonrpc":"2.0","id":"` + requestID + `","result":{"action":"accept","content":{"decision":"b"}}}`
	if got := state.interceptClient([]byte(answer + "\n")); len(got) != 0 {
		t.Fatalf("elicitation answer reached the vendor: %q", got)
	}

	var resume map[string]json.RawMessage
	select {
	case frame := <-state.toVendor:
		if err := json.Unmarshal(frame, &resume); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("no synthesized resume prompt")
	}
	if method := frameString(t, resume, "method"); method != "session/prompt" {
		t.Fatalf("resume method = %q", method)
	}
	var params struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Text string `json:"text"`
		} `json:"prompt"`
		Meta struct {
			UserDecision struct {
				RequestID        string `json:"request_id"`
				SelectedOptionID string `json:"selected_option_id"`
				Trigger          string `json:"trigger"`
			} `json:"userDecision"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(resume["params"], &params); err != nil {
		t.Fatal(err)
	}
	if params.SessionID != testSessionID || len(params.Prompt) != 1 || params.Prompt[0].Text != "已选择：second" {
		t.Fatalf("resume params = %+v", params)
	}
	decision := params.Meta.UserDecision
	if decision.RequestID != "decision_1" || decision.SelectedOptionID != "b" || decision.Trigger != "user" {
		t.Fatalf("userDecision = %+v", decision)
	}

	// The resumed turn ends: the original client prompt is answered now.
	resumeID := frameString(t, resume, "id")
	if got := state.rewriteServer([]byte(`{"jsonrpc":"2.0","id":"` + resumeID + `","result":{"stopReason":"end_turn","_meta":{"runStatus":"completed"}}}` + "\n")); len(got) != 0 {
		t.Fatalf("synthetic response leaked: %q", got)
	}
	final := lastFrame(t, out)
	if string(final["id"]) != testPromptID {
		t.Fatalf("client prompt not answered: %+v", final)
	}
	var result struct {
		StopReason string `json:"stopReason"`
		Meta       struct {
			RunStatus string `json:"runStatus"`
			Completed bool   `json:"completed"`
			OK        bool   `json:"ok"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(final["result"], &result); err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "end_turn" || result.Meta.RunStatus != "completed" || !result.Meta.Completed || !result.Meta.OK {
		t.Fatalf("final result = %+v", result)
	}
	if len(state.prompts) != 0 || len(state.resumePrompts) != 0 {
		t.Fatalf("state not cleaned: prompts=%d resumes=%d", len(state.prompts), len(state.resumePrompts))
	}
}

func TestElicitationResumeCanPauseAgain(t *testing.T) {
	state, out := newFormState(t, true)
	requestID := reachElicitation(t, state, out)
	state.interceptClient([]byte(`{"jsonrpc":"2.0","id":"` + requestID + `","result":{"action":"accept","content":{"decision":"a"}}}` + "\n"))
	var resume map[string]json.RawMessage
	select {
	case frame := <-state.toVendor:
		if err := json.Unmarshal(frame, &resume); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("no synthesized resume prompt")
	}
	resumeID := frameString(t, resume, "id")

	if got := state.rewriteServer(decisionPause("pick again", "one", "two")); len(got) == 0 {
		t.Fatal("second tool card was not forwarded")
	}
	if got := state.rewriteServer([]byte(`{"jsonrpc":"2.0","id":"` + resumeID + `","result":{"stopReason":"end_turn","_meta":{"runStatus":"waiting_for_user"}}}` + "\n")); len(got) != 0 {
		t.Fatalf("resume pause leaked: %q", got)
	}
	frame := lastFrame(t, out)
	if method := frameString(t, frame, "method"); method != "elicitation/create" {
		t.Fatalf("second form not opened: %+v", frame)
	}
	if len(state.prompts) != 1 {
		t.Fatalf("client prompt was released during a second pause")
	}
}

func TestElicitationDeclineKeepsTaskPaused(t *testing.T) {
	state, out := newFormState(t, true)
	requestID := reachElicitation(t, state, out)
	if got := state.interceptClient([]byte(`{"jsonrpc":"2.0","id":"` + requestID + `","result":{"action":"decline"}}` + "\n")); len(got) != 0 {
		t.Fatalf("decline reached the vendor: %q", got)
	}
	select {
	case frame := <-state.toVendor:
		t.Fatalf("decline synthesized a prompt: %q", frame)
	default:
	}
	final := lastFrame(t, out)
	if string(final["id"]) != testPromptID {
		t.Fatalf("declined form did not release the prompt: %+v", final)
	}
	if !strings.Contains(string(final["result"]), `"runStatus":"waiting_for_user"`) {
		t.Fatalf("decline result = %s", final["result"])
	}
}

func TestElicitationCancelWhileFormOpen(t *testing.T) {
	state, out := newFormState(t, true)
	requestID := reachElicitation(t, state, out)

	cancel := []byte(`{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"` + testSessionID + `"}}` + "\n")
	if got := state.interceptClient(cancel); len(got) == 0 {
		t.Fatal("session/cancel was not forwarded")
	}
	// The form is withdrawn and the held client prompt is answered now; the
	// runtime cannot answer it again because its response was already held.
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	foundCancel := false
	for _, line := range lines {
		if strings.Contains(line, `"method":"$/cancel_request"`) && strings.Contains(line, requestID) {
			foundCancel = true
		}
	}
	if !foundCancel {
		t.Fatalf("no $/cancel_request for %s: %s", requestID, out.String())
	}
	final := lastFrame(t, out)
	if string(final["id"]) != testPromptID || !strings.Contains(string(final["result"]), `"stopReason":"cancelled"`) {
		t.Fatalf("held prompt was not cancelled: %+v", final)
	}
	if len(state.prompts) != 0 || len(state.elicitations) != 0 {
		t.Fatalf("state not cleaned: prompts=%d elicitations=%d", len(state.prompts), len(state.elicitations))
	}
}

func TestElicitationWithoutClientCapabilityKeepsFallback(t *testing.T) {
	state, out := newFormState(t, false)
	startTestPrompt(t, state)
	state.rewriteServer(decisionPause("pick one", "first", "second"))
	got := state.rewriteServer(promptPaused())
	if !strings.Contains(string(got), `"id":2`) || !strings.Contains(string(got), `"waiting_for_user"`) {
		t.Fatalf("fallback response changed: %q", got)
	}
	if strings.Contains(out.String(), "elicitation/create") {
		t.Fatalf("form sent without capability: %q", out.String())
	}
}

func TestExtractPauseValidatesPayload(t *testing.T) {
	valid := decisionPause("q", "a", "b")
	if pause := extractPause(validParams(t, valid), ""); pause == nil || pause.kind != "decision" || pause.decision.RequestID != "decision_1" {
		t.Fatalf("pause = %+v", pause)
	}
	cases := []struct {
		name string
		line string
	}{
		{"not waiting", strings.Replace(string(valid), `"status":"waiting"`, `"status":"resolved"`, 1)},
		{"one option", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","rawOutput":{"type":"user_decision_request","requestId":"r","status":"waiting","question":"q","decisionKind":"k","options":[{"id":"a","label":"A"}]}}}}`},
		{"no tool update", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk"}}}`},
		{"input without fields", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","rawOutput":{"type":"user_input_request","status":"waiting","question":"q","missingFields":[]}}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if pause := extractPause(validParams(t, []byte(tc.line+"\n")), ""); pause != nil {
				t.Fatalf("unexpected pause: %+v", pause)
			}
		})
	}
}

func validParams(t *testing.T, line []byte) json.RawMessage {
	t.Helper()
	var msg struct {
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &msg); err != nil {
		t.Fatal(err)
	}
	return msg.Params
}

func TestResumeFromContent(t *testing.T) {
	state := &proxyState{}
	decision := pauseRequest{kind: "decision", decision: decisionPayload{
		RequestID:    "decision_1",
		DecisionKind: "delivery_scope",
		Options:      []decisionOption{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
	}}
	if text, meta := state.resumeFromContent(decision, map[string]json.RawMessage{"decision": json.RawMessage(`"b"`)}); text != "已选择：B" || meta == nil {
		t.Fatalf("selected = %q %+v", text, meta)
	}
	if text, meta := state.resumeFromContent(decision, map[string]json.RawMessage{"custom_response": json.RawMessage(`" do it "`)}); text != "do it" || meta != nil {
		t.Fatalf("freeform = %q %+v", text, meta)
	}
	input := pauseRequest{kind: "input", input: inputPayload{Question: "name?"}}
	if text, meta := state.resumeFromContent(input, map[string]json.RawMessage{"response": json.RawMessage(`"ok"`)}); text != "ok" || meta != nil {
		t.Fatalf("input = %q %+v", text, meta)
	}
}

func TestElicitationInputFormRequiresResponse(t *testing.T) {
	params := elicitationParams(pauseRequest{kind: "input", input: inputPayload{
		Question:      "need details",
		MissingFields: []string{"branch", "reason"},
	}})
	schema := params["requestedSchema"].(map[string]any)
	required := schema["required"].([]string)
	if len(required) != 1 || required[0] != "response" {
		t.Fatalf("required = %+v", required)
	}
	if message := params["message"].(string); !strings.Contains(message, "branch") || !strings.Contains(message, "reason") {
		t.Fatalf("message = %q", message)
	}
}
