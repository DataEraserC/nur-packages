package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- test harness -------------------------------------------------------------

// fakeClient plays the ACP client: it feeds ndjson into the proxy and records
// every frame the proxy writes back, so tests assert on the translated view.
type fakeClient struct {
	in    io.WriteCloser
	mu    sync.Mutex
	cond  *sync.Cond
	lines []string
}

func newFakeClient() (*fakeClient, io.Reader) {
	reader, writer := io.Pipe()
	c := &fakeClient{in: writer}
	c.cond = sync.NewCond(&c.mu)
	// The reader side is handed to proxy.serve: sends block until the proxy
	// consumes them, outbound frames are recorded via clientWriteSink.
	return c, reader
}

func (c *fakeClient) send(msg map[string]any) {
	encoded, err := json.Marshal(msg)
	if err != nil {
		panic(err)
	}
	_, _ = c.in.Write(append(encoded, '\n'))
}

// waitForFrom returns the first line matching pred at or after index start,
// failing the test after the timeout. Callers must capture the start index
// BEFORE triggering the exchange, or a fast response lands before the scan.
func (c *fakeClient) waitForFrom(t *testing.T, start int, pred func(line string) bool, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		c.mu.Lock()
		for i := start; i < len(c.lines); i++ {
			if pred(c.lines[i]) {
				c.mu.Unlock()
				return c.lines[i]
			}
		}
		count := len(c.lines)
		c.mu.Unlock()
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			t.Logf("GOROUTINES AT TIMEOUT:\n%s", buf[:n])
			c.mu.Lock()
			for i, l := range c.lines {
				if i >= start-2 {
					t.Logf("FRAME[%d]: %.200s", i, l)
				}
			}
			c.mu.Unlock()
			t.Fatalf("timed out waiting for frame; got %d frames since %d", count-start, start)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (c *fakeClient) waitFor(t *testing.T, pred func(line string) bool, timeout time.Duration) string {
	c.mu.Lock()
	start := len(c.lines)
	c.mu.Unlock()
	return c.waitForFrom(t, start, pred, timeout)
}

func (c *fakeClient) linesSince(t *testing.T, from int) []string {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.lines)-from)
	copy(out, c.lines[from:])
	return out
}

func (c *fakeClient) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.lines)
}

// capture records JSON bodies the fake engine receives.
type capture struct {
	mu     sync.Mutex
	bodies []string
}

func (c *capture) add(body string) {
	c.mu.Lock()
	c.bodies = append(c.bodies, body)
	c.mu.Unlock()
}

func (c *capture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

func (c *capture) last(t *testing.T) map[string]any {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bodies) == 0 {
		t.Fatal("no captured bodies")
	}
	var parsed map[string]any
	if json.Unmarshal([]byte(c.bodies[len(c.bodies)-1]), &parsed) != nil {
		t.Fatalf("captured body is not JSON: %s", c.bodies[len(c.bodies)-1])
	}
	return parsed
}

type fakeEngine struct {
	server      *httptest.Server
	baseURL     string
	lock        sync.Mutex
	promptB     capture
	promptCode  int
	promptBody  string
	abortB      capture
	permReplies capture
	sessions    map[string]SessionInfo
	history     []map[string]any
	providers   map[string]any
	defaultMdl  string
}

func newFakeEngine(t *testing.T) *fakeEngine {
	fe := &fakeEngine{
		sessions:   map[string]SessionInfo{},
		history:    []map[string]any{},
		defaultMdl: "ecloud-desktop/agent-os",
	}
	fe.providers = map[string]any{
		"providers": []map[string]any{
			{
				"id": "ecloud-desktop",
				"models": map[string]any{
					"agent-os": map[string]any{"id": "agent-os"},
					"glm-4.6":  map[string]any{"id": "glm-4.6"},
				},
			},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"model": fe.defaultMdl})
	})
	mux.HandleFunc("/config/providers", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fe.providers)
	})
	mux.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			directory := r.URL.Query().Get("directory")
			id := fmt.Sprintf("ses_%d", time.Now().UnixNano())
			info := SessionInfo{ID: id, Title: "新会话", Directory: directory}
			info.Time.Updated = time.Now().UnixMilli()
			fe.addSession(info)
			writeJSON(w, info)
		case http.MethodGet:
			directory := r.URL.Query().Get("directory")
			out := []SessionInfo{}
			for _, s := range fe.snapshotSessions() {
				if directory != "" && s.Directory != directory {
					continue
				}
				out = append(out, s)
			}
			writeJSON(w, out)
		}
	})
	mux.HandleFunc("/session/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/session/")
		switch {
		case strings.HasSuffix(path, "/prompt_async") && r.Method == http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			fe.promptB.add(string(body))
			fe.lock.Lock()
			code, response := fe.promptCode, fe.promptBody
			fe.lock.Unlock()
			if code != 0 {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(response))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(path, "/abort") && r.Method == http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			fe.abortB.add(string(body))
			writeJSON(w, true)
		case strings.HasSuffix(path, "/message") && r.Method == http.MethodGet:
			sessionID := strings.TrimSuffix(path, "/message")
			if !fe.hasSession(sessionID) {
				http.NotFound(w, r)
				return
			}
			writeJSON(w, fe.history)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/permission/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fe.permReplies.add(string(body))
		writeJSON(w, true)
	})
	mux.HandleFunc("/question/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fe.permReplies.add(string(body))
		writeJSON(w, true)
	})
	fe.server = httptest.NewServer(mux)
	fe.baseURL = fe.server.URL
	t.Cleanup(fe.server.Close)
	return fe
}

func (fe *fakeEngine) addSession(info SessionInfo) {
	fe.lock.Lock()
	defer fe.lock.Unlock()
	fe.sessions[info.ID] = info
}

func (fe *fakeEngine) hasSession(id string) bool {
	fe.lock.Lock()
	defer fe.lock.Unlock()
	_, ok := fe.sessions[id]
	return ok
}

func (fe *fakeEngine) snapshotSessions() []SessionInfo {
	fe.lock.Lock()
	defer fe.lock.Unlock()
	out := make([]SessionInfo, 0, len(fe.sessions))
	for _, s := range fe.sessions {
		out = append(out, s)
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// testBed wires a proxy against a fake engine with an injectable event bus.
type testBed struct {
	t      *testing.T
	fe     *fakeEngine
	client *fakeClient
	events chan Event
	proxy  *acpProxy
	from   int
}

func newTestBed(t *testing.T) *testBed {
	fe := newFakeEngine(t)
	engine := &Engine{
		baseURL: fe.baseURL,
		token:   "test-token",
		client:  &http.Client{Timeout: 5 * time.Second},
	}
	state := localState{
		home:       t.TempDir(),
		engineRoot: filepath.Join(t.TempDir(), "engine"),
		configPath: filepath.Join(t.TempDir(), "engine.json"),
		tokenPath:  filepath.Join(t.TempDir(), "bridge", "token.json"),
		logDir:     filepath.Join(t.TempDir(), "log"),
	}
	client, clientIn := newFakeClient()
	proxy := newACPProxy(engine, state)
	bed := &testBed{t: t, fe: fe, client: client, events: make(chan Event, 64), proxy: proxy, from: client.count()}
	go proxy.serve(clientIn, clientWriteSink(client))
	go proxy.pumpEvents(bed.events)
	return bed
}

func (b *testBed) emit(ev Event) {
	b.events <- ev
}

// request sends a client request and waits for its response.
func (b *testBed) request(id string, method string, params any) map[string]any {
	b.t.Helper()
	b.from = b.client.count()
	if debugServeFrames {
		b.t.Logf("REQ %s from=%d", id, b.from)
	}
	b.client.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	line := b.client.waitForFrom(b.t, b.from, func(line string) bool {
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			return false
		}
		respID, _ := msg["id"].(string)
		return respID == id && (msg["result"] != nil || msg["error"] != nil)
	}, 5*time.Second)
	var msg map[string]any
	if json.Unmarshal([]byte(line), &msg) != nil {
		b.t.Fatalf("bad response frame: %s", line)
	}
	return msg
}

func (b *testBed) updatesSince(from int) []map[string]any {
	b.t.Helper()
	var out []map[string]any
	for _, line := range b.client.linesSince(b.t, from) {
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if msg["method"] == "session/update" {
			out = append(out, msg)
		}
	}
	return out
}

func updateKinds(frames []map[string]any) []string {
	kinds := []string{}
	for _, frame := range frames {
		params, _ := frame["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		kind, _ := update["sessionUpdate"].(string)
		kinds = append(kinds, kind)
	}
	return kinds
}

// hasFrame reports whether any recorded line at or after start matches pred.
func (b *testBed) hasFrame(from int, pred func(line string) bool) bool {
	b.t.Helper()
	for _, line := range b.client.linesSince(b.t, from) {
		if pred(line) {
			return true
		}
	}
	return false
}

// clientWriteSink lets the proxy write into the fakeClient's recorder.
func clientWriteSink(c *fakeClient) io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		c.mu.Lock()
		for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
			if line != "" {
				c.lines = append(c.lines, line)
			}
		}
		c.cond.Broadcast()
		c.mu.Unlock()
		return len(p), nil
	})
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// --- engine data helpers -------------------------------------------------------

func messageUpdated(sessionID, messageID, role string) Event {
	info := map[string]any{"id": messageID, "role": role, "sessionID": sessionID}
	if role == "assistant" {
		info["modelID"] = "agent-os"
		info["providerID"] = "ecloud-desktop"
	}
	return eventJSON("message.updated", map[string]any{"info": info})
}

func textPartEvent(sessionID, messageID, partID, text string) Event {
	return eventJSON("message.part.updated", map[string]any{
		"part": map[string]any{"id": partID, "type": "text", "text": text, "sessionID": sessionID, "messageID": messageID},
	})
}

func reasoningPartEvent(sessionID, messageID, partID, text string) Event {
	return eventJSON("message.part.updated", map[string]any{
		"part": map[string]any{"id": partID, "type": "reasoning", "text": text, "sessionID": sessionID, "messageID": messageID},
	})
}

func toolPartEvent(sessionID, messageID, callID, tool, status string, extra map[string]any) Event {
	state := map[string]any{"status": status, "input": map[string]any{"command": "ls -la"}}
	for k, v := range extra {
		state[k] = v
	}
	return eventJSON("message.part.updated", map[string]any{
		"part": map[string]any{
			"id": "part_" + callID, "type": "tool", "callID": callID, "tool": tool,
			"sessionID": sessionID, "messageID": messageID, "state": state,
		},
	})
}

func userTextPartEvent(sessionID, messageID, partID, text string) Event {
	return eventJSON("message.part.updated", map[string]any{
		"part": map[string]any{"id": partID, "type": "text", "text": text, "sessionID": sessionID, "messageID": messageID},
	})
}

func eventJSON(eventType string, properties map[string]any) Event {
	encoded, err := json.Marshal(properties)
	if err != nil {
		panic(err)
	}
	return Event{Type: eventType, Properties: encoded}
}

func idleEvent(sessionID string) Event {
	return eventJSON("session.idle", map[string]any{"sessionID": sessionID})
}

// --- tests ----------------------------------------------------------------------

func TestInitializeDeclaresSessionListCapability(t *testing.T) {
	bed := newTestBed(t)
	result := bed.request("init-1", "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
	})
	res, _ := result["result"].(map[string]any)
	if res == nil {
		t.Fatalf("initialize failed: %v", result)
	}
	if got := res["protocolVersion"]; got != float64(1) {
		t.Fatalf("protocolVersion = %v, want 1", got)
	}
	caps, _ := res["agentCapabilities"].(map[string]any)
	sessions, _ := caps["sessionCapabilities"].(map[string]any)
	if sessions == nil {
		t.Fatalf("agentCapabilities missing sessionCapabilities: %v", caps)
	}
	if _, ok := sessions["list"]; !ok {
		t.Fatalf("sessionCapabilities missing list: %v", sessions)
	}
	promptCaps, _ := caps["promptCapabilities"].(map[string]any)
	if promptCaps["image"] != true {
		t.Fatalf("promptCapabilities.image = %v, want true", promptCaps["image"])
	}
}

func TestSyncAICTCModelsAddsAllGatewayModelsAndMarksFree(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/desktop/gate/model/modelList" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"modelName": "glm-5.3", "pkgTypes": []string{"FREE"}, "maxOutputLength": 128},
			{"modelName": "glm-5.3-flash", "pkgTypes": []string{"FREE"}},
			{"modelName": "deepseek-v4.1-flash", "pkgTypes": []string{"FREE"}},
			{"modelName": "minimax-m2.5", "pkgTypes": []string{"CODING_PLAN"}},
		})
	}))
	defer srv.Close()
	oldBase := managerBase
	managerBase = srv.URL + "/desktop/manager"
	t.Cleanup(func() { managerBase = oldBase })
	t.Setenv("MOBILECLAW_ACP_TOKEN", "test-token")

	dir := t.TempDir()
	configPath := filepath.Join(dir, "engine.json")
	// minimax-m2.5 already exists with a gateway-sized 128-token output cap;
	// the sync must rewrite it to the 32768 floor instead of skipping it.
	seed := `{"model":"ecloud-desktop/glm-4.6v","provider":{"ecloud-desktop":{"models":{}},` +
		`"CIDC-RP-48":{"models":{"minimax-m2.5":{"id":"minimax-m2.5","name":"minimax-m2.5",` +
		`"reasoning":false,"limit":{"context":1024000,"output":128}}}}}}`
	if err := writeFileSync0600(configPath, []byte(seed)); err != nil {
		t.Fatal(err)
	}
	state := localState{configPath: configPath, tokenPath: filepath.Join(dir, "token.json")}
	syncAICTCModels(state)

	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Model    string   `json:"model"`
		PkgTypes []string `json:"pkg_types"`
		Provider map[string]struct {
			Models map[string]map[string]any `json:"models"`
		} `json:"provider"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	models := cfg.Provider[aictcProviderID].Models
	for _, want := range []string{"glm-5.3", "glm-5.3-flash", "deepseek-v4.1-flash", "minimax-m2.5"} {
		if _, ok := models[want]; !ok {
			t.Fatalf("CIDC models missing %q: %v", want, models)
		}
	}
	if models["glm-5.3"]["name"] != "glm-5.3 (FREE)" {
		t.Fatalf("FREE marker missing: %v", models["glm-5.3"])
	}
	if models["minimax-m2.5"]["name"] != "minimax-m2.5" {
		t.Fatalf("non-FREE model was marked: %v", models["minimax-m2.5"])
	}
	if reasoning, _ := models["deepseek-v4.1-flash"]["reasoning"].(bool); !reasoning {
		t.Fatalf("deepseek-v4.1-flash must be marked as reasoning: %v", models["deepseek-v4.1-flash"])
	}
	// Every model's output cap must be at least the 32768 floor, including the
	// pre-existing minimax entry that carried 128.
	for name, model := range models {
		limit, _ := model["limit"].(map[string]any)
		output, _ := limit["output"].(float64)
		if output < minModelOutputLimit {
			t.Fatalf("%s limit.output = %v, want >= %d", name, output, minModelOutputLimit)
		}
	}
	if _, ok := cfg.Provider["ecloud-desktop"]; !ok {
		t.Fatal("existing provider was dropped")
	}
	if cfg.Model != aictcProviderID+"/glm-5.3" {
		t.Fatalf("default model = %q, want a gateway model", cfg.Model)
	}
	if len(cfg.PkgTypes) != 1 || cfg.PkgTypes[0] != "FREE" {
		t.Fatalf("pkg_types = %v, want [FREE]", cfg.PkgTypes)
	}
}

func TestSessionNewCreatesEngineSessionAndOffersModels(t *testing.T) {
	bed := newTestBed(t)
	result := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work", "mcpServers": []any{}})
	res, _ := result["result"].(map[string]any)
	if res == nil {
		t.Fatalf("session/new failed: %v", result)
	}
	sessionID, _ := res["sessionId"].(string)
	if sessionID == "" {
		t.Fatal("session/new returned no sessionId")
	}
	options, _ := res["configOptions"].([]any)
	if len(options) != 1 {
		t.Fatalf("expected one configOption, got %v", res["configOptions"])
	}
	opt, _ := options[0].(map[string]any)
	if opt["id"] != modelOptionID || opt["type"] != "select" {
		t.Fatalf("model option shape wrong: %v", opt)
	}
	// ACP SessionConfigOption spells the select choices "options"; clients
	// ignore an "items" field and would render an empty model picker.
	items, _ := opt["options"].([]any)
	if len(items) != 2 { // agent-os + glm-4.6
		t.Fatalf("catalog options = %v, want 2", items)
	}
	if _, ok := opt["items"]; ok {
		t.Fatalf("config option must not carry legacy items field: %v", opt)
	}
	if opt["currentValue"] != bed.fe.defaultMdl {
		t.Fatalf("currentValue = %v, want %s", opt["currentValue"], bed.fe.defaultMdl)
	}
}

// TestSessionNewResumesRequestedSession covers WebMux's chat->terminal
// switch: Martty opens the bridge with --acp --resume <ACP session id> and
// immediately sends session/new because it has no durable JSONL for that id.
// The bridge must bind the new session to the requested engine session.
func TestConfigOptionsFollowGatewayModelsWhenPresent(t *testing.T) {
	bed := newTestBed(t)
	bed.fe.providers = map[string]any{
		"providers": []map[string]any{
			{"id": "ecloud-desktop", "models": map[string]any{"glm-4.6": map[string]any{}}},
			{"id": aictcProviderID, "models": map[string]any{
				"glm-5.3":       map[string]any{"name": "glm-5.3 (FREE)"},
				"glm-5.3-flash": map[string]any{"name": "glm-5.3-flash (FREE)"},
			}},
		},
	}
	res := bed.request("gw-1", "session/new", map[string]any{"cwd": "/work", "mcpServers": []any{}})
	opt, _ := res["result"].(map[string]any)["configOptions"].([]any)[0].(map[string]any)
	items, _ := opt["options"].([]any)
	if len(items) != 2 {
		t.Fatalf("gateway picker has %d options, want 2: %v", len(items), items)
	}
	for i, want := range []string{aictcProviderID + "/glm-5.3", aictcProviderID + "/glm-5.3-flash"} {
		item, _ := items[i].(map[string]any)
		got, _ := item["value"].(string)
		if got != want {
			t.Fatalf("option %d = %q, want %q", i, got, want)
		}
		name, _ := item["name"].(string)
		wantName := aictcProviderID + " / " + strings.TrimPrefix(want, aictcProviderID+"/") + " (FREE)"
		if name != wantName {
			t.Fatalf("option %d name = %q, want %q", i, name, wantName)
		}
	}
}

func TestSessionNewResumesRequestedSession(t *testing.T) {
	bed := newTestBed(t)
	first := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work", "mcpServers": []any{}})
	firstID, _ := first["result"].(map[string]any)["sessionId"].(string)
	if firstID == "" {
		t.Fatal("initial session/new returned no sessionId")
	}
	bed.proxy.mu.Lock()
	bed.proxy.resumeSession = firstID
	bed.proxy.mu.Unlock()
	resumed := bed.request("sn-2", "session/new", map[string]any{"cwd": "/work", "mcpServers": []any{}})
	got, _ := resumed["result"].(map[string]any)["sessionId"].(string)
	if got != firstID {
		t.Fatalf("resumed session/new returned %q, want %q", got, firstID)
	}
	bed.proxy.mu.Lock()
	cleared := bed.proxy.resumeSession == ""
	bed.proxy.mu.Unlock()
	if !cleared {
		t.Fatal("resume marker not cleared after binding")
	}
}

func TestSessionNewFallsBackWhenResumeTargetMissing(t *testing.T) {
	bed := newTestBed(t)
	bed.proxy.mu.Lock()
	bed.proxy.resumeSession = "ses_missing"
	bed.proxy.mu.Unlock()
	res := bed.request("sn-missing", "session/new", map[string]any{"cwd": "/work", "mcpServers": []any{}})
	got, _ := res["result"].(map[string]any)["sessionId"].(string)
	if got == "" || got == "ses_missing" {
		t.Fatalf("missing resume target produced %q, want a fresh session", got)
	}
	bed.proxy.mu.Lock()
	cleared := bed.proxy.resumeSession == ""
	bed.proxy.mu.Unlock()
	if !cleared {
		t.Fatal("stale resume marker not cleared")
	}
}

func TestPromptStreamsDeltasToolsAndStopsOnIdle(t *testing.T) {
	bed := newTestBed(t)
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.from = bed.client.count()
	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "p-1", "method": "session/prompt",
		"params": map[string]any{
			"sessionId": sesID,
			"prompt":    []map[string]any{{"type": "text", "text": "list files"}},
		},
	})

	// Wait for the prompt to reach the engine, then stream a turn.
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.promptB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if bed.fe.promptB.count() == 0 {
		t.Fatal("prompt_async never reached the fake engine")
	}

	bed.emit(messageUpdated(sesID, "msg_u1", "user"))
	bed.emit(messageUpdated(sesID, "msg_a1", "assistant"))
	bed.emit(textPartEvent(sesID, "msg_a1", "pt1", "Hello"))
	bed.emit(textPartEvent(sesID, "msg_a1", "pt1", "Hello world"))
	bed.emit(reasoningPartEvent(sesID, "msg_a1", "pr1", "thinking"))
	bed.emit(toolPartEvent(sesID, "msg_a1", "call1", "bash", "running", nil))
	bed.emit(toolPartEvent(sesID, "msg_a1", "call1", "bash", "completed", map[string]any{
		"output": "total 0", "title": "bash: ls -la",
	}))
	bed.emit(idleEvent(sesID))

	line := bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"p-1"`) && strings.Contains(line, "stopReason")
	}, 5*time.Second)
	if !strings.Contains(line, `"stopReason":"end_turn"`) {
		t.Fatalf("prompt response missing end_turn: %s", line)
	}

	updates := bed.updatesSince(bed.from)
	kinds := updateKinds(updates)
	want := []string{
		"agent_message_chunk", // Hello
		"agent_message_chunk", // " world"
		"agent_thought_chunk", // thinking
		"tool_call",           // bash running
		"tool_call_update",    // bash completed
	}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("update kinds = %v, want %v", kinds, want)
	}

	var completed map[string]any
	for _, frame := range updates {
		params := frame["params"].(map[string]any)
		update := params["update"].(map[string]any)
		if update["sessionUpdate"] == "tool_call_update" {
			completed = update
		}
	}
	if completed["status"] != "completed" || completed["title"] != "bash: ls -la" {
		t.Fatalf("completed tool update wrong: %v", completed)
	}
}

func TestPromptTextIsNotResentOnEveryPartUpdate(t *testing.T) {
	bed := newTestBed(t)
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.from = bed.client.count()
	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "p-2", "method": "session/prompt",
		"params": map[string]any{"sessionId": sesID, "prompt": []map[string]any{{"type": "text", "text": "hi"}}},
	})
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.promptB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	bed.emit(messageUpdated(sesID, "msg_a2", "assistant"))
	for i := 0; i < 5; i++ {
		bed.emit(textPartEvent(sesID, "msg_a2", "pt2", strings.Repeat("x", 10)))
	}
	bed.emit(idleEvent(sesID))
	bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"p-2"`) && strings.Contains(line, "stopReason")
	}, 5*time.Second)
	updates := bed.updatesSince(bed.from)
	if len(updates) != 1 {
		t.Fatalf("identical cumulative text produced %d chunks, want 1", len(updates))
	}
}

func TestSessionLoadReplaysHistory(t *testing.T) {
	bed := newTestBed(t)
	sesID := "ses_history"
	bed.fe.addSession(SessionInfo{ID: sesID, Directory: "/work"})
	bed.fe.history = []map[string]any{
		{"info": map[string]any{"id": "msg_u", "role": "user", "sessionID": sesID},
			"parts": []map[string]any{{"id": "p1", "type": "text", "text": "旧问题", "sessionID": sesID, "messageID": "msg_u"}}},
		{"info": map[string]any{"id": "msg_a", "role": "assistant", "sessionID": sesID},
			"parts": []map[string]any{
				{"id": "p2", "type": "text", "text": "旧回答", "sessionID": sesID, "messageID": "msg_a"},
				{"id": "p3", "type": "tool", "callID": "c9", "tool": "read", "sessionID": sesID, "messageID": "msg_a",
					"state": map[string]any{"status": "completed", "input": map[string]any{"filePath": "/a"}, "output": "content", "title": "read: /a"}},
			}},
	}

	bed.from = bed.client.count()
	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "load-1", "method": "session/load",
		"params": map[string]any{"sessionId": sesID, "cwd": "/work", "mcpServers": []any{}},
	})
	bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"load-1"`)
	}, 5*time.Second)

	kinds := updateKinds(bed.updatesSince(bed.from))
	want := []string{"user_message_chunk", "agent_message_chunk", "tool_call"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("replay kinds = %v, want %v", kinds, want)
	}
}

func TestSessionListFiltersCwdAndChildren(t *testing.T) {
	bed := newTestBed(t)
	parent := SessionInfo{ID: "ses_root", Title: "root", Directory: "/work"}
	var childID = "ses_child"
	parentCopy := parent
	parentCopy.ID = "ses_root"
	bed.fe.addSession(parentCopy)
	bed.fe.addSession(SessionInfo{ID: childID, Directory: "/work", ParentID: &[]string{"ses_root"}[0]})
	bed.fe.addSession(SessionInfo{ID: "ses_elsewhere", Directory: "/other"})

	bed.from = bed.client.count()
	bed.client.send(map[string]any{"jsonrpc": "2.0", "id": "list-1", "method": "session/list", "params": map[string]any{"cwd": "/work"}})
	line := bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"list-1"`)
	}, 5*time.Second)
	var msg struct {
		Result struct {
			Sessions []sessionInfo `json:"sessions"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(line), &msg) != nil {
		t.Fatalf("bad list response: %s", line)
	}
	if len(msg.Result.Sessions) != 1 || msg.Result.Sessions[0].SessionID != "ses_root" {
		t.Fatalf("session/list returned %+v, want only ses_root", msg.Result.Sessions)
	}
}

func TestSetConfigOptionValidatesAndInjectsModel(t *testing.T) {
	bed := newTestBed(t)
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	result := bed.request("set-1", "session/set_config_option", map[string]any{
		"sessionId": sesID, "configId": modelOptionID, "value": "ecloud-desktop/glm-4.6",
	})
	res, _ := result["result"].(map[string]any)
	if res == nil {
		t.Fatalf("set_config_option failed: %v", result)
	}
	options, _ := res["configOptions"].([]any)
	if len(options) != 1 {
		t.Fatalf("expected updated configOptions: %v", res)
	}
	opt := options[0].(map[string]any)
	if opt["currentValue"] != "ecloud-desktop/glm-4.6" {
		t.Fatalf("currentValue = %v, want ecloud-desktop/glm-4.6", opt["currentValue"])
	}

	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "p-3", "method": "session/prompt",
		"params": map[string]any{"sessionId": sesID, "prompt": []map[string]any{{"type": "text", "text": "go"}}},
	})
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.promptB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	body := bed.fe.promptB.last(t)
	model, _ := body["model"].(map[string]any)
	if model == nil || model["providerID"] != "ecloud-desktop" || model["modelID"] != "glm-4.6" {
		t.Fatalf("prompt body missing selected model: %v", body)
	}
	bed.emit(idleEvent(sesID))

	errResult := bed.request("set-2", "session/set_config_option", map[string]any{
		"sessionId": sesID, "configId": modelOptionID, "value": "nope/nope",
	})
	if errResult["error"] == nil {
		t.Fatalf("unknown model accepted: %v", errResult)
	}
}

func TestCancelAbortsAndStopsTurn(t *testing.T) {
	bed := newTestBed(t)
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "p-4", "method": "session/prompt",
		"params": map[string]any{"sessionId": sesID, "prompt": []map[string]any{{"type": "text", "text": "long"}}},
	})
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.promptB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	bed.from = bed.client.count()
	bed.client.send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sesID}})
	deadline = time.Now().Add(5 * time.Second)
	for bed.fe.abortB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if bed.fe.abortB.count() == 0 {
		t.Fatal("cancel did not reach the engine abort endpoint")
	}
	bed.emit(idleEvent(sesID))
	line := bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"p-4"`) && strings.Contains(line, "stopReason")
	}, 5*time.Second)
	if !strings.Contains(line, `"stopReason":"cancelled"`) {
		t.Fatalf("cancel did not map to cancelled: %s", line)
	}
}

func TestPermissionAskMapsToRequestPermissionAndReply(t *testing.T) {
	bed := newTestBed(t)
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.from = bed.client.count()
	ask := eventJSON("permission.asked", map[string]any{
		"id": "perm-1", "sessionID": sesID, "permission": "bash",
		"patterns": []string{"*"}, "metadata": map[string]any{"command": "rm -rf /"},
		"always": []string{"*"},
		"tool":   map[string]any{"messageID": "m", "callID": "call-9"},
	})

	// Answer the request_permission the moment it shows up.
	go func() {
		line := bed.client.waitForFrom(bed.t, 0, func(line string) bool {
			return strings.Contains(line, "session/request_permission")
		}, 10*time.Second)
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			return
		}
		id, _ := msg["id"].(string)
		bed.client.send(map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "always"}},
		})
	}()

	bed.emit(ask)
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.permReplies.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	reply := bed.fe.permReplies.last(t)
	if reply["reply"] != "always" {
		t.Fatalf("permission reply = %v, want always", reply)
	}
	_ = bed.from
}

func TestQuestionAskSingleQuestionRepliesWithLabel(t *testing.T) {
	bed := newTestBed(t)
	bed.request("init-1", "initialize", map[string]any{
		"protocolVersion": 1, "clientCapabilities": map[string]any{},
	})
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.fe.permReplies.mu.Lock()
	bed.fe.permReplies.bodies = nil
	bed.fe.permReplies.mu.Unlock()

	bed.from = bed.client.count()
	go func() {
		line := bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
			return strings.Contains(line, "session/request_permission")
		}, 10*time.Second)
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			return
		}
		id, _ := msg["id"].(string)
		bed.client.send(map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "方案 A"}},
		})
	}()

	bed.emit(eventJSON("question.asked", map[string]any{
		"id": "q-1", "sessionID": sesID,
		"questions": []map[string]any{{
			"question": "选哪个方案?",
			"header":   "方案",
			"options": []map[string]any{
				{"label": "方案 A", "description": "快"},
				{"label": "方案 B", "description": "稳"},
			},
		}},
	}))

	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.permReplies.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	reply := bed.fe.permReplies.last(t)
	answers, _ := reply["answers"].([]any)
	if len(answers) != 1 || answers[0].([]any)[0] != "方案 A" {
		t.Fatalf("question reply = %v, want [[方案 A]]", reply)
	}
	if bed.hasFrame(bed.from, func(line string) bool { return strings.Contains(line, "elicitation/create") }) {
		t.Fatal("client without elicitation capability must not receive elicitation/create")
	}
}

func TestQuestionAskUsesElicitationFormWhenAdvertised(t *testing.T) {
	bed := newTestBed(t)
	bed.request("init-1", "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"elicitation": map[string]any{"form": map[string]any{}},
		},
	})
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.fe.permReplies.mu.Lock()
	bed.fe.permReplies.bodies = nil
	bed.fe.permReplies.mu.Unlock()

	bed.from = bed.client.count()
	go func() {
		line := bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
			return strings.Contains(line, "elicitation/create")
		}, 10*time.Second)
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			return
		}
		params, _ := msg["params"].(map[string]any)
		if params["mode"] != "form" {
			t.Errorf("elicitation mode = %v, want form", params["mode"])
		}
		if params["sessionId"] != sesID {
			t.Errorf("elicitation sessionId = %v, want %s", params["sessionId"], sesID)
		}
		if params["message"] != "方案" {
			t.Errorf("elicitation message = %v, want 方案", params["message"])
		}
		schema, _ := params["requestedSchema"].(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		answer, _ := properties["answer"].(map[string]any)
		if answer["title"] != "选哪个方案?" {
			t.Errorf("answer title = %v, want 选哪个方案?", answer["title"])
		}
		oneOf, _ := answer["oneOf"].([]any)
		if len(oneOf) != 2 {
			t.Errorf("answer oneOf = %v, want 2 choices", oneOf)
		} else {
			first, _ := oneOf[0].(map[string]any)
			if first["const"] != "方案 A" || first["title"] != "方案 A" || first["description"] != "快" {
				t.Errorf("first choice = %v, want 方案 A/快", first)
			}
		}
		required, _ := schema["required"].([]any)
		if len(required) != 1 || required[0] != "answer" {
			t.Errorf("required = %v, want [answer]", required)
		}
		id, _ := msg["id"].(string)
		bed.client.send(map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{"action": "accept", "content": map[string]any{"answer": "方案 B"}},
		})
	}()

	bed.emit(eventJSON("question.asked", map[string]any{
		"id": "q-2", "sessionID": sesID,
		"questions": []map[string]any{{
			"question": "选哪个方案?",
			"header":   "方案",
			"options": []map[string]any{
				{"label": "方案 A", "description": "快"},
				{"label": "方案 B", "description": "稳"},
			},
		}},
	}))

	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.permReplies.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	reply := bed.fe.permReplies.last(t)
	answers, _ := reply["answers"].([]any)
	if len(answers) != 1 || answers[0].([]any)[0] != "方案 B" {
		t.Fatalf("question reply = %v, want [[方案 B]]", reply)
	}
	if bed.hasFrame(bed.from, func(line string) bool {
		return strings.Contains(line, "session/request_permission")
	}) {
		t.Fatal("elicitation-capable client must not receive session/request_permission")
	}
}

func TestQuestionAskElicitationDeclineRejects(t *testing.T) {
	bed := newTestBed(t)
	bed.request("init-1", "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"elicitation": map[string]any{"form": map[string]any{}},
		},
	})
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.fe.permReplies.mu.Lock()
	bed.fe.permReplies.bodies = nil
	bed.fe.permReplies.mu.Unlock()

	bed.from = bed.client.count()
	go func() {
		line := bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
			return strings.Contains(line, "elicitation/create")
		}, 10*time.Second)
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil {
			return
		}
		id, _ := msg["id"].(string)
		bed.client.send(map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{"action": "decline"},
		})
	}()

	bed.emit(eventJSON("question.asked", map[string]any{
		"id": "q-3", "sessionID": sesID,
		"questions": []map[string]any{{
			"question": "选哪个方案?",
			"header":   "方案",
			"options":  []map[string]any{{"label": "方案 A"}},
		}},
	}))

	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.permReplies.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	reply := bed.fe.permReplies.last(t)
	if len(reply) != 0 {
		t.Fatalf("declined elicitation should reject the question, got %v", reply)
	}
}

func TestEngineDeathEndsActiveTurn(t *testing.T) {
	bed := newTestBed(t)
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)

	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "p-5", "method": "session/prompt",
		"params": map[string]any{"sessionId": sesID, "prompt": []map[string]any{{"type": "text", "text": "x"}}},
	})
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.promptB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(bed.events)
	line := bed.client.waitForFrom(bed.t, 0, func(line string) bool {
		return strings.Contains(line, `"id":"p-5"`) && strings.Contains(line, "stopReason")
	}, 5*time.Second)
	if !strings.Contains(line, `"stopReason"`) {
		t.Fatalf("no prompt response after engine death: %s", line)
	}
}

func TestMaterializeEngineTokenWritesProviderKeys(t *testing.T) {
	dir := t.TempDir()
	state := localState{configPath: filepath.Join(dir, "engine.json")}
	if err := materializeEngineToken(state, "tok-123"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(state.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Provider map[string]struct {
			Options struct {
				APIKey string `json:"apiKey"`
			} `json:"options"`
		} `json:"provider"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		t.Fatalf("bad engine.json: %s", raw)
	}
	for _, id := range engineTokenProviders {
		provider, ok := cfg.Provider[id]
		if !ok || provider.Options.APIKey != "tok-123" {
			t.Fatalf("provider %s missing apiKey: %+v", id, cfg.Provider)
		}
	}
	info, err := os.Stat(state.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("engine.json mode = %v, want 0600", info.Mode().Perm())
	}

	// A second stamp over an existing file must keep its other keys.
	if err := os.WriteFile(state.configPath, []byte(`{"model":"ecloud-desktop/agent-os"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := materializeEngineToken(state, "tok-456"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(state.configPath)
	if !strings.Contains(string(raw), `"model":"ecloud-desktop/agent-os"`) &&
		!strings.Contains(string(raw), `"model": "ecloud-desktop/agent-os"`) {
		t.Fatalf("existing config key lost: %s", raw)
	}
}

// A fresh state root whose only credential is a bridge token (there is no
// desktop config anywhere) must still produce a fully stamped engine.json:
// tokenSource yields the bridge token and materializeEngineToken writes it to
// every provider, CIDC-RP-48 included. This is the plumbing serveACP runs
// before startEngine; the removed desktop-config dependency used to make this
// path fail, leaving CIDC-RP-48 without an apiKey and every prompt a 401.
func TestFreshRootBridgeTokenStampsEngineAuth(t *testing.T) {
	t.Setenv("MOBILECLAW_ACP_TOKEN", "bridge-only-token")
	dir := t.TempDir()
	state := localState{
		home:       dir,
		configPath: filepath.Join(dir, "engine.json"),
		tokenPath:  filepath.Join(dir, "bridge", "token.json"),
	}
	token, source := tokenSource(state)
	if token != "bridge-only-token" {
		t.Fatalf("tokenSource = %q (%s), want the bridge token", token, source)
	}
	if strings.HasPrefix(token, "expired:") {
		t.Fatalf("fresh bridge token must not be expired: %q", token)
	}
	if err := materializeEngineToken(state, token); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(state.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Provider map[string]struct {
			Options map[string]string `json:"options"`
		} `json:"provider"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("bad engine.json: %s", raw)
	}
	for _, id := range engineTokenProviders {
		if cfg.Provider[id].Options["apiKey"] != "bridge-only-token" {
			t.Fatalf("provider %s not stamped from a bridge-only token: %v", id, cfg.Provider)
		}
	}
}

// tokenSource returns an expired bridge token with an "expired:" prefix.
// serveACP once stamped that garbage string into engine.json verbatim, and
// the engine then failed every request with 401 "Invalid token". The expired
// path must instead clear the stamp so a stale token does not keep failing.
func TestClearEngineTokenRemovesStampedKeys(t *testing.T) {
	dir := t.TempDir()
	state := localState{configPath: filepath.Join(dir, "engine.json")}
	if err := materializeEngineToken(state, "tok-123"); err != nil {
		t.Fatal(err)
	}
	if err := clearEngineToken(state); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(state.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "tok-123") {
		t.Fatalf("stale apiKey survived: %s", raw)
	}
	var cfg struct {
		Provider map[string]struct {
			Options map[string]json.RawMessage `json:"options"`
		} `json:"provider"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		t.Fatalf("bad engine.json: %s", raw)
	}
	for _, id := range engineTokenProviders {
		entry, ok := cfg.Provider[id]
		if !ok {
			t.Fatalf("provider %s vanished instead of losing its apiKey", id)
		}
		if _, ok := entry.Options["apiKey"]; ok {
			t.Fatalf("provider %s still has apiKey", id)
		}
	}

	// Clearing twice, or clearing with no file at all, must stay silent.
	if err := clearEngineToken(state); err != nil {
		t.Fatalf("second clear: %v", err)
	}
	state.configPath = filepath.Join(dir, "missing.json")
	if err := clearEngineToken(state); err != nil {
		t.Fatalf("clear without engine.json: %v", err)
	}
}

// The vendor's expiresAt arrives as epoch seconds/millis (bare or string) or
// a date-time string. Sscanf once read the leading "2026" of a date string as
// an epoch and multiplied it to 2026000, so every token was born "expired"
// and the bridge stamped "expired:<token>" into engine.json — the engine then
// failed every request with 401 "Invalid token" (2026-11-29).
func TestUnwrapLoginExpiresAtShapes(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  int64 // 0 means "no usable expiry"
	}{
		{"epoch seconds float", float64(1795969556), 1795969556000},
		{"epoch millis float", float64(1795969556801), 1795969556801},
		{"epoch seconds string", "1795969556", 1795969556000},
		{"date string", "2026-12-30 15:04:05",
			time.Date(2026, 12, 30, 15, 4, 5, 0, time.Local).UnixMilli()},
		{"date string ISO T", "2026-12-30T15:04:05",
			time.Date(2026, 12, 30, 15, 4, 5, 0, time.Local).UnixMilli()},
		{"date string RFC3339", "2026-12-30T15:04:05+08:00",
			time.Date(2026, 12, 30, 15, 4, 5, 0, time.FixedZone("+08", 8*3600)).UnixMilli()},
		{"year mis-parse shape", "2026-12-30", 0}, // must not become 2026000
		{"garbage", "not-a-date", 0},
		{"empty string", "", 0},
		{"nil", nil, 0},
		{"absurd number", float64(2026000), 0},
	}
	for _, tc := range cases {
		_, _, got := unwrapLogin(map[string]any{"expiresAt": tc.value})
		if got != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestSplitModelID(t *testing.T) {
	cases := []struct {
		in       string
		provider string
		model    string
		ok       bool
	}{
		{"ecloud-desktop/agent-os", "ecloud-desktop", "agent-os", true},
		{"prov/a/b", "prov", "a/b", true},
		{"noperiod", "", "", false},
		{"prov/", "", "", false},
	}
	for _, c := range cases {
		provider, model, ok := splitModelID(c.in)
		if provider != c.provider || model != c.model || ok != c.ok {
			t.Fatalf("splitModelID(%q) = %q, %q, %v; want %q, %q, %v", c.in, provider, model, ok, c.provider, c.model, c.ok)
		}
	}
}

func TestPaginateSessionsCursor(t *testing.T) {
	sessions := make([]sessionInfo, 0, listLimit+5)
	for i := 0; i < listLimit+5; i++ {
		sessions = append(sessions, sessionInfo{SessionID: fmt.Sprintf("ses_%03d", i), UpdatedAt: fmt.Sprintf("t%d", i)})
	}
	page, cursor, err := paginateSessions(sessions, "")
	if err != nil || len(page) != listLimit || cursor == "" {
		t.Fatalf("first page wrong: %d, %q, %v", len(page), cursor, err)
	}
	page2, cursor2, err := paginateSessions(sessions, cursor)
	if err != nil || len(page2) != 5 || cursor2 != "" {
		t.Fatalf("second page wrong: %d, %q, %v", len(page2), cursor2, err)
	}
	if page2[0].SessionID != fmt.Sprintf("ses_%03d", listLimit) {
		t.Fatalf("second page starts at %s", page2[0].SessionID)
	}
	if _, _, err := paginateSessions(sessions, "garbage!"); err == nil {
		t.Fatal("garbage cursor must fail")
	}
}

// The manager mixes response shapes. /auth/qrstate answers {"result":"0"}:
// unwrapping the envelope left a bare JSON string that fails to unmarshal into
// a struct, and the QR poll loop ignored the error — scanned confirmations
// never landed (regression 2026-11-29: --login sat silent after the phone
// confirmed). Envelope unwrapping must only fire on JSON objects.
func TestManagerResponseShapes(t *testing.T) {
	var state struct {
		Result string `json:"result"`
	}
	if err := parseManagerResponse([]byte(`{"result":"0"}`), &state); err != nil || state.Result != "0" {
		t.Fatalf("string envelope: err=%v result=%q", err, state.Result)
	}
	var flat struct {
		QrID string `json:"qrId"`
	}
	if err := parseManagerResponse([]byte(`{"qrId":"abc","expiresInSeconds":120}`), &flat); err != nil || flat.QrID != "abc" {
		t.Fatalf("flat body: err=%v qrId=%q", err, flat.QrID)
	}
	var nested struct {
		Token string `json:"accessToken"`
	}
	if err := parseManagerResponse([]byte(`{"result":{"accessToken":"tok"}}`), &nested); err != nil || nested.Token != "tok" {
		t.Fatalf("object envelope: err=%v token=%q", err, nested.Token)
	}
	if err := parseManagerResponse([]byte(`{"result":null,"accessToken":"tok"}`), &nested); err != nil || nested.Token != "tok" {
		t.Fatalf("null envelope: err=%v token=%q", err, nested.Token)
	}
}

// The renderer encrypts phoneEnc/passwordEnc with the embedded public key:
// RSA PKCS1 v1.5, base64. Assert the shape instead of a fixed ciphertext —
// PKCS1 v1.5 randomizes.
func TestManagerEncryptRSA(t *testing.T) {
	ciphertext, err := managerEncrypt("13800138000")
	if err != nil {
		t.Fatalf("managerEncrypt: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		t.Fatalf("ciphertext is not base64: %v", err)
	}
	if len(raw) != 256 {
		t.Fatalf("ciphertext is %d bytes, want 256 (RSA-2048)", len(raw))
	}
	again, err := managerEncrypt("13800138000")
	if err != nil {
		t.Fatalf("managerEncrypt again: %v", err)
	}
	if again == ciphertext {
		t.Fatal("PKCS1 v1.5 encryption must be randomized per call")
	}
}

// The compact QR renders the login URL itself, module-granular, so it fits a
// normal terminal (the vendor PNG at one cell per pixel needs 488 columns).
func TestRenderCompactQRFitsTerminal(t *testing.T) {
	content := "https://www.cmpassport.com/h5/js/jssdk_yw_auth/auth/scanAuth.html?traceId=a3912044-13a3-4ae1-81fd-fe05eac98821&appId=300013240375&sign=5184AC9B6B7B855FCD15C60A0CF94E29EBBC2D3CB46074D345DCC5FCD4D06933&authType=4&version=1.0&uuid=FCFA7F4DB85D41A1B50275412CDA5011&timestamp=20261129194953598"

	stdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	err = renderCompactQR(content)
	os.Stdout = stdout
	w.Close()
	if err != nil {
		t.Fatalf("renderCompactQR: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	width := len([]rune(lines[0]))
	for i, line := range lines {
		if l := len([]rune(line)); l != width {
			t.Fatalf("line %d width %d differs from %d", i, l, width)
		}
	}
	if width > 100 {
		t.Fatalf("compact QR is %d columns wide, terminal-sized is the point", width)
	}
	if !strings.Contains(string(out), "█") {
		t.Fatal("render has no dark cells")
	}
	t.Logf("compact QR: %d columns x %d rows", width, len(lines))
}

// The vendor returns qrCodeBase64 wrapped at 60 columns with spaces; the
// desktop renderer's atob strips all whitespace, but Go's StdEncoding only
// skips \r\n, so renderTerminalQR must drop the whitespace itself.
// Regression: "illegal base64 data at input byte 60" on --login.
func TestRenderTerminalQRHandlesWhitespaceWrappedBase64(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if y < 4 {
				img.Set(x, y, color.Black)
			} else {
				img.Set(x, y, color.White)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode fixture png: %v", err)
	}
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())

	var wrapped strings.Builder
	for i, r := range encoded {
		if i > 0 && i%60 == 0 {
			wrapped.WriteByte(' ')
		}
		wrapped.WriteRune(r)
	}

	for name, payload := range map[string]string{"plain": encoded, "space-wrapped": wrapped.String()} {
		stdout := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe: %v", err)
		}
		os.Stdout = w
		err = renderTerminalQR(payload)
		os.Stdout = stdout
		w.Close()
		if err != nil {
			t.Fatalf("%s payload: renderTerminalQR: %v", name, err)
		}
		out, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("%s payload: read captured stdout: %v", name, err)
		}
		if !strings.Contains(string(out), "█") || !strings.Contains(string(out), " ") {
			t.Fatalf("%s payload: render lost dark or light cells: %q", name, string(out))
		}
	}
}

// --- post-login identity binding ----------------------------------------------

// bindFixtureState writes a stored bare login into a fresh state root.
func bindFixtureState(t *testing.T) localState {
	t.Helper()
	state := localState{
		home:       t.TempDir(),
		engineRoot: filepath.Join(t.TempDir(), "engine"),
		configPath: filepath.Join(t.TempDir(), "engine.json"),
		tokenPath:  filepath.Join(t.TempDir(), "bridge", "token.json"),
		logDir:     filepath.Join(t.TempDir(), "log"),
	}
	if err := os.MkdirAll(filepath.Dir(state.tokenPath), 0o700); err != nil {
		t.Fatalf("mkdir bridge dir: %v", err)
	}
	st := storedToken{AccessToken: "bare-access", RefreshToken: "bare-refresh", DeviceID: "dev-1"}
	if err := writeTokenStore(state, st); err != nil {
		t.Fatalf("seed token store: %v", err)
	}
	return state
}

// bindFixtureManager fakes the manager endpoints postLoginBind talks to and
// overrides managerBase for the duration. It records every /auth/refresh body
// and bearer so tests assert the binding request shape.
func bindFixtureManager(t *testing.T, userSubjects, memberSubjects string, refreshResp map[string]any) (refreshes *[]map[string]any) {
	t.Helper()
	refreshes = &[]map[string]any{}
	mux := http.NewServeMux()
	mux.HandleFunc("/user-subjects", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, userSubjects)
	})
	mux.HandleFunc("/member-subjects", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, memberSubjects)
	})
	mux.HandleFunc("/auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		*refreshes = append(*refreshes, map[string]any{"bearer": strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "body": body})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, mustJSON(refreshResp))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	prev := managerBase
	managerBase = server.URL
	t.Cleanup(func() { managerBase = prev })
	return refreshes
}

// bindRefreshResponse is the vendor's refresh answer: rotated pair plus a
// date-string expiresAt like the live API returns.
func bindRefreshResponse(access, refresh string) map[string]any {
	return map[string]any{
		"accessToken":  access,
		"refreshToken": refresh,
		"expiresAt":    "2026-12-30 15:04:05",
	}
}

func bindStoredToken(t *testing.T, state localState) storedToken {
	t.Helper()
	st, err := readTokenStore(state)
	if err != nil {
		t.Fatalf("read token store: %v", err)
	}
	return st
}

// A personal account: one user subject, empty member list — exactly one
// binding refresh, carrying userId, with the refresh token as bearer, and the
// rotated pair persisted with a normalized expiresAt.
func TestPostLoginBindPersonalAccount(t *testing.T) {
	state := bindFixtureState(t)
	refreshes := bindFixtureManager(t,
		`[{"userId":"CIDC-U-1","username":"YDY_a","customerId":"CIDC-A-1"}]`,
		`[]`, bindRefreshResponse("bound-access", "bound-refresh"))

	if err := postLoginBind(state, deviceInfo{DeviceID: "dev-1", Hostname: "h", Mac: "m", ClientVersion: clientVersion, Os: "linux"}); err != nil {
		t.Fatalf("postLoginBind: %v", err)
	}
	if got := len(*refreshes); got != 1 {
		t.Fatalf("got %d refresh calls, want 1 (personal account skips the enterprise round)", got)
	}
	call := (*refreshes)[0]
	if call["bearer"] != "bare-refresh" {
		t.Fatalf("refresh bearer = %v, want the stored refresh token", call["bearer"])
	}
	body := call["body"].(map[string]any)
	if body["userId"] != "CIDC-U-1" {
		t.Fatalf("refresh body userId = %v, want CIDC-U-1", body["userId"])
	}
	if body["deviceId"] != "dev-1" || body["hostname"] != "h" || body["mac"] != "m" {
		t.Fatalf("refresh body lost the device fields: %v", body)
	}
	st := bindStoredToken(t, state)
	if st.AccessToken != "bound-access" || st.RefreshToken != "bound-refresh" {
		t.Fatalf("rotated pair not persisted: access=%q refresh=%q", st.AccessToken, st.RefreshToken)
	}
	if st.ExpiresAt == 0 || st.ExpiresAt < time.Now().Add(24*time.Hour).UnixMilli() {
		t.Fatalf("expiresAt not normalized from the date string: %d", st.ExpiresAt)
	}
}

// An enterprise account: member-subjects is non-empty, so a second refresh
// carries the org fields next to userId.
func TestPostLoginBindEnterpriseAccount(t *testing.T) {
	state := bindFixtureState(t)
	refreshes := bindFixtureManager(t,
		`[{"userId":"CIDC-U-1","username":"YDY_a","customerId":"CIDC-A-1"}]`,
		`[{"resId":"res-9","resName":"R","resUserId":"ru-9","memId":"mem-9","memName":"M","orgId":"org-9","orgName":"O"}]`,
		bindRefreshResponse("bound-access", "bound-refresh"))

	if err := postLoginBind(state, deviceInfo{DeviceID: "dev-1", Hostname: "h", Mac: "m", ClientVersion: clientVersion, Os: "linux"}); err != nil {
		t.Fatalf("postLoginBind: %v", err)
	}
	if got := len(*refreshes); got != 2 {
		t.Fatalf("got %d refresh calls, want 2 (userId round + org round)", got)
	}
	org := (*refreshes)[1]["body"].(map[string]any)
	for _, field := range []string{"userId", "resId", "memId", "resUserId", "orgId"} {
		if org[field] == nil || org[field] == "" {
			t.Fatalf("org refresh body missing %s: %v", field, org)
		}
	}
	if org["userId"] != "CIDC-U-1" || org["resId"] != "res-9" || org["memId"] != "mem-9" ||
		org["resUserId"] != "ru-9" || org["orgId"] != "org-9" {
		t.Fatalf("org refresh body fields wrong: %v", org)
	}
}

// The bridge must not guess between accounts or enterprises: more than one
// subject fails the bind with the choices listed.
func TestPostLoginBindAmbiguityFailsWithoutGuessing(t *testing.T) {
	cases := []struct {
		name     string
		users    string
		members  string
		contains []string
	}{
		{
			name:     "two user accounts",
			users:    `[{"userId":"CIDC-U-1","username":"YDY_a"},{"userId":"CIDC-U-2","username":"YDY_b"}]`,
			members:  `[]`,
			contains: []string{"YDY_a", "CIDC-U-2", "cannot choose"},
		},
		{
			name:     "no user account",
			users:    `[]`,
			members:  `[]`,
			contains: []string{"no user account"},
		},
		{
			name:     "two enterprises",
			users:    `[{"userId":"CIDC-U-1","username":"YDY_a"}]`,
			members:  `[{"memId":"mem-9","orgId":"org-9","memName":"M","orgName":"O"},{"memId":"mem-8","orgId":"org-8","memName":"M2","orgName":"O2"}]`,
			contains: []string{"enterprises", "mem-9", "mem-8", "cannot choose"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := bindFixtureState(t)
			refreshes := bindFixtureManager(t, tc.users, tc.members, bindRefreshResponse("a", "r"))
			err := postLoginBind(state, deviceInfo{DeviceID: "dev-1", Hostname: "h", Mac: "m", ClientVersion: clientVersion, Os: "linux"})
			if err == nil {
				t.Fatal("postLoginBind must fail on ambiguous subjects")
			}
			for _, want := range tc.contains {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not mention %q", err, want)
				}
			}
			// The userId round runs before the member list is read, so only
			// user-account ambiguity stops before any refresh.
			wantRefreshes := 1
			if tc.name == "two user accounts" || tc.name == "no user account" {
				wantRefreshes = 0
			}
			if got := len(*refreshes); got != wantRefreshes {
				t.Fatalf("got %d refresh calls, want %d", got, wantRefreshes)
			}
		})
	}
}

// The list endpoints may answer {"result":[...]} like the object endpoints do;
// managerGetWithBearer must decode both.
func TestManagerGetWithBearerDecodesListEnvelopes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/flat", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"userId":"u1"}]`)
	})
	mux.HandleFunc("/enveloped", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Authorization-Seen", "yes")
		fmt.Fprint(w, `{"result":[{"userId":"u2"}]}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	prev := managerBase
	managerBase = server.URL
	defer func() { managerBase = prev }()

	var subjects []managerUserSubject
	if err := managerGetWithBearer("/flat", "tok", &subjects); err != nil || len(subjects) != 1 || subjects[0].UserID != "u1" {
		t.Fatalf("flat list: err=%v subjects=%v", err, subjects)
	}
	if err := managerGetWithBearer("/enveloped", "tok", &subjects); err != nil || len(subjects) != 1 || subjects[0].UserID != "u2" {
		t.Fatalf("enveloped list: err=%v subjects=%v", err, subjects)
	}
}

// The engine baseline default model (agent-os) 500s on the vendor gateway;
// the bridge bootstraps engine.json with a working model, but never touches
// an existing one.
func TestEnsureEngineDefaultModel(t *testing.T) {
	dir := t.TempDir()
	state := localState{configPath: filepath.Join(dir, "engine.json")}

	if err := ensureEngineDefaultModel(state); err != nil {
		t.Fatalf("missing file bootstrap: %v", err)
	}

	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(state.configPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write engine.json: %v", err)
		}
	}

	write(`{"small_model":"ecloud-desktop/glm-4.6v"}`)
	if err := ensureEngineDefaultModel(state); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	raw, err := os.ReadFile(state.configPath)
	if err != nil {
		t.Fatalf("read engine.json: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse engine.json: %v", err)
	}
	if cfg["model"] != engineDefaultModel {
		t.Fatalf("model = %v, want %q", cfg["model"], engineDefaultModel)
	}
	if cfg["small_model"] != "ecloud-desktop/glm-4.6v" {
		t.Fatalf("bootstrap must keep the rest of the config: %v", cfg)
	}

	write(`{"model":"ecloud-desktop/agent-os"}`)
	if err := ensureEngineDefaultModel(state); err != nil {
		t.Fatalf("existing model bootstrap: %v", err)
	}
	raw, _ = os.ReadFile(state.configPath)
	var kept map[string]any
	if json.Unmarshal(raw, &kept) != nil || kept["model"] != "ecloud-desktop/agent-os" {
		t.Fatalf("existing model must be left alone, got %s", string(raw))
	}
}

// A refresh without userId drops the vendor's identity binding, so
// refreshIfNeeded must carry the stored account (or look it up) in the body.
func TestRefreshIfNeededCarriesUserID(t *testing.T) {
	state := bindFixtureState(t)
	prev := managerBase
	mux := http.NewServeMux()
	refreshes := &[][]byte{}
	var subjectsServed string
	var refreshResp json.RawMessage
	mux.HandleFunc("/user-subjects", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, subjectsServed)
	})
	mux.HandleFunc("/auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		*refreshes = append(*refreshes, mustJSON(body))
		fmt.Fprint(w, refreshResp)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	managerBase = server.URL
	defer func() { managerBase = prev }()

	bound := func() {
		t.Helper()
		st, err := readTokenStore(state)
		if err != nil {
			t.Fatalf("read store: %v", err)
		}
		st.ExpiresAt = time.Now().Add(time.Minute).UnixMilli() // inside the refresh window
		if err := writeTokenStore(state, st); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	refreshResp = mustJSON(map[string]any{
		"accessToken": "fresh-access", "refreshToken": "fresh-refresh",
		"expiresAt":   "2026-12-30 15:04:05",
		"userSubject": map[string]any{"userId": "CIDC-U-9", "username": "u9"},
	})

	t.Run("stored userId rides along", func(t *testing.T) {
		*refreshes = nil
		st, _ := readTokenStore(state)
		st.UserID = "CIDC-U-1"
		if err := writeTokenStore(state, st); err != nil {
			t.Fatalf("seed: %v", err)
		}
		bound()
		refreshIfNeeded(state)
		if len(*refreshes) != 1 {
			t.Fatalf("expected one refresh, got %d", len(*refreshes))
		}
		var body map[string]any
		json.Unmarshal((*refreshes)[0], &body)
		if body["userId"] != "CIDC-U-1" {
			t.Fatalf("refresh body lost the stored userId: %v", body)
		}
		if body["aiProvider"] == "" {
			t.Fatalf("refresh body lost aiProvider: %v", body)
		}
		updated, _ := readTokenStore(state)
		if updated.AccessToken != "fresh-access" || updated.UserID != "CIDC-U-9" {
			t.Fatalf("rotation not persisted with the response subject: %+v", updated)
		}
	})

	t.Run("legacy store looks the account up", func(t *testing.T) {
		*refreshes = nil
		st, _ := readTokenStore(state)
		st.AccessToken = "bare-access"
		st.RefreshToken = "bare-refresh"
		st.UserID = ""
		if err := writeTokenStore(state, st); err != nil {
			t.Fatalf("seed: %v", err)
		}
		bound()
		subjectsServed = `[{"userId":"CIDC-U-1","username":"solo"}]`
		refreshIfNeeded(state)
		if len(*refreshes) != 1 {
			t.Fatalf("expected one refresh, got %d", len(*refreshes))
		}
		var body map[string]any
		json.Unmarshal((*refreshes)[0], &body)
		if body["userId"] != "CIDC-U-1" {
			t.Fatalf("lookup-fed refresh body: %v", body)
		}
		updated, _ := readTokenStore(state)
		if updated.UserID != "CIDC-U-9" {
			t.Fatalf("response subject not persisted: %+v", updated)
		}
	})

	t.Run("dead access token renews then binds from the response", func(t *testing.T) {
		*refreshes = nil
		st, _ := readTokenStore(state)
		st.UserID = ""
		if err := writeTokenStore(state, st); err != nil {
			t.Fatalf("seed: %v", err)
		}
		bound()
		subjectsServed = `{"errorCode":"UNAUTHORIZED"}` // dead token: 401 body
		refreshIfNeeded(state)
		// renewal (no userId) + binding refresh carrying the subject the
		// renewal response reported
		if len(*refreshes) != 2 {
			t.Fatalf("expected renewal + binding refresh, got %d", len(*refreshes))
		}
		var first, second map[string]any
		json.Unmarshal((*refreshes)[0], &first)
		json.Unmarshal((*refreshes)[1], &second)
		if _, has := first["userId"]; has {
			t.Fatalf("renewal must not invent a userId: %v", first)
		}
		if second["userId"] != "CIDC-U-9" {
			t.Fatalf("binding refresh lost the response subject: %v", second)
		}
		updated, _ := readTokenStore(state)
		if updated.UserID != "CIDC-U-9" {
			t.Fatalf("bound account not persisted: %+v", updated)
		}
	})

	t.Run("ambiguous account refreshes unbound", func(t *testing.T) {
		*refreshes = nil
		st, _ := readTokenStore(state)
		st.UserID = ""
		if err := writeTokenStore(state, st); err != nil {
			t.Fatalf("seed: %v", err)
		}
		bound()
		subjectsServed = `[{"userId":"CIDC-U-1"},{"userId":"CIDC-U-2"}]`
		// renewal must not hand the account over either
		refreshResp = json.RawMessage(`{"accessToken":"renewed-access","expiresAt":"2026-12-30 15:04:05"}`)
		refreshIfNeeded(state)
		if len(*refreshes) != 2 {
			t.Fatalf("expected renewal + final refresh, got %d", len(*refreshes))
		}
		var last map[string]any
		json.Unmarshal((*refreshes)[1], &last)
		if _, has := last["userId"]; has {
			t.Fatalf("must not guess an account: %v", last)
		}
	})
}

func TestPromptEngineFailureIsVisibleAndEnds(t *testing.T) {
	bed := newTestBed(t)
	ses := bed.request("sn-1", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)
	bed.fe.lock.Lock()
	bed.fe.promptCode = http.StatusBadRequest
	bed.fe.promptBody = `{"message":"当前模型输出中断，模型异常或输出内容有敏感信息"}`
	bed.fe.lock.Unlock()

	bed.from = bed.client.count()
	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "p-fail", "method": "session/prompt",
		"params": map[string]any{
			"sessionId": sesID,
			"prompt":    []map[string]any{{"type": "text", "text": "hello"}},
		},
	})
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.promptB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if bed.fe.promptB.count() == 0 {
		t.Fatal("prompt_async never reached the fake engine")
	}
	bed.emit(idleEvent(sesID))

	line := bed.client.waitForFrom(bed.t, bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"p-fail"`) && strings.Contains(line, "stopReason")
	}, 5*time.Second)
	if !strings.Contains(line, `"stopReason":"end_turn"`) {
		t.Fatalf("stopReason = %s, want end_turn", line)
	}
	found := false
	for _, frame := range bed.updatesSince(bed.from) {
		params, _ := frame["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		if update["sessionUpdate"] != "agent_message_chunk" {
			continue
		}
		content, _ := update["content"].(map[string]any)
		if text, _ := content["text"].(string); strings.Contains(text, "当前模型输出中断") {
			found = true
		}
	}
	if !found {
		t.Fatalf("engine failure text was not streamed: %v", bed.client.linesSince(t, bed.from))
	}
}

func TestPromptPostErrorKeepsRunningTurnOpen(t *testing.T) {
	prevGrace := promptPostNoEventGrace
	promptPostNoEventGrace = 150 * time.Millisecond
	t.Cleanup(func() { promptPostNoEventGrace = prevGrace })

	bed := newTestBed(t)
	ses := bed.request("sn-run", "session/new", map[string]any{"cwd": "/work"})
	sesID, _ := ses["result"].(map[string]any)["sessionId"].(string)
	bed.fe.lock.Lock()
	bed.fe.promptCode = http.StatusInternalServerError
	bed.fe.promptBody = `{"message":"gateway hiccup"}`
	bed.fe.lock.Unlock()

	bed.from = bed.client.count()
	bed.client.send(map[string]any{
		"jsonrpc": "2.0", "id": "p-run", "method": "session/prompt",
		"params": map[string]any{
			"sessionId": sesID,
			"prompt":    []map[string]any{{"type": "text", "text": "hello"}},
		},
	})
	deadline := time.Now().Add(5 * time.Second)
	for bed.fe.promptB.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if bed.fe.promptB.count() == 0 {
		t.Fatal("prompt_async never reached the fake engine")
	}

	// A part event inside the grace window marks the turn as running.
	bed.emit(messageUpdated(sesID, "msg-run", "assistant"))
	bed.emit(textPartEvent(sesID, "msg-run", "part-run", "hello"))
	time.Sleep(50 * time.Millisecond)

	// Past the grace window the handler must still be waiting for session.idle,
	// not answering with end_turn.
	time.Sleep(200 * time.Millisecond)
	if bed.hasFrame(bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"p-run"`) && strings.Contains(line, "stopReason")
	}) {
		t.Fatalf("prompt answered before session.idle: %v", bed.client.linesSince(t, bed.from))
	}

	// A late update after the grace must still be forwarded, proving the turn
	// stayed open and its stream kept flowing to the client.
	bed.emit(textPartEvent(sesID, "msg-run", "part-run", "hello world"))
	bed.client.waitForFrom(t, bed.from, func(line string) bool {
		return strings.Contains(line, "session/update") && strings.Contains(line, " world")
	}, 2*time.Second)

	bed.emit(idleEvent(sesID))
	line := bed.client.waitForFrom(t, bed.from, func(line string) bool {
		return strings.Contains(line, `"id":"p-run"`) && strings.Contains(line, "stopReason")
	}, 5*time.Second)
	if !strings.Contains(line, `"stopReason":"end_turn"`) {
		t.Fatalf("stopReason = %s, want end_turn", line)
	}
}

func TestEngineFailureText(t *testing.T) {
	cases := []struct{ body, want string }{
		{`{"message":"m1"}`, "m1"},
		{`{"error":"m2"}`, "m2"},
		{`{"error":{"message":"m3"}}`, "m3"},
		{`plain failure`, "plain failure"},
	}
	for _, tc := range cases {
		if got := engineFailureText(&EngineError{Body: tc.body}); got != tc.want {
			t.Fatalf("engineFailureText(%q) = %q, want %q", tc.body, got, tc.want)
		}
	}
}
