package main

import (
	"encoding/json"
	"fmt"
	"time"
)

// Box-Agent exposes steering through a private extension: the wire method
// "_inject" (the ACP router strips the leading underscore before dispatching
// to ext_method "inject"). It takes sessionId plus either text or a structured
// prompt; the structured form requires a non-empty injectionId. Replies are
// result-level: {"ok":true,...} on success or {"error":...} rejections, with
// no_active_turn meaning the session has no running turn. WebMux instead
// speaks the _session/steering extension, so the bridge translates both
// directions and declares steering support in the initialize response.

type injectParams struct {
	SessionID   string          `json:"sessionId"`
	Prompt      json.RawMessage `json:"prompt"`
	InjectionID string          `json:"injectionId"`
}

// steeringRequest rewrites a client _session/steering request into the
// vendor's _inject, keeping the client id for the reply. The client's _meta
// (idleBehavior) is bridge-facing and is not forwarded: the vendor would feed
// it to the user-input context.
func (s *proxyState) steeringRequest(id, params []byte) []byte {
	var in struct {
		SessionID string          `json:"sessionId"`
		Prompt    json.RawMessage `json:"prompt"`
	}
	if json.Unmarshal(params, &in) != nil || in.SessionID == "" || !isJSONArray(in.Prompt) {
		_, _ = s.out.Write(errorAnswer(id, -32602, "invalid _session/steering params"))
		return nil
	}
	vendorID := s.registerSteer(id)
	request := struct {
		JSONRPC string       `json:"jsonrpc"`
		ID      string       `json:"id"`
		Method  string       `json:"method"`
		Params  injectParams `json:"params"`
	}{
		JSONRPC: "2.0",
		ID:      vendorID,
		Method:  "_inject",
		Params: injectParams{
			SessionID:   in.SessionID,
			Prompt:      in.Prompt,
			InjectionID: vendorID,
		},
	}
	out, err := json.Marshal(request)
	if err != nil {
		s.takeSteer(vendorID)
		_, _ = s.out.Write(errorAnswer(id, -32603, "steering request failed"))
		return nil
	}
	return append(out, '\n')
}

// isJSONArray reports whether raw is a non-null JSON array.
func isJSONArray(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var probe []json.RawMessage
	return json.Unmarshal(raw, &probe) == nil
}

func (s *proxyState) registerSteer(clientID json.RawMessage) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextSteer++
	// The injectionId survives in the vendor's session history (input facts
	// and idempotency receipts), so it must stay unique across bridge
	// restarts; the counter alone would reset with the process.
	vendorID := fmt.Sprintf("acp-steer-%d-%d", time.Now().UnixNano(), s.nextSteer)
	s.steer[vendorID] = clientID
	return vendorID
}

func (s *proxyState) takeSteer(vendorID string) (json.RawMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clientID, ok := s.steer[vendorID]
	if ok {
		delete(s.steer, vendorID)
	}
	return clientID, ok
}

// steeringAnswer maps the vendor's _inject reply to WebMux's outcome
// vocabulary. A protocol-level JSON-RPC error keeps its code and message.
// Among result-level replies, ok becomes injected and no_active_turn (the
// session is idle) becomes promptRequired so the client falls back to a normal
// prompt; any other result-level rejection becomes a JSON-RPC error keeping the
// vendor error text.
func steeringAnswer(id json.RawMessage, result, rpcError json.RawMessage) []byte {
	if len(rpcError) > 0 && string(rpcError) != "null" {
		out, err := json.Marshal(map[string]json.RawMessage{
			"jsonrpc": json.RawMessage(`"2.0"`),
			"id":      id,
			"error":   rpcError,
		})
		if err == nil {
			return append(out, '\n')
		}
		return errorAnswer(id, -32603, "steering request failed")
	}
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if len(result) == 0 || string(result) == "null" || json.Unmarshal(result, &res) != nil {
		return errorAnswer(id, -32603, "steering request failed")
	}
	outcome := ""
	switch {
	case res.OK:
		outcome = "injected"
	case res.Error == "no_active_turn":
		outcome = "promptRequired"
	case res.Error != "":
		return errorAnswer(id, -32603, "steering request failed: "+res.Error)
	default:
		return errorAnswer(id, -32603, "steering request failed")
	}
	body, err := json.Marshal(struct {
		Outcome string `json:"outcome"`
	}{Outcome: outcome})
	if err != nil {
		return errorAnswer(id, -32603, "steering request failed")
	}
	return jsonAnswer(id, body)
}

// patchInitializeResult declares the session/list capability and the steering
// extension the bridge translates, preserving existing _meta fields.
func patchInitializeResult(result json.RawMessage) (json.RawMessage, error) {
	patched, err := addListCapability(result)
	if err != nil {
		return nil, err
	}
	var res map[string]json.RawMessage
	if err := json.Unmarshal(patched, &res); err != nil {
		return nil, err
	}
	meta := map[string]json.RawMessage{}
	if raw, ok := res["_meta"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &meta); err != nil {
			return nil, err
		}
	}
	steering := map[string]json.RawMessage{}
	if raw, ok := meta["steering"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &steering); err != nil {
			return nil, err
		}
	}
	steering["supported"] = json.RawMessage(`true`)
	encoded, err := json.Marshal(steering)
	if err != nil {
		return nil, err
	}
	meta["steering"] = encoded
	encoded, err = json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	res["_meta"] = encoded
	return json.Marshal(res)
}
