package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
)

func TestInitializeResponseDeclaresSteering(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	state.interceptClient([]byte(`{"jsonrpc":"2.0","id":7,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}` + "\n"))
	patched := state.rewriteServer([]byte(`{"jsonrpc":"2.0","id":7,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"_meta":{"raccoon_thinking":{"protocol_version":1}}}}` + "\n"))

	var response struct {
		Result struct {
			AgentCapabilities struct {
				SessionCapabilities struct {
					List map[string]any `json:"list"`
				} `json:"sessionCapabilities"`
			} `json:"agentCapabilities"`
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"result"`
	}
	if err := json.Unmarshal(patched, &response); err != nil {
		t.Fatal(err)
	}
	var steering struct {
		Supported bool `json:"supported"`
	}
	if err := json.Unmarshal(response.Result.Meta["steering"], &steering); err != nil {
		t.Fatal(err)
	}
	if !steering.Supported {
		t.Fatal("initialize response does not declare steering support")
	}
	if response.Result.AgentCapabilities.SessionCapabilities.List == nil {
		t.Fatal("session/list capability was dropped")
	}
	if string(response.Result.Meta["raccoon_thinking"]) != `{"protocol_version":1}` {
		t.Fatalf("existing _meta was not preserved: %s", response.Result.Meta["raccoon_thinking"])
	}
}

func TestInitializeResponseWithoutMetaGainsSteering(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	state.interceptClient([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n"))
	patched := state.rewriteServer([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"promptCapabilities":{}}}}` + "\n"))

	var response struct {
		Result struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"result"`
	}
	if err := json.Unmarshal(patched, &response); err != nil {
		t.Fatal(err)
	}
	var steering struct {
		Supported bool `json:"supported"`
	}
	if err := json.Unmarshal(response.Result.Meta["steering"], &steering); err != nil {
		t.Fatal(err)
	}
	if !steering.Supported {
		t.Fatal("initialize response without _meta does not gain steering")
	}
}

func TestSteeringTranslatesToVendorInject(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	request := []byte(`{"jsonrpc":"2.0","id":"steer-1","method":"_session/steering","params":{"sessionId":"s1","prompt":[{"type":"text","text":"focus"},{"type":"resource_link","uri":"file:///tmp/notes.txt","name":"notes"}],"_meta":{"steering":{"idleBehavior":"promptRequired"}}}}` + "\n")
	translated := state.interceptClient(request)

	var vendorRequest struct {
		JSONRPC string       `json:"jsonrpc"`
		ID      string       `json:"id"`
		Method  string       `json:"method"`
		Params  injectParams `json:"params"`
	}
	if err := json.Unmarshal(translated, &vendorRequest); err != nil {
		t.Fatalf("unmarshal translated request: %v\n%s", err, translated)
	}
	if err := json.Unmarshal(translated, &vendorRequest); err != nil {
		t.Fatalf("unmarshal translated request: %v\n%s", err, translated)
	}
	if vendorRequest.JSONRPC != "2.0" || vendorRequest.Method != "_inject" {
		t.Fatalf("translated request = %s", translated)
	}
	if vendorRequest.ID == "" || vendorRequest.ID == "steer-1" {
		t.Fatalf("vendor request id = %q, want generated id", vendorRequest.ID)
	}
	if vendorRequest.Params.SessionID != "s1" {
		t.Fatalf("translated params = %s", translated)
	}
	if vendorRequest.Params.InjectionID == "" || strings.TrimSpace(vendorRequest.Params.InjectionID) == "" {
		t.Fatalf("translated params lack a non-empty injectionId: %s", translated)
	}
	if vendorRequest.Params.InjectionID != vendorRequest.ID {
		t.Fatalf("injectionId %q does not match vendor request id %q", vendorRequest.Params.InjectionID, vendorRequest.ID)
	}
	var blocks []map[string]any
	if err := json.Unmarshal(vendorRequest.Params.Prompt, &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[0]["type"] != "text" || blocks[0]["text"] != "focus" || blocks[1]["type"] != "resource_link" {
		t.Fatalf("prompt blocks were not preserved: %s", vendorRequest.Params.Prompt)
	}
	var fullParams map[string]json.RawMessage
	if err := json.Unmarshal(translated, &fullParams); err != nil {
		t.Fatal(err)
	}
	if _, forwarded := fullParams["_meta"]; forwarded {
		t.Fatalf("client _meta was forwarded to the vendor: %s", translated)
	}
	if _, forwarded := fullParams["resources"]; forwarded {
		t.Fatalf("resources field would invalidate a structured inject: %s", translated)
	}

	cases := []struct {
		name    string
		result  string
		outcome string
	}{
		{name: "injected", result: `{"ok":true,"injectionId":"x","status":"pending"}`, outcome: "injected"},
		{name: "deduplicated", result: `{"ok":true,"injectionId":"x","deduplicated":true,"status":"injected"}`, outcome: "injected"},
		{name: "idle session", result: `{"error":"no_active_turn","injectionId":"x"}`, outcome: "promptRequired"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			state := newProxyState(io.Discard, "", nil)
			translated := state.interceptClient(request)
			var vendorRequest struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(translated, &vendorRequest); err != nil {
				t.Fatal(err)
			}
			vendorResponse := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"result":%s}`+"\n", vendorRequest.ID, tt.result))
			answer := state.rewriteServer(vendorResponse)
			var response struct {
				ID     string `json:"id"`
				Result struct {
					Outcome string `json:"outcome"`
				} `json:"result"`
			}
			if err := json.Unmarshal(answer, &response); err != nil {
				t.Fatalf("unmarshal steering answer: %v\n%s", err, answer)
			}
			if response.ID != "steer-1" || response.Result.Outcome != tt.outcome {
				t.Fatalf("steering answer = %s, want id steer-1 outcome %s", answer, tt.outcome)
			}
		})
	}
}

func TestSteeringResultRejectionReturnsRPCError(t *testing.T) {
	cases := []struct {
		name    string
		result  string
		message string
	}{
		{name: "unknown session", result: `{"error":"session_not_found"}`, message: "steering request failed: session_not_found"},
		{name: "empty text", result: `{"error":"empty_text","injectionId":"x"}`, message: "steering request failed: empty_text"},
		{name: "invalid block", result: `{"error":"INVALID_INPUT_BLOCK","injectionId":"x"}`, message: "steering request failed: INVALID_INPUT_BLOCK"},
		{name: "unspecified rejection", result: `{}`, message: "steering request failed"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			state := newProxyState(io.Discard, "", nil)
			request := []byte(`{"jsonrpc":"2.0","id":"steer-1","method":"_session/steering","params":{"sessionId":"s1","prompt":[{"type":"text","text":"focus"}]}}` + "\n")
			translated := state.interceptClient(request)
			var vendorRequest struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(translated, &vendorRequest); err != nil {
				t.Fatal(err)
			}
			vendorResponse := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"result":%s}`+"\n", vendorRequest.ID, tt.result))
			answer := state.rewriteServer(vendorResponse)
			var response struct {
				ID     string          `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(answer, &response); err != nil {
				t.Fatalf("unmarshal steering answer: %v\n%s", err, answer)
			}
			if response.ID != "steer-1" || len(response.Result) != 0 || response.Error == nil || response.Error.Code != -32603 || response.Error.Message != tt.message {
				t.Fatalf("steering answer = %s, want id steer-1 error -32603 %q", answer, tt.message)
			}
		})
	}
}

func TestSteeringMalformedResultReturnsRPCError(t *testing.T) {
	cases := []struct {
		name string
		body func(vendorID string) string
	}{
		{name: "missing result", body: func(id string) string { return fmt.Sprintf(`{"jsonrpc":"2.0","id":%q}`, id) }},
		{name: "null result", body: func(id string) string { return fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"result":null}`, id) }},
		{name: "non-object result", body: func(id string) string { return fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"result":"oops"}`, id) }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			state := newProxyState(io.Discard, "", nil)
			request := []byte(`{"jsonrpc":"2.0","id":"steer-1","method":"_session/steering","params":{"sessionId":"s1","prompt":[{"type":"text","text":"focus"}]}}` + "\n")
			translated := state.interceptClient(request)
			var vendorRequest struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(translated, &vendorRequest); err != nil {
				t.Fatal(err)
			}
			answer := state.rewriteServer([]byte(tt.body(vendorRequest.ID) + "\n"))
			var response struct {
				ID     string          `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(answer, &response); err != nil {
				t.Fatalf("unmarshal steering answer: %v\n%s", err, answer)
			}
			if response.ID != "steer-1" || len(response.Result) != 0 || response.Error == nil || response.Error.Code != -32603 || response.Error.Message != "steering request failed" {
				t.Fatalf("steering answer = %s", answer)
			}
		})
	}
}

func TestSteeringVendorErrorReturnsClientID(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	request := []byte(`{"jsonrpc":"2.0","id":9,"method":"_session/steering","params":{"sessionId":"s1","prompt":[{"type":"text","text":"focus"}]}}` + "\n")
	translated := state.interceptClient(request)
	var vendorRequest struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(translated, &vendorRequest); err != nil {
		t.Fatal(err)
	}
	vendorResponse := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"error":{"code":-32602,"message":"bad"}}`+"\n", vendorRequest.ID))
	answer := state.rewriteServer(vendorResponse)
	var response struct {
		ID    int `json:"id"`
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(answer, &response); err != nil {
		t.Fatal(err)
	}
	if response.ID != 9 || response.Error.Code != -32602 || response.Error.Message != "bad" {
		t.Fatalf("steering error answer = %s", answer)
	}
}

func TestSteeringInvalidParamsIsRejectedLocally(t *testing.T) {
	cases := []struct {
		name   string
		params string
	}{
		{"missing sessionId", `{"prompt":[{"type":"text","text":"focus"}]}`},
		{"empty sessionId", `{"sessionId":"","prompt":[{"type":"text","text":"focus"}]}`},
		{"missing prompt", `{"sessionId":"s1"}`},
		{"null prompt", `{"sessionId":"s1","prompt":null}`},
		{"prompt not an array", `{"sessionId":"s1","prompt":{"type":"text","text":"focus"}}`},
		{"prompt is a string", `{"sessionId":"s1","prompt":"focus"}`},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			state := newProxyState(&out, "", nil)
			line := []byte(`{"jsonrpc":"2.0","id":3,"method":"_session/steering","params":` + tt.params + `}` + "\n")
			if forwarded := state.interceptClient(line); forwarded != nil {
				t.Fatalf("invalid steering request was forwarded to vendor: %s", forwarded)
			}
			var response struct {
				ID    int `json:"id"`
				Error struct {
					Code int    `json:"code"`
					Msg  string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(out.String()), &response); err != nil {
				t.Fatalf("unmarshal local error: %v\n%s", err, out.String())
			}
			if response.ID != 3 || response.Error.Code != -32602 {
				t.Fatalf("local steering error = %s", out.String())
			}
		})
	}
}

func TestSteeringUsesFreshInjectionIDs(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	request := []byte(`{"jsonrpc":"2.0","id":1,"method":"_session/steering","params":{"sessionId":"s1","prompt":[{"type":"text","text":"focus"}]}}` + "\n")
	seen := map[string]bool{}
	for i := 0; i < 5; i++ {
		translated := state.interceptClient(request)
		var vendorRequest struct {
			ID     string       `json:"id"`
			Params injectParams `json:"params"`
		}
		if err := json.Unmarshal(translated, &vendorRequest); err != nil {
			t.Fatal(err)
		}
		if seen[vendorRequest.Params.InjectionID] {
			t.Fatalf("injectionId %q was reused", vendorRequest.Params.InjectionID)
		}
		seen[vendorRequest.Params.InjectionID] = true
	}
}

func TestSteeringDoesNotDisturbUnrelatedFrames(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	request := []byte(`{"jsonrpc":"2.0","id":"steer-1","method":"_session/steering","params":{"sessionId":"s1","prompt":[{"type":"text","text":"focus"}]}}` + "\n")
	translated := state.interceptClient(request)
	var vendorRequest struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(translated, &vendorRequest); err != nil {
		t.Fatal(err)
	}

	cancel := []byte(`{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"s1"}}` + "\n")
	if got := state.interceptClient(cancel); string(got) != string(cancel) {
		t.Fatalf("session/cancel was rewritten: %s", got)
	}
	update := []byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}}}` + "\n")
	if got := state.rewriteServer(update); string(got) != string(update) {
		t.Fatalf("session/update was rewritten: %s", got)
	}
	otherResponse := []byte(`{"jsonrpc":"2.0","id":42,"result":{"sessionId":"s2"}}` + "\n")
	if got := state.rewriteServer(otherResponse); string(got) != string(otherResponse) {
		t.Fatalf("unrelated vendor response was rewritten: %s", got)
	}

	answer := state.rewriteServer([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"result":{"ok":true,"status":"pending"}}`+"\n", vendorRequest.ID)))
	var response struct {
		Result struct {
			Outcome string `json:"outcome"`
		} `json:"result"`
	}
	if err := json.Unmarshal(answer, &response); err != nil {
		t.Fatalf("steering answer after unrelated traffic: %v\n%s", err, answer)
	}
	if response.Result.Outcome != "injected" {
		t.Fatalf("steering answer = %s", answer)
	}
}

func TestSteeringConcurrentRoundTrips(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	const workers = 8
	const rounds = 20
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				clientID := fmt.Sprintf("steer-%d-%d", w, r)
				request := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":"_session/steering","params":{"sessionId":"s1","prompt":[{"type":"text","text":"focus %d"}]}}`+"\n", clientID, r))
				translated := state.interceptClient(request)
				var vendorRequest struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(translated, &vendorRequest); err != nil {
					t.Errorf("worker %d: unmarshal translated request: %v", w, err)
					return
				}
				answer := state.rewriteServer([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"result":{"ok":true,"status":"pending"}}`+"\n", vendorRequest.ID)))
				var response struct {
					ID     string `json:"id"`
					Result struct {
						Outcome string `json:"outcome"`
					} `json:"result"`
				}
				if err := json.Unmarshal(answer, &response); err != nil {
					t.Errorf("worker %d: unmarshal answer: %v", w, err)
					return
				}
				if response.ID != clientID || response.Result.Outcome != "injected" {
					t.Errorf("worker %d: steering answer = %s, want id %q outcome injected", w, answer, clientID)
					return
				}
			}
		}(w)
	}
	wg.Wait()
}
