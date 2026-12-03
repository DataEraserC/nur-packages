package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddListCapabilityPreservesResume(t *testing.T) {
	result, err := addListCapability(json.RawMessage(`{"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}},"agentInfo":{"name":"box-agent"}}`))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		AgentCapabilities struct {
			LoadSession         bool                       `json:"loadSession"`
			SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if err := json.Unmarshal(result, &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.AgentCapabilities.LoadSession {
		t.Fatal("loadSession was dropped")
	}
	if _, ok := parsed.AgentCapabilities.SessionCapabilities["resume"]; !ok {
		t.Fatal("resume capability was dropped")
	}
	if _, ok := parsed.AgentCapabilities.SessionCapabilities["list"]; !ok {
		t.Fatal("list capability was not added")
	}
}

func TestRewriteNewAsLoad(t *testing.T) {
	line := []byte(`{"jsonrpc":"2.0","id":7,"method":"session/new","params":{"cwd":"/tmp/work","mcpServers":[]}}` + "\n")
	out, err := rewriteNewAsLoad(line, "acp-v1-abc")
	if err != nil {
		t.Fatal(err)
	}
	var msg struct {
		Method string `json:"method"`
		Params struct {
			Cwd       string `json:"cwd"`
			SessionID string `json:"sessionId"`
		} `json:"params"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Method != "session/load" {
		t.Fatalf("method = %q", msg.Method)
	}
	if msg.Params.SessionID != "acp-v1-abc" || msg.Params.Cwd != "/tmp/work" {
		t.Fatalf("params = %+v", msg.Params)
	}
}

func TestListSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BOX_AGENT_HOME", home)
	now := time.Now().UTC()

	writeSession := func(dir, uuid, cwd, title string, mtime time.Time) {
		path := filepath.Join(home, "sessions", dir)
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		content := `{"type":"session","version":1,"id":"` + uuid + `","cwd":"` + cwd + `"}` + "\n" +
			`{"type":"user/message","data":{"role":"user","source":"user","content":"` + title + `"}}` + "\n"
		file := filepath.Join(path, "session.jsonl")
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	writeSession("a", "uuid-a", "/work/one", "older prompt", now.Add(-time.Hour))
	writeSession("b", "uuid-b", "/work/one", "newer prompt", now)
	writeSession("c", "uuid-c", "/work/two", "other prompt", now.Add(-time.Minute))

	all := listSessions("")
	if len(all) != 3 {
		t.Fatalf("len(all) = %d, want 3", len(all))
	}
	if cwd, ok := sessionCwd(acpSessionID("uuid-c")); !ok || cwd != "/work/two" {
		t.Fatalf("sessionCwd = %q ok=%v", cwd, ok)
	}
	if _, ok := sessionCwd("acp-v1-missing"); ok {
		t.Fatal("missing session resolved a cwd")
	}
	if all[0].SessionID != acpSessionID("uuid-b") || all[0].Title != "newer prompt" {
		t.Fatalf("first = %+v", all[0])
	}
	if all[0].UpdatedAt != now.Format(time.RFC3339Nano) {
		t.Fatalf("updatedAt = %q", all[0].UpdatedAt)
	}

	filtered := listSessions("/work/one")
	if len(filtered) != 2 {
		t.Fatalf("len(filtered) = %d, want 2", len(filtered))
	}
	if filtered[0].SessionID != acpSessionID("uuid-b") {
		t.Fatalf("filtered order = %+v", filtered)
	}

	page, cursor, err := paginateSessions(all, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 3 || cursor != "" {
		t.Fatalf("unexpected page len=%d cursor=%q", len(page), cursor)
	}

	badCursor := page[len(page)-1]
	encoded, err := json.Marshal(sessionCursor{
		SessionID: badCursor.SessionID,
		Cwd:       badCursor.Cwd,
		UpdatedAt: badCursor.UpdatedAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := paginateSessions(all, string(encoded)); err == nil {
		t.Fatal("non-base64 cursor was accepted")
	}
}

func TestLoginWithCodeWritesAuth(t *testing.T) {
	var sawPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		if r.Method != http.MethodPost || r.URL.Path != "/login_with_authorization_code" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"access-secret","refresh_token":"refresh-secret","office_identity":"org-1","office_org_name":"Org","office_org_role":"admin"}}`))
	}))
	defer server.Close()
	t.Setenv("XIAOHUANXIONG_AUTH_BASE", server.URL)

	state := localState{configDir: t.TempDir()}
	if err := loginWithCode(state, "auth-code"); err != nil {
		t.Fatal(err)
	}
	if sawPath != "/login_with_authorization_code" {
		t.Fatalf("path = %q", sawPath)
	}
	raw, err := os.ReadFile(authPath(state))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]string
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["access_token"] != "access-secret" || payload["refresh_token"] != "refresh-secret" {
		t.Fatalf("auth payload = %+v", payload)
	}
	if payload["office_identity"] != "org-1" || payload["office_org_role"] != "admin" {
		t.Fatalf("office fields = %+v", payload)
	}
	info, err := os.Stat(authPath(state))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("auth mode = %o", info.Mode().Perm())
	}
	if strings.Contains(string(raw), "Authorization") {
		t.Fatal("auth file contains a header")
	}
}

func TestQRCodeFormat(t *testing.T) {
	code, err := newQRCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 45 {
		t.Fatalf("code length = %d, want 45", len(code))
	}
	if strings.Trim(code[:13], "0123456789") != "" {
		t.Fatalf("code prefix = %q", code[:13])
	}
	if strings.Trim(code[13:], "0123456789abcdef") != "" {
		t.Fatalf("code nonce = %q", code[13:])
	}
}

func TestLoginWebLoopbackWritesAuth(t *testing.T) {
	var sawPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		if r.Method != http.MethodPost || r.URL.Path != "/login_with_authorization_code" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode: %v", err)
		}
		if payload["authorization_code"] != "web-code" {
			t.Errorf("authorization_code = %q", payload["authorization_code"])
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"iam-access","office_identity":"org-1","office_org_name":"Org","office_org_role":"admin"}}`))
	}))
	defer server.Close()
	t.Setenv("XIAOHUANXIONG_AUTH_BASE", server.URL)
	t.Setenv("XIAOHUANXIONG_LOGIN_BASE", "https://login.example")

	state := localState{configDir: t.TempDir()}
	links := make(chan string, 1)
	result := make(chan error, 1)
	go func() {
		result <- loginWebWith(state, 5*time.Second, func(link string) { links <- link })
	}()

	link := <-links
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "login.example" || parsed.Path != "/authorize" {
		t.Fatalf("login link = %q", link)
	}
	query := parsed.Query()
	if query.Get("login_source") != "desktop" || query.Get("desktop_callback") != "loopback" {
		t.Fatalf("login params = %v", query)
	}
	redirect, nonce := query.Get("redirect"), query.Get("state")
	if len(nonce) != 64 || !strings.HasPrefix(redirect, "http://127.0.0.1:") ||
		!strings.HasSuffix(redirect, "/auth/callback") {
		t.Fatalf("redirect = %q state = %q", redirect, nonce)
	}

	callback := redirect + "?code=web-code&state=" + url.QueryEscape(nonce)
	// The callback listener is accepting, but Serve may not have reached its
	// accept loop yet on a loaded builder; a retry avoids a spurious EOF.
	var response *http.Response
	var getErr error
	for attempt := 0; attempt < 20; attempt++ {
		response, getErr = http.Get(callback)
		if getErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if getErr != nil {
		t.Fatal(getErr)
	}
	body := make([]byte, 4096)
	n, _ := response.Body.Read(body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body[:n]), "登录成功") {
		t.Fatalf("callback status = %d body = %q", response.StatusCode, body[:n])
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if sawPath != "/login_with_authorization_code" {
		t.Fatalf("exchange path = %q", sawPath)
	}
	raw, err := os.ReadFile(authPath(state))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]string
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["access_token"] != "iam-access" || payload["refresh_token"] != "" {
		t.Fatalf("auth payload = %+v", payload)
	}
}

func TestLoginWebRejectsForeignState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("exchange must not run for a foreign state")
	}))
	defer server.Close()
	t.Setenv("XIAOHUANXIONG_AUTH_BASE", server.URL)
	t.Setenv("XIAOHUANXIONG_LOGIN_BASE", "https://login.example")

	state := localState{configDir: t.TempDir()}
	links := make(chan string, 1)
	result := make(chan error, 1)
	go func() {
		result <- loginWebWith(state, 300*time.Millisecond, func(link string) { links <- link })
	}()

	parsed, err := url.Parse(<-links)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	response, err := http.Get(query.Get("redirect") + "?code=web-code&state=" + strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("callback status = %d", response.StatusCode)
	}
	if err := <-result; err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("login result = %v", err)
	}
	if _, err := os.Stat(authPath(state)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("auth file exists: %v", err)
	}
}

func newCatalogServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != catalogPath {
			t.Errorf("catalog path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"categories":[{"type":"chat","models":[
			{"model_name":"m1","name":"Model One","description":"first","tags":["general","vision"],"params":{"context_window":123456,"max_output_tokens":7890,"raccoon_thinking":{"managed":true,"supported":true,"can_disable":true,"display_levels":[{"value":"level_1","label":"Minimal"},{"value":"level_3","label":"Medium"},{"value":"level_5","label":"Max"}],"default_level":"off"}}},
			{"model_name":"m2","name":"Model Two","params":{"context_window":2222}}
		]}]}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func newTestModelStore(t *testing.T) *modelStore {
	t.Helper()
	server := newCatalogServer(t)
	t.Setenv("XIAOHUANXIONG_LLM_ORIGIN", server.URL)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"access_token":"test-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("model: \"m0\"\ncontext_window: 1000\nmax_output_tokens: 100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return newModelStore(dir)
}

func TestModelCatalogOptions(t *testing.T) {
	store := newTestModelStore(t)
	options := store.configOptions("s1")
	if len(options) != 3 || options[0].ID != "model" || options[0].Type != "select" || options[1].ID != "permission_mode" || options[2].ID != "thought_level" {
		t.Fatalf("options = %+v", options)
	}
	if len(options[1].Options) != 3 || options[1].CurrentValue != "default" {
		t.Fatalf("permission modes = %+v", options[1])
	}
	if options[2].Category != "thought_level" || options[2].CurrentValue != "medium" || len(options[2].Options) != 5 {
		t.Fatalf("thought fallback = %+v", options[2])
	}
	if options[0].CurrentValue != "m0" {
		t.Fatalf("current = %q", options[0].CurrentValue)
	}
	values := map[string]bool{}
	for _, option := range options[0].Options {
		values[option.Value] = true
	}
	for _, want := range []string{"m0", "m1", "m2"} {
		if !values[want] {
			t.Fatalf("option %q missing from %+v", want, options[0].Options)
		}
	}
	selection, ok := store.selectModel("s1", "m1")
	if !ok || selection.ContextWindow != 123456 || selection.MaxTokens != 7890 {
		t.Fatalf("selection = %+v ok=%v", selection, ok)
	}
	if _, ok := store.selectModel("s1", "nope"); ok {
		t.Fatal("unknown model was accepted")
	}
	if _, ok := store.selectModel("s2", "m0"); !ok {
		t.Fatal("default model was rejected")
	} else if selection, _ := store.selected("s2"); selection.ContextWindow != 1000 || selection.MaxTokens != 100 {
		t.Fatalf("defaults not applied: %+v", selection)
	}
	if options := store.configOptions("s1"); len(options[2].Options) != 4 || options[2].CurrentValue != "off" {
		t.Fatalf("thinking capability not surfaced: %+v", options[2])
	}
	if !store.selectThoughtLevel("s1", "level_3") {
		t.Fatal("level_3 rejected")
	}
	if store.selectThoughtLevel("s1", "level_2") {
		t.Fatal("unsupported level accepted")
	}
	if meta := store.thoughtMeta("s1"); meta["raccoon_thinking_level"] != "level_3" {
		t.Fatalf("thought meta = %+v", meta)
	}
	if store.profileRevision == "" || store.profileID == "" {
		t.Fatal("model profile was not generated")
	}
	if _, err := os.Stat(filepath.Join(store.configDir, modelProfilesFileName)); err != nil {
		t.Fatalf("model profile file: %v", err)
	}
	if binding := store.binding("s1"); binding["source"] != "profile" || binding["profileRevision"] == "" {
		t.Fatalf("binding = %+v", binding)
	}
	reloaded := newModelStore(store.configDir)
	if selection, ok := reloaded.selected("s1"); !ok || selection.Model != "m1" {
		t.Fatalf("selection not persisted: %+v ok=%v", selection, ok)
	}
	if level := reloaded.thoughtLevel("s1"); level != "level_3" {
		t.Fatalf("thought level not persisted: %q", level)
	}
}

func TestVisionProfileBinding(t *testing.T) {
	store := newTestModelStore(t)
	store.models()
	if !store.catalog[0].Vision || store.catalog[1].Vision {
		t.Fatalf("vision tags not parsed: %+v", store.catalog)
	}
	raw, err := os.ReadFile(filepath.Join(store.configDir, modelProfilesFileName))
	if err != nil {
		t.Fatal(err)
	}
	var registry struct {
		Version  int `json:"version"`
		Profiles map[string]struct {
			ProfileID       string `json:"profileId"`
			ProfileRevision string `json:"profileRevision"`
			DefaultModel    string `json:"defaultModel"`
			ImageInput      *bool  `json:"imageInput"`
			ContextWindow   int    `json:"contextWindow"`
			MaxTokens       int    `json:"maxTokens"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &registry); err != nil {
		t.Fatal(err)
	}
	if registry.Version != 1 || len(registry.Profiles) != 2 {
		t.Fatalf("registry = version %d, %d profiles", registry.Version, len(registry.Profiles))
	}
	base, ok := registry.Profiles[store.profileRevision]
	if !ok || base.DefaultModel != "m0" {
		t.Fatalf("base profile missing: %+v", base)
	}
	// The configured default is absent from the catalog: leave imageInput
	// unset so the runtime keeps its own config.yaml capability declaration.
	if base.ImageInput != nil {
		t.Fatalf("uncataloged default model declared image input: %+v", base.ImageInput)
	}
	var variantRevision string
	for revision, profile := range registry.Profiles {
		if profile.ProfileRevision != revision || profile.ProfileID == "" {
			t.Fatalf("profile identity mismatch: %q %+v", revision, profile)
		}
		if profile.DefaultModel == "m1" {
			variantRevision = revision
			if profile.ImageInput == nil || !*profile.ImageInput || profile.ContextWindow != 123456 || profile.MaxTokens != 7890 {
				t.Fatalf("vision variant = %+v", profile)
			}
		}
	}
	if variantRevision == "" || variantRevision == store.profileRevision {
		t.Fatalf("vision variant revision missing: %q", variantRevision)
	}
	if _, ok := store.selectModel("s1", "m1"); !ok {
		t.Fatal("m1 rejected")
	}
	binding := store.binding("s1")
	if binding["profileRevision"] != variantRevision || binding["model"] != "m1" {
		t.Fatalf("binding = %+v", binding)
	}
	if _, ok := store.selectModel("s1", "m2"); !ok {
		t.Fatal("m2 rejected")
	}
	if binding := store.binding("s1"); binding["profileRevision"] != store.profileRevision {
		t.Fatalf("text model kept vision revision: %+v", binding)
	}
	if binding := store.binding("s2"); binding["profileRevision"] != store.profileRevision {
		t.Fatalf("default binding = %+v", binding)
	}
}

func TestSeedConfigVisionBackfill(t *testing.T) {
	dir := t.TempDir()
	if err := seedConfig(dir); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "image_input: true") {
		t.Fatalf("fresh seed lacks image_input: %q", raw)
	}
	legacy := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacy, "config.yaml"), []byte(defaultConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := seedConfig(legacy); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(legacy, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != defaultConfig+visionConfigLine {
		t.Fatalf("legacy backfill = %q", raw)
	}
	if err := seedConfig(legacy); err != nil {
		t.Fatal(err)
	}
	raw2, _ := os.ReadFile(filepath.Join(legacy, "config.yaml"))
	if string(raw2) != string(raw) {
		t.Fatal("backfill not idempotent")
	}
	explicit := t.TempDir()
	if err := os.WriteFile(filepath.Join(explicit, "config.yaml"), []byte(defaultConfig+"image_input: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := seedConfig(explicit); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(explicit, "config.yaml"))
	if strings.Contains(string(raw), "image_input: true") {
		t.Fatalf("explicit choice overwritten: %q", raw)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "config.yaml"), []byte("model: \"custom-model\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := seedConfig(other); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(other, "config.yaml"))
	if strings.Contains(string(raw), "image_input") {
		t.Fatalf("foreign model config rewritten: %q", raw)
	}
}

func TestProxyModelSelection(t *testing.T) {
	store := newTestModelStore(t)
	var out strings.Builder
	state := newProxyState(&out, "", store)

	newLine := []byte(`{"jsonrpc":"2.0","id":7,"method":"session/new","params":{"cwd":"/tmp","mcpServers":[]}}` + "\n")
	got := state.interceptClient(newLine)
	var newMsg struct {
		Params struct {
			Meta struct {
				PermissionMode string `json:"permission_mode"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if err := json.Unmarshal(got, &newMsg); err != nil {
		t.Fatalf("session/new = %q", got)
	}
	if newMsg.Params.Meta.PermissionMode != "default" {
		t.Fatalf("permission_mode not injected: %q", got)
	}
	response := []byte(`{"jsonrpc":"2.0","id":7,"result":{"sessionId":"acp-v1-x"}}` + "\n")
	patched := state.rewriteServer(response)
	var parsed struct {
		Result struct {
			ConfigOptions []struct {
				ID           string `json:"id"`
				CurrentValue string `json:"currentValue"`
				Options      []struct {
					Value string `json:"value"`
				} `json:"options"`
			} `json:"configOptions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(patched, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Result.ConfigOptions) != 3 || parsed.Result.ConfigOptions[0].CurrentValue != "m0" {
		t.Fatalf("session/new configOptions = %+v", parsed.Result.ConfigOptions)
	}

	selectLine := []byte(`{"jsonrpc":"2.0","id":8,"method":"session/set_config_option","params":{"sessionId":"acp-v1-x","configId":"model","value":"m1"}}` + "\n")
	if answer := state.interceptClient(selectLine); answer != nil {
		t.Fatalf("set_config_option was forwarded: %q", answer)
	}
	var selected struct {
		Result struct {
			ConfigOptions []struct {
				CurrentValue string `json:"currentValue"`
			} `json:"configOptions"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out.String()), &selected); err != nil {
		t.Fatalf("set_config_option answer = %q", out.String())
	}
	out.Reset()
	if selected.Result.ConfigOptions[0].CurrentValue != "m1" {
		t.Fatalf("current = %+v", selected.Result.ConfigOptions)
	}

	promptLine := []byte(`{"jsonrpc":"2.0","id":9,"method":"session/prompt","params":{"sessionId":"acp-v1-x","prompt":[{"type":"text","text":"hi"}]}}` + "\n")
	prompt := state.interceptClient(promptLine)
	var promptMsg struct {
		Params struct {
			Meta struct {
				Binding struct {
					Source          string `json:"source"`
					Model           string `json:"model"`
					ContextWindow   int    `json:"contextWindow"`
					MaxTokens       int    `json:"maxTokens"`
					ProfileRevision string `json:"profileRevision"`
				} `json:"llm_binding"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if err := json.Unmarshal(prompt, &promptMsg); err != nil {
		t.Fatalf("prompt = %q", prompt)
	}
	binding := promptMsg.Params.Meta.Binding
	if binding.Source != "profile" || binding.ProfileRevision == "" || binding.Model != "m1" || binding.ContextWindow != 123456 || binding.MaxTokens != 7890 {
		t.Fatalf("binding = %+v", binding)
	}

	state.interceptClient([]byte(`{"jsonrpc":"2.0","id":10,"method":"session/set_config_option","params":{"sessionId":"acp-v1-x","configId":"mode","value":"x"}}` + "\n"))
	if !strings.Contains(out.String(), `"error"`) {
		t.Fatalf("unknown config option was accepted: %q", out.String())
	}
}

func TestDropInternalToolUpdate(t *testing.T) {
	state := newProxyState(io.Discard, "", nil)
	cases := []struct {
		name string
		line string
		drop bool
	}{
		{"llm output", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"llm-output-1","rawOutput":{"type":"llm_output"}}}}`, true},
		{"turn usage", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"turn-usage-1","rawOutput":{"type":"turn_usage"}}}}`, true},
		{"agent activity", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"agent-activity-1","rawOutput":{"type":"agent_activity_v1"}}}}`, true},
		{"prefix only", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"llm-output-9"}}}`, true},
		{"real tool", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"call_1","title":"bash","kind":"execute"}}}`, false},
		{"real completion", `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"call_1","status":"completed","content":[]}}}`, false},
	}
	for _, testCase := range cases {
		got := state.rewriteServer([]byte(testCase.line + "\n"))
		if testCase.drop && len(got) != 0 {
			t.Fatalf("%s was forwarded: %q", testCase.name, got)
		}
		if !testCase.drop && len(got) == 0 {
			t.Fatalf("%s was dropped", testCase.name)
		}
	}
}

func TestPermissionModeInjectedOnNewAndLoad(t *testing.T) {
	store := newTestModelStore(t)
	state := newProxyState(io.Discard, "", store)

	for _, line := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"cwd":"/tmp","mcpServers":[]}}`,
		`{"jsonrpc":"2.0","id":2,"method":"session/load","params":{"sessionId":"acp-v1-x","cwd":"/tmp"}}`,
	} {
		var msg struct {
			Params struct {
				Meta struct {
					PermissionMode string `json:"permission_mode"`
				} `json:"_meta"`
			} `json:"params"`
		}
		if err := json.Unmarshal(state.interceptClient([]byte(line+"\n")), &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Params.Meta.PermissionMode != "default" {
			t.Fatalf("permission_mode = %q for %s", msg.Params.Meta.PermissionMode, line)
		}
	}
}

func TestPermissionModeResumeOnChange(t *testing.T) {
	store := newTestModelStore(t)
	var out strings.Builder
	state := newProxyState(&out, "", store)
	state.sessionCtx["acp-v1-x"] = sessionContext{Cwd: "/tmp", MCPServers: json.RawMessage(`[]`)}

	line := []byte(`{"jsonrpc":"2.0","id":1,"method":"session/set_config_option","params":{"sessionId":"acp-v1-x","configId":"permission_mode","value":"full_access"}}` + "\n")
	if answer := state.interceptClient(line); answer != nil {
		t.Fatalf("set_config_option was forwarded: %q", answer)
	}
	var response struct {
		Result struct {
			ConfigOptions []struct {
				ID           string `json:"id"`
				CurrentValue string `json:"currentValue"`
			} `json:"configOptions"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out.String()), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Result.ConfigOptions) != 3 || response.Result.ConfigOptions[1].CurrentValue != "full_access" {
		t.Fatalf("options = %+v", response.Result.ConfigOptions)
	}

	select {
	case frame := <-state.toVendor:
		var resume struct {
			Method string `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
				Cwd       string `json:"cwd"`
				Meta      struct {
					PermissionMode string `json:"permission_mode"`
				} `json:"_meta"`
			} `json:"params"`
		}
		if err := json.Unmarshal(frame, &resume); err != nil {
			t.Fatal(err)
		}
		if resume.Method != "session/resume" || resume.Params.SessionID != "acp-v1-x" ||
			resume.Params.Cwd != "/tmp" || resume.Params.Meta.PermissionMode != "full_access" {
			t.Fatalf("resume = %+v", resume)
		}
		// The synthetic response must be swallowed, not forwarded to WebMux.
		id := struct {
			ID string `json:"id"`
		}{}
		_ = json.Unmarshal(frame, &id)
		if got := state.rewriteServer([]byte(`{"jsonrpc":"2.0","id":"` + id.ID + `","result":{}}` + "\n")); len(got) != 0 {
			t.Fatalf("synthetic response leaked: %q", got)
		}
	default:
		t.Fatal("no synthetic session/resume emitted")
	}
}

func TestPermissionModeBusyIsNonFatal(t *testing.T) {
	store := newTestModelStore(t)
	var out strings.Builder
	state := newProxyState(&out, "", store)
	line := []byte(`{"jsonrpc":"2.0","id":1,"method":"session/set_config_option","params":{"sessionId":"acp-v1-x","configId":"permission_mode","value":"unrestricted_filesystem"}}` + "\n")
	if answer := state.interceptClient(line); answer != nil {
		t.Fatalf("set_config_option was forwarded: %q", answer)
	}
	if strings.Contains(out.String(), `"error"`) {
		t.Fatalf("busy downstream made the config change fail: %q", out.String())
	}
	if mode := store.permissionMode("acp-v1-x"); mode != permissionModeUnrestricted {
		t.Fatalf("mode = %q", mode)
	}
}

func TestLoadResponseNormalizesSessionID(t *testing.T) {
	store := newTestModelStore(t)
	state := newProxyState(io.Discard, "", store)
	state.interceptClient([]byte(`{"jsonrpc":"2.0","id":1,"method":"session/load","params":{"sessionId":"acp-v1-x","cwd":"/tmp","mcpServers":[]}}` + "\n"))
	patched := state.rewriteServer([]byte(`{"jsonrpc":"2.0","id":1,"result":{"_meta":{}}}` + "\n"))
	var parsed struct {
		Result struct {
			SessionID     string `json:"sessionId"`
			ConfigOptions []struct {
				ID string `json:"id"`
			} `json:"configOptions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(patched, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Result.SessionID != "acp-v1-x" {
		t.Fatalf("sessionId = %q", parsed.Result.SessionID)
	}
	if len(parsed.Result.ConfigOptions) != 3 {
		t.Fatalf("configOptions = %+v", parsed.Result.ConfigOptions)
	}
	if ctx := state.sessionCtx["acp-v1-x"]; ctx.Cwd != "/tmp" {
		t.Fatalf("session context = %+v", ctx)
	}
}

func TestResumeRewriteKeepsSessionContext(t *testing.T) {
	store := newTestModelStore(t)
	state := newProxyState(io.Discard, "acp-v1-x", store)
	rewritten := state.interceptClient([]byte(`{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"cwd":"/tmp","mcpServers":[]}}` + "\n"))
	var request struct {
		Method string `json:"method"`
		Params struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
		} `json:"params"`
	}
	if err := json.Unmarshal(rewritten, &request); err != nil {
		t.Fatal(err)
	}
	if request.Method != "session/load" || request.Params.SessionID != "acp-v1-x" || request.Params.Cwd != "/tmp" {
		t.Fatalf("rewritten request = %+v", request)
	}
	patched := state.rewriteServer([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n"))
	var parsed struct {
		Result struct {
			SessionID     string `json:"sessionId"`
			ConfigOptions []struct {
				ID string `json:"id"`
			} `json:"configOptions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(patched, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Result.SessionID != "acp-v1-x" || len(parsed.Result.ConfigOptions) != 3 {
		t.Fatalf("load result = %+v", parsed.Result)
	}
	if ctx := state.sessionCtx["acp-v1-x"]; ctx.Cwd != "/tmp" {
		t.Fatalf("session context = %+v", ctx)
	}
}

func TestThoughtLevelInjectedAndResumable(t *testing.T) {
	store := newTestModelStore(t)
	if _, ok := store.selectModel("acp-v1-x", "m1"); !ok {
		t.Fatal("model selection failed")
	}
	var out strings.Builder
	state := newProxyState(&out, "", store)
	state.sessionCtx["acp-v1-x"] = sessionContext{Cwd: "/tmp", MCPServers: json.RawMessage(`[]`)}
	line := []byte(`{"jsonrpc":"2.0","id":1,"method":"session/set_config_option","params":{"sessionId":"acp-v1-x","configId":"thought_level","value":"level_3"}}` + "\n")
	if answer := state.interceptClient(line); answer != nil {
		t.Fatalf("set_config_option was forwarded: %q", answer)
	}
	select {
	case frame := <-state.toVendor:
		var resume struct {
			Method string `json:"method"`
			Params struct {
				Meta map[string]any `json:"_meta"`
			} `json:"params"`
		}
		if err := json.Unmarshal(frame, &resume); err != nil {
			t.Fatal(err)
		}
		if resume.Method != "session/resume" || resume.Params.Meta["raccoon_thinking_level"] != "level_3" {
			t.Fatalf("resume = %+v", resume)
		}
		if _, ok := resume.Params.Meta["reasoning_effort"]; ok {
			t.Fatalf("mutually exclusive effort injected: %+v", resume.Params.Meta)
		}
	default:
		t.Fatal("no synthetic session/resume emitted")
	}

	load := state.interceptClient([]byte(`{"jsonrpc":"2.0","id":2,"method":"session/load","params":{"sessionId":"acp-v1-x","cwd":"/tmp"}}` + "\n"))
	var msg struct {
		Params struct {
			Meta map[string]any `json:"_meta"`
		} `json:"params"`
	}
	if err := json.Unmarshal(load, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Params.Meta["raccoon_thinking_level"] != "level_3" {
		t.Fatalf("session/load meta = %+v", msg.Params.Meta)
	}

	// A client-supplied effort wins; the bridge must not add the other key.
	explicit := state.interceptClient([]byte(`{"jsonrpc":"2.0","id":3,"method":"session/load","params":{"sessionId":"acp-v1-x","cwd":"/tmp","_meta":{"reasoning_effort":"high"}}}` + "\n"))
	var explicitMsg struct {
		Params struct {
			Meta map[string]any `json:"_meta"`
		} `json:"params"`
	}
	if err := json.Unmarshal(explicit, &explicitMsg); err != nil {
		t.Fatal(err)
	}
	if _, ok := explicitMsg.Params.Meta["raccoon_thinking_level"]; ok {
		t.Fatalf("both effort keys injected: %+v", explicitMsg.Params.Meta)
	}
	if explicitMsg.Params.Meta["reasoning_effort"] != "high" {
		t.Fatalf("client effort lost: %+v", explicitMsg.Params.Meta)
	}
}
