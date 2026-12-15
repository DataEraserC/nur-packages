package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

var vendorNetworkPolicies = map[string]bool{
	"deny_all":  true,
	"allow_all": true,
	"custom":    true,
}

type fakeKernel struct {
	mode     string
	policy   string
	rules    []permissionRule
	white    []string
	todo     json.RawMessage
	diff     json.RawMessage
	calls    []string
	failOn   string
	aborted  string
	notReady bool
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

func (f *fakeKernel) waitReady() error {
	if f.notReady {
		return errors.New("kernel not ready")
	}
	return nil
}

func (f *fakeKernel) bashMode() (string, error) { return f.mode, nil }

func (f *fakeKernel) setBashMode(mode string) error {
	f.mode = mode
	return f.record("bash:" + mode)
}

func (f *fakeKernel) networkPolicy() (string, error) { return f.policy, nil }

func (f *fakeKernel) setNetworkPolicy(policy string) error {
	if err := f.record("net:" + policy); err != nil {
		return err
	}
	if !vendorNetworkPolicies[policy] {
		return errors.New("sandbox daemon rejected network policy " + policy)
	}
	f.policy = policy
	return nil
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

func driveSession(t *testing.T, state *proxyState, out *bytes.Buffer, method, sessionID, requestID string) {
	t.Helper()
	params := `{"cwd":"/work"}`
	if sessionID != "" {
		params = `{"sessionId":"` + sessionID + `","cwd":"/work"}`
	}
	request := `{"jsonrpc":"2.0","id":` + requestID + `,"method":"` + method + `","params":` + params + `}`
	if got := string(state.interceptClient([]byte(request))); got != request {
		t.Fatalf("session request rewritten: %q", got)
	}
	response := `{"jsonrpc":"2.0","id":` + requestID + `,"result":{"sessionId":"` + sessionID + `","models":{"currentModelId":"p/m"},"configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"p/m","options":[{"value":"p/m","name":"m"}]},{"id":"mode","name":"Session Mode","category":"mode","type":"select","currentValue":"build","options":[{"value":"build","name":"build"}]}]}}`
	rewritten := state.rewriteServer([]byte(response + "\n"))
	if len(rewritten) == 0 {
		t.Fatalf("%s response dropped", method)
	}
	out.Write(rewritten)
}

func (h *harness) openSession(t *testing.T, method, sessionID, requestID string) {
	t.Helper()
	driveSession(t, h.state, h.out, method, sessionID, requestID)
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

func TestSandboxNetChoicesAreVendorSupported(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	options := configOptions(t, h.lastFrame(t)["result"])
	values := options["sandbox_net"].Values
	if len(values) == 0 {
		t.Fatal("sandbox_net has no choices")
	}
	seen := map[string]bool{}
	for _, value := range values {
		if !vendorNetworkPolicies[value] {
			t.Fatalf("sandbox_net choice %q is not vendor supported", value)
		}
		if value == "allow_loopback" {
			t.Fatal("sandbox_net still exposes allow_loopback")
		}
		seen[value] = true
	}
	for value := range vendorNetworkPolicies {
		if !seen[value] {
			t.Fatalf("sandbox_net choices %v missing vendor policy %q", values, value)
		}
	}
	if !contains(values, options["sandbox_net"].Current) {
		t.Fatalf("current %q not in choices %v", options["sandbox_net"].Current, values)
	}
}

func TestCustomNetworkPolicyIsConsistent(t *testing.T) {
	h := newHarness()
	h.kernel.policy = "custom"
	h.openSession(t, "session/new", "ses_1", "1")
	options := configOptions(t, h.lastFrame(t)["result"])
	if options["sandbox_net"].Current != "custom" {
		t.Fatalf("network current = %q", options["sandbox_net"].Current)
	}
	if !contains(options["sandbox_net"].Values, options["sandbox_net"].Current) {
		t.Fatalf("current %q not in choices %v", options["sandbox_net"].Current, options["sandbox_net"].Values)
	}
	snapshot, ok := h.store.load("ses_1")
	if !ok || snapshot.Network != "custom" {
		t.Fatalf("snapshot = %+v ok=%v", snapshot, ok)
	}

	h2 := newHarness()
	h2.openSession(t, "session/new", "ses_2", "2")
	h2.out.Reset()
	request := `{"jsonrpc":"2.0","id":"31","method":"session/set_config_option","params":{"sessionId":"ses_2","configId":"sandbox_net","value":"custom"}}`
	if got := h2.state.interceptClient([]byte(request)); got != nil {
		t.Fatalf("custom value forwarded: %q", got)
	}
	frame := h2.lastFrame(t)
	if _, ok := frame["error"]; ok {
		t.Fatalf("custom rejected: %v", frame)
	}
	options = configOptions(t, frame["result"])
	if options["sandbox_net"].Current != "custom" {
		t.Fatalf("answered network = %q", options["sandbox_net"].Current)
	}
	if h2.kernel.policy != "custom" {
		t.Fatalf("kernel policy = %q", h2.kernel.policy)
	}

	snapshot = defaultPrefs()
	snapshot.Network = "custom"
	if err := h2.store.save("ses_3", snapshot); err != nil {
		t.Fatalf("save: %v", err)
	}
	h2.kernel.policy = "deny_all"
	h2.openSession(t, "session/load", "ses_3", "3")
	if h2.kernel.policy != "custom" {
		t.Fatalf("restored policy = %q", h2.kernel.policy)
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
	for _, value := range []string{"whatever", "allow_loopback"} {
		t.Run(value, func(t *testing.T) {
			h := newHarness()
			h.openSession(t, "session/new", "ses_1", "1")
			h.out.Reset()
			h.kernel.calls = nil

			request := `{"jsonrpc":"2.0","id":"9","method":"session/set_config_option","params":{"sessionId":"ses_1","configId":"sandbox_net","value":"` + value + `"}}`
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
			for _, call := range h.kernel.calls {
				if strings.HasPrefix(call, "net:") {
					t.Fatalf("invalid policy reached kernel: %v", h.kernel.calls)
				}
			}
		})
	}
}

func TestNetworkCommandRejectsAllowLoopback(t *testing.T) {
	h := newHarness()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()
	h.kernel.calls = nil

	request := `{"jsonrpc":"2.0","id":"41","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/network allow_loopback"}]}}`
	if got := h.state.interceptClient([]byte(request)); got != nil {
		t.Fatalf("command forwarded: %q", got)
	}
	text := string(h.frames(t)[0]["params"])
	if !strings.Contains(text, "error:") {
		t.Fatalf("invalid policy not rejected: %s", text)
	}
	for _, call := range h.kernel.calls {
		if strings.HasPrefix(call, "net:") {
			t.Fatalf("invalid policy reached kernel: %v", h.kernel.calls)
		}
	}
	if h.kernel.policy != "allow_all" {
		t.Fatalf("kernel policy = %q", h.kernel.policy)
	}
	if strings.Contains(helpText(), "allow_loopback") {
		t.Fatal("help still mentions allow_loopback")
	}

	h.out.Reset()
	usageRequest := `{"jsonrpc":"2.0","id":"42","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/network"}]}}`
	h.state.interceptClient([]byte(usageRequest))
	usage := string(h.frames(t)[0]["params"])
	if strings.Contains(usage, "allow_loopback") {
		t.Fatalf("usage still mentions allow_loopback: %s", usage)
	}
	if !strings.Contains(usage, "allow_all|deny_all|custom") {
		t.Fatalf("usage = %s", usage)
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

type httpHarness struct {
	state *proxyState
	store *memStore
	out   *bytes.Buffer

	mu          sync.Mutex
	mode        string
	policy      string
	rules       []permissionRule
	white       []string
	whiteBodies []string
}

func newHTTPHarness(t *testing.T) *httpHarness {
	t.Helper()
	h := &httpHarness{
		out:    &bytes.Buffer{},
		store:  newMemStore(),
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
	}
	server := httptest.NewServer(http.HandlerFunc(h.handle))
	t.Cleanup(server.Close)
	h.state = newProxyState(h.out, newKernel(server.URL), h.store)
	return h
}

func (h *httpHarness) handle(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/permission/bash/mode":
		_ = json.NewEncoder(w).Encode(map[string]string{"mode": h.mode})
	case r.Method == http.MethodPost && r.URL.Path == "/permission/bash/mode":
		var body struct {
			Mode string `json:"mode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		h.mode = body.Mode
	case r.Method == http.MethodGet && r.URL.Path == "/sandbox/network-policy":
		_ = json.NewEncoder(w).Encode(map[string]string{"policy": h.policy})
	case r.Method == http.MethodPost && r.URL.Path == "/sandbox/network-policy":
		var body struct {
			NetworkPolicy string `json:"networkPolicy"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !vendorNetworkPolicies[body.NetworkPolicy] {
			http.Error(w, "unsupported network policy", http.StatusBadRequest)
			return
		}
		h.policy = body.NetworkPolicy
	case r.Method == http.MethodGet && r.URL.Path == "/permission/global":
		_ = json.NewEncoder(w).Encode(h.rules)
	case r.Method == http.MethodPut && r.URL.Path == "/permission/global":
		var rules []permissionRule
		_ = json.NewDecoder(r.Body).Decode(&rules)
		h.rules = rules
	case r.Method == http.MethodGet && r.URL.Path == "/whitelist/global/white-list":
		_ = json.NewEncoder(w).Encode(map[string]any{"white_list": h.white})
	case r.Method == http.MethodPost && r.URL.Path == "/whitelist/global/white-list":
		raw, _ := io.ReadAll(r.Body)
		h.whiteBodies = append(h.whiteBodies, string(raw))
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || len(fields["white_list"]) == 0 || fields["white_list"][0] != '[' {
			http.Error(w, "white_list must be an array", http.StatusBadRequest)
			return
		}
		var body struct {
			WhiteList []string `json:"white_list"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		h.white = append([]string{}, body.WhiteList...)
	default:
		http.NotFound(w, r)
	}
}

func (h *httpHarness) openSession(t *testing.T, method, sessionID, requestID string) {
	t.Helper()
	driveSession(t, h.state, h.out, method, sessionID, requestID)
}

func (h *httpHarness) lastWhitelistBody(t *testing.T) string {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.whiteBodies) == 0 {
		t.Fatal("no whitelist POST sent")
	}
	return h.whiteBodies[len(h.whiteBodies)-1]
}

func assertEmptyWhitelistBody(t *testing.T, raw string) {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("whitelist body %q: %v", raw, err)
	}
	if got := string(body["white_list"]); got != "[]" {
		t.Fatalf("white_list = %s, want [] (body %s)", got, raw)
	}
	if !strings.Contains(raw, `"white_list":[]`) {
		t.Fatalf("raw body %s does not contain \"white_list\":[]", raw)
	}
	if string(body["action"]) != `"modify"` {
		t.Fatalf("action = %s, want modify", body["action"])
	}
}

func TestWhitelistClearSendsEmptyArray(t *testing.T) {
	h := newHTTPHarness(t)
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	request := `{"jsonrpc":"2.0","id":"40","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/whitelist clear"}]}}`
	if got := h.state.interceptClient([]byte(request)); got != nil {
		t.Fatalf("command forwarded: %q", got)
	}
	assertEmptyWhitelistBody(t, h.lastWhitelistBody(t))
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.white) != 0 {
		t.Fatalf("kernel whitelist = %v", h.white)
	}
}

func TestWhitelistRemoveLastSendsEmptyArray(t *testing.T) {
	h := newHTTPHarness(t)
	h.mu.Lock()
	h.white = []string{"ls"}
	h.mu.Unlock()
	h.openSession(t, "session/new", "ses_1", "1")
	h.out.Reset()

	request := `{"jsonrpc":"2.0","id":"41","method":"session/prompt","params":{"sessionId":"ses_1","prompt":[{"type":"text","text":"/whitelist remove ls"}]}}`
	if got := h.state.interceptClient([]byte(request)); got != nil {
		t.Fatalf("command forwarded: %q", got)
	}
	assertEmptyWhitelistBody(t, h.lastWhitelistBody(t))
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.white) != 0 {
		t.Fatalf("kernel whitelist = %v", h.white)
	}
}

func TestWhitelistEmptySnapshotLoadSendsEmptyArray(t *testing.T) {
	for name, commands := range map[string][]string{"nil": nil, "empty": []string{}} {
		t.Run(name, func(t *testing.T) {
			h := newHTTPHarness(t)
			snapshot := defaultPrefs()
			snapshot.Network = "allow_all"
			snapshot.Whitelist = commands
			if err := h.store.save("ses_1", snapshot); err != nil {
				t.Fatalf("save: %v", err)
			}
			h.openSession(t, "session/load", "ses_1", "1")
			assertEmptyWhitelistBody(t, h.lastWhitelistBody(t))
		})
	}
}

type optionView struct {
	Current string
	Values  []string
}

func decodeOptionList(t *testing.T, raw json.RawMessage) map[string]optionView {
	t.Helper()
	var list []struct {
		ID           string `json:"id"`
		CurrentValue string `json:"currentValue"`
		Options      []struct {
			Value string `json:"value"`
		} `json:"options"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("configOptions %s: %v", raw, err)
	}
	out := map[string]optionView{}
	for _, item := range list {
		view := optionView{Current: item.CurrentValue}
		for _, choice := range item.Options {
			view.Values = append(view.Values, choice.Value)
		}
		out[item.ID] = view
	}
	return out
}

func resultConfigOptions(t *testing.T, result json.RawMessage) map[string]optionView {
	t.Helper()
	var payload struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	if err := json.Unmarshal(result, &payload); err != nil {
		t.Fatalf("result %s: %v", result, err)
	}
	return decodeOptionList(t, payload.ConfigOptions)
}

func notificationConfigOptions(t *testing.T, line []byte) map[string]optionView {
	t.Helper()
	var payload struct {
		Params struct {
			Update struct {
				ConfigOptions json.RawMessage `json:"configOptions"`
			} `json:"update"`
		} `json:"params"`
	}
	if err := json.Unmarshal(line, &payload); err != nil {
		t.Fatalf("notification %s: %v", line, err)
	}
	return decodeOptionList(t, payload.Params.Update.ConfigOptions)
}

func assertFallbackNetwork(t *testing.T, options map[string]optionView) {
	t.Helper()
	net, ok := options["sandbox_net"]
	if !ok {
		t.Fatalf("sandbox_net missing from %v", options)
	}
	want := defaultPrefs().Network
	if net.Current != want {
		t.Fatalf("sandbox_net currentValue = %q, want fallback %q", net.Current, want)
	}
	if !validNetworkPolicy(net.Current) {
		t.Fatalf("sandbox_net currentValue %q is not vendor supported", net.Current)
	}
	if !contains(net.Values, net.Current) {
		t.Fatalf("sandbox_net currentValue %q not in choices %v", net.Current, net.Values)
	}
}

func assertNoUnsupportedNetworkCall(t *testing.T, calls []string) {
	t.Helper()
	for _, call := range calls {
		if !strings.HasPrefix(call, "net:") {
			continue
		}
		if policy := strings.TrimPrefix(call, "net:"); !validNetworkPolicy(policy) {
			t.Fatalf("kernel received unsupported network policy %q: %v", policy, calls)
		}
	}
}

func TestLegacyLoopbackSnapshotLoadResumeUsesFallback(t *testing.T) {
	for _, method := range []string{"session/load", "session/resume"} {
		t.Run(method, func(t *testing.T) {
			h := newHarness()
			snapshot := defaultPrefs()
			snapshot.BashMode = "always_ask"
			snapshot.Network = "allow_loopback"
			snapshot.Permissions["websearch"] = "deny"
			if err := h.store.save("ses_1", snapshot); err != nil {
				t.Fatalf("save: %v", err)
			}
			h.kernel.policy = "allow_all"
			h.kernel.calls = nil

			h.openSession(t, method, "ses_1", "2")

			options := resultConfigOptions(t, h.lastFrame(t)["result"])
			for _, id := range []string{"model", "mode", "bash_mode", "sandbox_net", "perm_websearch"} {
				if _, ok := options[id]; !ok {
					t.Fatalf("option %q missing after %s: %v", id, method, options)
				}
			}
			assertFallbackNetwork(t, options)
			if options["bash_mode"].Current != "always_ask" {
				t.Fatalf("bash mode = %q", options["bash_mode"].Current)
			}
			if options["perm_websearch"].Current != "deny" {
				t.Fatalf("websearch = %q", options["perm_websearch"].Current)
			}
			if h.kernel.mode != "always_ask" || h.kernel.policy != defaultPrefs().Network {
				t.Fatalf("kernel not restored with fallback: %q %q", h.kernel.mode, h.kernel.policy)
			}
			assertNoUnsupportedNetworkCall(t, h.kernel.calls)
			if !contains(h.kernel.calls, "net:"+defaultPrefs().Network) {
				t.Fatalf("kernel did not receive fallback policy: %v", h.kernel.calls)
			}
		})
	}
}

func TestConfigOptionUpdateNormalizesLegacySnapshot(t *testing.T) {
	h := newHarness()
	snapshot := defaultPrefs()
	snapshot.Network = "allow_loopback"
	if err := h.store.save("ses_1", snapshot); err != nil {
		t.Fatalf("save: %v", err)
	}
	notification := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_1","update":{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"p/other","type":"select","options":[]}]}}}`
	rewritten := h.state.rewriteServer([]byte(notification + "\n"))
	if string(rewritten) == notification+"\n" {
		t.Fatal("config_option_update was not merged")
	}
	options := notificationConfigOptions(t, rewritten)
	if options["model"].Current != "p/other" {
		t.Fatalf("vendor option lost: %v", options)
	}
	if _, ok := options["bash_mode"]; !ok {
		t.Fatalf("proxy options missing: %v", options)
	}
	assertFallbackNetwork(t, options)
}

func TestLegacyLoopbackSnapshotKernelNotReady(t *testing.T) {
	for _, method := range []string{"session/load", "session/resume"} {
		t.Run(method, func(t *testing.T) {
			h := newHarness()
			h.kernel.notReady = true
			snapshot := defaultPrefs()
			snapshot.Network = "allow_loopback"
			if err := h.store.save("ses_1", snapshot); err != nil {
				t.Fatalf("save: %v", err)
			}

			h.openSession(t, method, "ses_1", "3")

			options := resultConfigOptions(t, h.lastFrame(t)["result"])
			if _, ok := options["bash_mode"]; !ok {
				t.Fatalf("proxy options missing while kernel not ready: %v", options)
			}
			assertFallbackNetwork(t, options)
			p, ok := h.state.sessionPrefs("ses_1")
			if !ok {
				t.Fatal("prefs not cached for not-ready session")
			}
			if p.Network != defaultPrefs().Network {
				t.Fatalf("cached network = %q, want fallback %q", p.Network, defaultPrefs().Network)
			}
			assertNoUnsupportedNetworkCall(t, h.kernel.calls)

			h.out.Reset()
			notification := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_1","update":{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"p/other","type":"select","options":[]}]}}}`
			rewritten := h.state.rewriteServer([]byte(notification + "\n"))
			if string(rewritten) == notification+"\n" {
				t.Fatal("config_option_update was not merged after not-ready load")
			}
			assertFallbackNetwork(t, notificationConfigOptions(t, rewritten))
		})
	}
}
