package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeKernel struct {
	mode    string
	policy  string
	rules   []permissionRule
	white   []string
	todo    json.RawMessage
	diff    json.RawMessage
	calls   []string
	failOn  string
	aborted string
}

func newFakeKernel() *fakeKernel {
	return &fakeKernel{
		mode:   "sandbox",
		policy: "allow_all",
		rules: []permissionRule{
			{Permission: "websearch", Pattern: "*", Action: "allow"},
			{Permission: "external_directory_read", Pattern: "*", Action: "allow"},
			{Permission: "external_directory_write", Pattern: "*", Action: "allow"},
			{Permission: "dotfile", Pattern: "*", Action: "allow"},
			{Permission: "bash", Pattern: "ls *", Action: "allow"},
		},
		white: []string{"ls", "cat"},
		todo:  json.RawMessage(`[{"content":"write tests","status":"completed"}]`),
		diff:  json.RawMessage(`[{"file":"a.txt","additions":1}]`),
	}
}

func (f *fakeKernel) record(call string) error {
	f.calls = append(f.calls, call)
	if f.failOn == call {
		return errors.New("kernel refused " + call)
	}
	return nil
}

func (f *fakeKernel) waitReady() error { return nil }

func (f *fakeKernel) bashMode() (string, error) { return f.mode, nil }

func (f *fakeKernel) setBashMode(mode string) error {
	f.mode = mode
	return f.record("bash:" + mode)
}

func (f *fakeKernel) networkPolicy() (string, error) { return f.policy, nil }

func (f *fakeKernel) setNetworkPolicy(policy string) error {
	f.policy = policy
	return f.record("net:" + policy)
}

func (f *fakeKernel) permissions() ([]permissionRule, error) {
	return append([]permissionRule(nil), f.rules...), nil
}

func (f *fakeKernel) setPermission(permission, action string) error {
	for i := range f.rules {
		if f.rules[i].Permission == permission && f.rules[i].Pattern == "*" {
			f.rules[i].Action = action
			return f.record("perm:" + permission + ":" + action)
		}
	}
	f.rules = append(f.rules, permissionRule{Permission: permission, Pattern: "*", Action: action})
	return f.record("perm:" + permission + ":" + action)
}

func (f *fakeKernel) whitelist() ([]string, error) {
	return append([]string(nil), f.white...), nil
}

func (f *fakeKernel) setWhitelist(commands []string) error {
	f.white = append([]string(nil), commands...)
	return f.record("white:" + strings.Join(commands, ","))
}

func (f *fakeKernel) abortSession(id string) error {
	f.aborted = id
	return f.record("abort:" + id)
}

func (f *fakeKernel) summarizeSession(id string) error {
	return f.record("summarize:" + id)
}

func (f *fakeKernel) sessionTodo(id string) (json.RawMessage, error) {
	return f.todo, f.record("todo:" + id)
}

func (f *fakeKernel) sessionDiff(id string) (json.RawMessage, error) {
	return f.diff, f.record("diff:" + id)
}

type memStore struct {
	values map[string]prefs
	saves  int
}

func newMemStore() *memStore {
	return &memStore{values: map[string]prefs{}}
}

func (m *memStore) load(sessionID string) (prefs, bool) {
	p, ok := m.values[sessionID]
	return p, ok
}

func (m *memStore) save(sessionID string, p prefs) error {
	if m.values == nil {
		m.values = map[string]prefs{}
	}
	m.values[sessionID] = p
	m.saves++
	return nil
}

type harness struct {
	state  *proxyState
	kernel *fakeKernel
	store  *memStore
	out    *bytes.Buffer
}

func newHarness() *harness {
	out := &bytes.Buffer{}
	k := newFakeKernel()
	st := newMemStore()
	return &harness{state: newProxyState(out, k, st), kernel: k, store: st, out: out}
}

func (h *harness) frames(t *testing.T) []map[string]json.RawMessage {
	t.Helper()
	var out []map[string]json.RawMessage
	for _, line := range strings.Split(strings.TrimSpace(h.out.String()), "\n") {
		if line == "" {
			continue
		}
		var frame map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			t.Fatalf("frame %q: %v", line, err)
		}
		out = append(out, frame)
	}
	return out
}

func (h *harness) lastFrame(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	frames := h.frames(t)
	if len(frames) == 0 {
		t.Fatal("no frame written")
	}
	return frames[len(frames)-1]
}

func (h *harness) openSession(t *testing.T, method, sessionID, requestID string) {
	t.Helper()
	params := `{"cwd":"/work"}`
	if sessionID != "" {
		params = `{"sessionId":"` + sessionID + `","cwd":"/work"}`
	}
	request := `{"jsonrpc":"2.0","id":` + requestID + `,"method":"` + method + `","params":` + params + `}`
	if got := string(h.state.interceptClient([]byte(request))); got != request {
		t.Fatalf("session request rewritten: %q", got)
	}
	response := `{"jsonrpc":"2.0","id":` + requestID + `,"result":{"sessionId":"` + sessionID + `","models":{"currentModelId":"p/m"},"configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"p/m","options":[{"value":"p/m","name":"m"}]},{"id":"mode","name":"Session Mode","category":"mode","type":"select","currentValue":"build","options":[{"value":"build","name":"build"}]}]}}`
	rewritten := h.state.rewriteServer([]byte(response + "\n"))
	if len(rewritten) == 0 {
		t.Fatalf("%s response dropped", method)
	}
	h.out.Write(rewritten)
}

func sessionID(t *testing.T, frame map[string]json.RawMessage) string {
	t.Helper()
	var result struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(frame["result"], &result); err != nil {
		t.Fatalf("result: %v", err)
	}
	return result.SessionID
}

func configOptions(t *testing.T, result json.RawMessage) map[string]struct {
	Current string   `json:"currentValue"`
	Values  []string `json:"-"`
	Raw     []struct {
		Value string `json:"value"`
	} `json:"options"`
} {
	t.Helper()
	var decoded struct {
		ConfigOptions []struct {
			ID           string `json:"id"`
			Type         string `json:"type"`
			CurrentValue string `json:"currentValue"`
			Options      []struct {
				Value string `json:"value"`
			} `json:"options"`
		} `json:"configOptions"`
	}
	if err := json.Unmarshal(result, &decoded); err != nil {
		t.Fatalf("configOptions: %v", err)
	}
	out := map[string]struct {
		Current string   `json:"currentValue"`
		Values  []string `json:"-"`
		Raw     []struct {
			Value string `json:"value"`
		} `json:"options"`
	}{}
	for _, option := range decoded.ConfigOptions {
		entry := struct {
			Current string   `json:"currentValue"`
			Values  []string `json:"-"`
			Raw     []struct {
				Value string `json:"value"`
			} `json:"options"`
		}{Current: option.CurrentValue, Raw: option.Options}
		for _, value := range option.Options {
			entry.Values = append(entry.Values, value.Value)
		}
		out[option.ID] = entry
	}
	return out
}

func TestSessionNewAddsOptions(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")

	frame := h.lastFrame(t)
	if sessionID(t, frame) != "ses_1" {
		t.Fatalf("session id = %q", sessionID(t, frame))
	}
	options := configOptions(t, frame["result"])
	for _, id := range []string{"model", "mode", "bash_mode", "sandbox_net", "perm_external_directory_read", "perm_external_directory_write", "perm_dotfile", "perm_websearch"} {
		if _, ok := options[id]; !ok {
			t.Fatalf("option %q missing from %v", id, options)
		}
	}
	if options["bash_mode"].Current != "sandbox" {
		t.Fatalf("bash mode = %q", options["bash_mode"].Current)
	}
	if options["sandbox_net"].Current != "allow_all" {
		t.Fatalf("network = %q", options["sandbox_net"].Current)
	}
	if strings.Join(options["bash_mode"].Values, ",") != "sandbox,always_ask,always_allow" {
		t.Fatalf("bash mode values = %v", options["bash_mode"].Values)
	}
	if _, ok := h.store.load("ses_1"); !ok {
		t.Fatal("no snapshot saved for new session")
	}
}

func TestSessionLoadRestoresSnapshot(t *testing.T) {
	h := newHarness()
	snapshot := defaultPrefs()
	snapshot.BashMode = "always_allow"
	snapshot.Network = "deny_all"
	snapshot.Permissions["websearch"] = "deny"
	h.store.save("ses_1", snapshot)

	h.openSession(t, "session/load", "ses_1", "2")

	frame := h.lastFrame(t)
	options := configOptions(t, frame["result"])
	if options["bash_mode"].Current != "always_allow" {
		t.Fatalf("bash mode = %q", options["bash_mode"].Current)
	}
	if options["sandbox_net"].Current != "deny_all" {
		t.Fatalf("network = %q", options["sandbox_net"].Current)
	}
	if options["perm_websearch"].Current != "deny" {
		t.Fatalf("websearch = %q", options["perm_websearch"].Current)
	}
	if h.kernel.mode != "always_allow" || h.kernel.policy != "deny_all" {
		t.Fatalf("kernel not restored: %q %q", h.kernel.mode, h.kernel.policy)
	}
}

func TestSetConfigOptionOwned(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	request := `{"jsonrpc":"2.0","id":"7","method":"session/set_config_option","params":{"sessionId":"ses_1","configId":"bash_mode","value":"always_ask"}}`
	if got := h.state.interceptClient([]byte(request)); got != nil {
		t.Fatalf("set_config_option forwarded: %q", got)
	}
	if h.kernel.mode != "always_ask" {
		t.Fatalf("kernel bash mode = %q", h.kernel.mode)
	}
	options := configOptions(t, h.lastFrame(t)["result"])
	if options["bash_mode"].Current != "always_ask" {
		t.Fatalf("answered bash mode = %q", options["bash_mode"].Current)
	}
	if _, ok := options["model"]; !ok {
		t.Fatal("vendor options dropped from the answer")
	}
	snapshot, _ := h.store.load("ses_1")
	if snapshot.BashMode != "always_ask" {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

func TestSetConfigOptionVendor(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")

	request := `{"jsonrpc":"2.0","id":"8","method":"session/set_config_option","params":{"sessionId":"ses_1","configId":"model","value":"p/m"}}`
	if got := h.state.interceptClient([]byte(request)); string(got) != request {
		t.Fatalf("vendor option not forwarded: %q", got)
	}
}

func TestSetConfigOptionRejectsUnknownValue(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	request := `{"jsonrpc":"2.0","id":"9","method":"session/set_config_option","params":{"sessionId":"ses_1","configId":"sandbox_net","value":"whatever"}}`
	if got := h.state.interceptClient([]byte(request)); got != nil {
		t.Fatalf("invalid value forwarded: %q", got)
	}
	frame := h.lastFrame(t)
	if _, ok := frame["error"]; !ok {
		t.Fatalf("no error answer: %v", frame)
	}
	if h.kernel.policy != "allow_all" {
		t.Fatalf("kernel changed to %q", h.kernel.policy)
	}
}

func TestAvailableCommandsMerged(t *testing.T) {
	h := newHarness()
	notification := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_1","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"init","description":"init"}]}}}`
	got := string(h.state.rewriteServer([]byte(notification + "\n")))
	if got == "" || got == notification+"\n" {
		t.Fatal("commands were not merged")
	}
	var frame struct {
		Params struct {
			Update struct {
				Commands []struct {
					Name string `json:"name"`
				} `json:"availableCommands"`
			} `json:"update"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(got), &frame); err != nil {
		t.Fatalf("merged notification: %v", err)
	}
	names := map[string]bool{}
	for _, command := range frame.Params.Update.Commands {
		names[command.Name] = true
	}
	if !names["init"] || !names["status"] || !names["whitelist"] || !names["session"] {
		t.Fatalf("merged commands = %v", names)
	}
}

func TestCommandPrompt(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	prompt := `{"jsonrpc":"2.0","id":"10","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/status"}]}}`
	if got := h.state.interceptClient([]byte(prompt)); got != nil {
		t.Fatalf("command forwarded: %q", got)
	}
	frames := h.frames(t)
	if len(frames) != 2 {
		t.Fatalf("frames = %d", len(frames))
	}
	text := string(frames[0]["params"])
	if !strings.Contains(text, "bash mode: sandbox") || !strings.Contains(text, "whitelist: ls, cat") {
		t.Fatalf("status text = %s", text)
	}
	if string(frames[1]["result"]) != `{"stopReason":"end_turn"}` {
		t.Fatalf("prompt answer = %s", frames[1]["result"])
	}
}

func TestUnknownPromptForwarded(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	prompt := `{"jsonrpc":"2.0","id":"11","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/init"}]}}`
	if got := h.state.interceptClient([]byte(prompt)); string(got) != prompt {
		t.Fatalf("unknown command not forwarded: %q", got)
	}
}

func TestWhitelistCommand(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	prompt := func(id, text string) {
		request := `{"jsonrpc":"2.0","id":"` + id + `","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"` + text + `"}]}}`
		h.state.interceptClient([]byte(request))
	}
	prompt("12", "/whitelist add jq")
	if strings.Join(h.kernel.white, ",") != "ls,cat,jq" {
		t.Fatalf("after add = %v", h.kernel.white)
	}
	prompt("13", "/whitelist remove ls")
	if strings.Join(h.kernel.white, ",") != "cat,jq" {
		t.Fatalf("after remove = %v", h.kernel.white)
	}
	prompt("14", "/whitelist clear")
	if len(h.kernel.white) != 0 {
		t.Fatalf("after clear = %v", h.kernel.white)
	}
}

func TestSessionCommand(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	request := `{"jsonrpc":"2.0","id":"15","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/session abort"}]}}`
	h.state.interceptClient([]byte(request))
	if h.kernel.aborted != "ses_1" {
		t.Fatalf("aborted = %q", h.kernel.aborted)
	}
}

func TestCommandReportsKernelFailure(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()
	h.kernel.failOn = "abort:ses_1"

	request := `{"jsonrpc":"2.0","id":"16","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/session abort"}]}}`
	h.state.interceptClient([]byte(request))
	frames := h.frames(t)
	if len(frames) != 2 {
		t.Fatalf("frames = %d", len(frames))
	}
	text := string(frames[0]["params"])
	if !strings.Contains(text, "kernel refused") {
		t.Fatalf("failure not reported: %s", text)
	}
}

func TestWhitelistRestoredOnLoad(t *testing.T) {
	h := newHarness()
	snapshot := defaultPrefs()
	snapshot.Whitelist = []string{"jq", "rg"}
	if err := h.store.save("ses_1", snapshot); err != nil {
		t.Fatalf("save: %v", err)
	}
	h.kernel.white = []string{"ls", "cat"}

	h.openSession(t, "session/load", "ses_1", "20")

	if strings.Join(h.kernel.white, ",") != "jq,rg" {
		t.Fatalf("whitelist not restored: %v", h.kernel.white)
	}
}

func TestCommandEmitsConfigUpdate(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	request := `{"jsonrpc":"2.0","id":"21","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/bash-mode always_ask"}]}}`
	if got := h.state.interceptClient([]byte(request)); got != nil {
		t.Fatalf("command forwarded: %q", got)
	}
	frames := h.frames(t)
	if len(frames) != 3 {
		t.Fatalf("frames = %d, want text, config update, answer", len(frames))
	}
	var update struct {
		Update struct {
			Kind          string `json:"sessionUpdate"`
			ConfigOptions []struct {
				ID           string `json:"id"`
				CurrentValue string `json:"currentValue"`
			} `json:"configOptions"`
		} `json:"update"`
	}
	var found bool
	for _, frame := range frames {
		if json.Unmarshal(frame["params"], &update) != nil {
			continue
		}
		if update.Update.Kind != "config_option_update" {
			continue
		}
		for _, option := range update.Update.ConfigOptions {
			if option.ID == "bash_mode" {
				found = true
				if option.CurrentValue != "always_ask" {
					t.Fatalf("announced bash mode = %q", option.CurrentValue)
				}
			}
		}
	}
	if !found {
		t.Fatal("no config_option_update announced the new value")
	}
}

func TestVendorConfigAnswerKeepsProxyOptions(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")

	request := `{"jsonrpc":"2.0","id":"30","method":"session/set_config_option","params":{"sessionId":"ses_1","configId":"model","value":"p/m"}}`
	if got := h.state.interceptClient([]byte(request)); string(got) != request {
		t.Fatalf("vendor option not forwarded: %q", got)
	}
	answer := `{"jsonrpc":"2.0","id":"30","result":{"configOptions":[{"id":"model","currentValue":"p/m","type":"select","options":[]}]}}`
	rewritten := h.state.rewriteServer([]byte(answer + "\n"))
	if len(rewritten) == 0 {
		t.Fatal("vendor answer dropped")
	}
	var frame map[string]json.RawMessage
	if err := json.Unmarshal(rewritten, &frame); err != nil {
		t.Fatalf("rewritten answer: %v", err)
	}
	options := configOptions(t, frame["result"])
	if options["model"].Current != "p/m" {
		t.Fatalf("vendor value = %q", options["model"].Current)
	}
	for _, id := range []string{"bash_mode", "sandbox_net", "perm_websearch"} {
		if _, ok := options[id]; !ok {
			t.Fatalf("proxy option %q dropped from the vendor answer", id)
		}
	}
}

func TestVendorConfigNotificationKeepsProxyOptions(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")

	notification := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_1","update":{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"p/other","type":"select","options":[]}]}}}`
	rewritten := h.state.rewriteServer([]byte(notification + "\n"))
	if len(rewritten) == 0 {
		t.Fatal("notification dropped")
	}
	var frame struct {
		Params struct {
			Update struct {
				ConfigOptions []struct {
					ID string `json:"id"`
				} `json:"configOptions"`
			} `json:"update"`
		} `json:"params"`
	}
	if err := json.Unmarshal(rewritten, &frame); err != nil {
		t.Fatalf("rewritten notification: %v", err)
	}
	seen := map[string]bool{}
	for _, option := range frame.Params.Update.ConfigOptions {
		seen[option.ID] = true
	}
	if !seen["model"] || !seen["bash_mode"] {
		t.Fatalf("options = %v", seen)
	}
}

func TestMergeOptionsReplacesInPlace(t *testing.T) {
	vendor := json.RawMessage(`[{"id":"model","currentValue":"p/m","type":"select","options":[]},{"id":"bash_mode","currentValue":"always_allow","type":"select","options":[]}]`)
	ours := defaultPrefs().options()
	merged, err := mergeOptions(vendor, ours)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	var list []struct {
		ID    string `json:"id"`
		Index int    `json:"-"`
	}
	if err := json.Unmarshal(merged, &list); err != nil {
		t.Fatalf("merged: %v", err)
	}
	if list[0].ID != "model" || list[1].ID != "bash_mode" {
		t.Fatalf("order = %v", list)
	}
	seen := map[string]int{}
	for _, item := range list {
		seen[item.ID]++
	}
	if seen["bash_mode"] != 1 {
		t.Fatalf("bash_mode appears %d times", seen["bash_mode"])
	}
}
