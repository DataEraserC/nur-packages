package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestACPSelected(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "naked invocation", want: false},
		{name: "tui", args: []string{"--continue"}, want: false},
		{name: "acp", args: []string{"acp"}, want: true},
		{name: "acp with port", args: []string{"acp", "--port", "5000"}, want: true},
		{name: "acp after flag", args: []string{"--print-logs", "acp"}, want: false},
		{name: "serve", args: []string{"serve"}, want: false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := acpSelected(tc.args); got != tc.want {
				t.Fatalf("acpSelected(%q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestDispatch(t *testing.T) {
	t.Parallel()

	var execReal, serveACP bool
	execFn := func(real string, argv, env []string) error {
		execReal = true
		if real != "/real" {
			t.Fatalf("real = %q", real)
		}
		if want := []string{"codearts-acp-proxy", "run"}; strings.Join(argv, " ") != strings.Join(want, " ") {
			t.Fatalf("argv = %q, want %q", argv, want)
		}
		return nil
	}
	serveFn := func(real string, args []string) error {
		serveACP = true
		return nil
	}

	proxied, err := dispatch("/real", "codearts-acp-proxy", []string{"run"}, nil, execFn, serveFn)
	if err != nil || proxied || !execReal || serveACP {
		t.Fatalf("non-ACP dispatch: proxied=%v err=%v exec=%v serve=%v", proxied, err, execReal, serveACP)
	}
	execReal = false
	proxied, err = dispatch("/real", "codearts-acp-proxy", []string{"acp"}, nil, execFn, serveFn)
	if err != nil || !proxied || execReal || !serveACP {
		t.Fatalf("ACP dispatch: proxied=%v err=%v exec=%v serve=%v", proxied, err, execReal, serveACP)
	}
}

func TestKernelArgs(t *testing.T) {
	t.Parallel()

	args, port, err := kernelArgs([]string{"acp"})
	if err != nil || port == 0 {
		t.Fatalf("kernelArgs: port=%d err=%v", port, err)
	}
	if len(args) != 3 || args[1] != "--port" {
		t.Fatalf("kernelArgs args = %q", args)
	}
	if args[2] != portString(port) {
		t.Fatalf("port argument %q does not match %d", args[2], port)
	}

	args, port, err = kernelArgs([]string{"acp", "--port=5000"})
	if err != nil || port != 5000 || len(args) != 2 {
		t.Fatalf("kernelArgs explicit: args=%q port=%d err=%v", args, port, err)
	}
	if _, _, err := kernelArgs([]string{"acp", "--port"}); err == nil {
		t.Fatal("missing port value accepted")
	}
	if _, _, err := kernelArgs([]string{"acp", "--port", "nope"}); err == nil {
		t.Fatal("invalid port accepted")
	}
}

func portString(port int) string {
	encoded, _ := json.Marshal(port)
	return string(encoded)
}

func TestPrepareRunDir(t *testing.T) {
	base := t.TempDir()
	writeFile(t, filepath.Join(base, "storage", "permission", "config.json"), `{"bash_mode":"always_ask"}`)
	writeFile(t, filepath.Join(base, "storage", "permission", "global.json"), `[]`)
	writeFile(t, filepath.Join(base, "storage", "sandbox", "sandbox.json"), `{"filesystem":{"readWrite":["/data"]}}`)
	writeFile(t, filepath.Join(base, "opencode.db"), "db")
	writeFile(t, filepath.Join(base, "settings.json"), `{}`)
	writeFile(t, filepath.Join(base, "cron", "scheduled_tasks.json"), `{"tasks":[]}`)
	writeFile(t, filepath.Join(base, "storage", "session_diff", "a.json"), `{}`)

	run, err := prepareRunDir(base, t.TempDir(), 42)
	if err != nil {
		t.Fatalf("prepareRunDir: %v", err)
	}
	defer run.cleanup()

	data, err := os.ReadFile(filepath.Join(run.dir, "storage", "permission", "config.json"))
	if err != nil || !strings.Contains(string(data), "always_ask") {
		t.Fatalf("permission copy: %q err=%v", data, err)
	}
	if isSymlink(t, filepath.Join(run.dir, "storage", "permission")) {
		t.Fatal("permission directory is a symlink")
	}
	if !isSymlink(t, filepath.Join(run.dir, "opencode.db")) {
		t.Fatal("session database is not shared")
	}
	if !isSymlink(t, filepath.Join(run.dir, "storage", "session_diff")) {
		t.Fatal("session artifacts are not shared")
	}
	if _, err := os.Lstat(filepath.Join(run.dir, "log")); err == nil {
		t.Fatal("log directory was created or linked")
	}
	if run.config == "" {
		t.Fatal("empty config path")
	}
}

func TestPrepareRunDirSeedsSandboxConfig(t *testing.T) {
	base := t.TempDir()
	run, err := prepareRunDir(base, t.TempDir(), 43)
	if err != nil {
		t.Fatalf("prepareRunDir: %v", err)
	}
	defer run.cleanup()
	data, err := os.ReadFile(filepath.Join(run.dir, "storage", "sandbox", "config.json"))
	if err != nil || !strings.Contains(string(data), "network_policy") {
		t.Fatalf("seeded sandbox config: %q err=%v", data, err)
	}
}

func TestPrepareRunDirSeedsFreshAccount(t *testing.T) {
	base := filepath.Join(t.TempDir(), "account")
	run, err := prepareRunDir(base, t.TempDir(), 44)
	if err != nil {
		t.Fatalf("prepareRunDir: %v", err)
	}
	defer run.cleanup()

	for _, name := range []string{"opencode.db", "opencode.db-wal", "opencode.db-shm", "settings.json", "auth.json"} {
		if _, err := os.Stat(filepath.Join(base, name)); err != nil {
			t.Fatalf("account file %s not seeded: %v", name, err)
		}
		if !isSymlink(t, filepath.Join(run.dir, name)) {
			t.Fatalf("%s is not linked to the account copy", name)
		}
	}
	if !isSymlink(t, filepath.Join(run.dir, "cron")) {
		t.Fatal("scheduled tasks directory is not linked to the account copy")
	}
	// A write through the link must land in the account file, or the chat's
	// history would disappear with the run directory.
	if err := os.WriteFile(filepath.Join(run.dir, "opencode.db"), []byte("row"), 0o600); err != nil {
		t.Fatalf("write through link: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(base, "opencode.db"))
	if err != nil || string(data) != "row" {
		t.Fatalf("account database = %q err=%v", data, err)
	}
}

func TestPruneRuns(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, "runs", "1-1")
	fresh := filepath.Join(root, "runs", "2-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	for _, dir := range []string{stale, fresh} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	pruneRuns(root)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale run directory kept: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("live run directory removed: %v", err)
	}
}

func TestStateRootSitsBesideAccount(t *testing.T) {
	t.Setenv("CODEARTS_ACP_PROXY_STATE", "")
	if got, want := stateRoot("/home/u/.codeartsdoer/cli-data"), "/home/u/.codeartsdoer/codearts-acp-proxy"; got != want {
		t.Fatalf("stateRoot = %q, want %q", got, want)
	}
	t.Setenv("CODEARTS_ACP_PROXY_STATE", "/tmp/explicit")
	if got, want := stateRoot("/home/u/.codeartsdoer/cli-data"), "/tmp/explicit"; got != want {
		t.Fatalf("override = %q, want %q", got, want)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	store := newStore(t.TempDir())
	want := defaultPrefs()
	want.BashMode = "always_allow"
	want.Permissions["websearch"] = "deny"
	if err := store.save("ses_1", want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, ok := store.load("ses_1")
	if !ok {
		t.Fatal("snapshot not found")
	}
	if got.BashMode != want.BashMode || got.Permissions["websearch"] != "deny" {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if _, ok := store.load("ses_missing"); ok {
		t.Fatal("missing snapshot loaded")
	}
	if filepath.Base(store.path("../../etc/passwd")) == "passwd.json" {
		t.Fatal("unsafe session id escaped the store")
	}
}

func TestStoreLoadNormalizesLegacyNetworkPolicy(t *testing.T) {
	store := newStore(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(store.path("ses_legacy")), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	legacy := `{"bashMode":"sandbox","network":"allow_loopback","permissions":{}}`
	if err := os.WriteFile(store.path("ses_legacy"), []byte(legacy), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, ok := store.load("ses_legacy")
	if !ok {
		t.Fatal("legacy snapshot not loaded")
	}
	if got.Network != defaultPrefs().Network {
		t.Fatalf("network = %q, want fallback %q", got.Network, defaultPrefs().Network)
	}
}

func TestKernelSetPermissionKeepsOtherRules(t *testing.T) {
	var put []permissionRule
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/permission/global":
			_ = json.NewEncoder(w).Encode([]permissionRule{
				{Permission: "websearch", Pattern: "*", Action: "allow"},
				{Permission: "bash", Pattern: "ls *", Action: "allow"},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/permission/global":
			_ = json.NewDecoder(r.Body).Decode(&put)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	k := newKernel(server.URL)
	if err := k.setPermission("external_directory_write", "deny"); err != nil {
		t.Fatalf("setPermission: %v", err)
	}
	if len(put) != 3 {
		t.Fatalf("rules = %+v", put)
	}
	if put[0].Action != "allow" {
		t.Fatalf("unrelated rule changed: %+v", put[0])
	}
	if put[2].Permission != "external_directory_write" || put[2].Action != "deny" {
		t.Fatalf("new rule = %+v", put[2])
	}
}

func TestKernelWhitelistRoundTrip(t *testing.T) {
	posted := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"white_list": []string{"ls *", "cat *"}})
		case http.MethodPost:
			var body struct {
				WhiteList []string `json:"white_list"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			posted = body.WhiteList
		}
	}))
	defer server.Close()

	k := newKernel(server.URL)
	commands, err := k.whitelist()
	if err != nil {
		t.Fatalf("whitelist: %v", err)
	}
	if strings.Join(commands, ",") != "ls,cat" {
		t.Fatalf("commands = %q", commands)
	}
	if err := k.setWhitelist(commands); err != nil {
		t.Fatalf("setWhitelist: %v", err)
	}
	if strings.Join(posted, ",") != "ls,cat" {
		t.Fatalf("posted = %q", posted)
	}
}

func TestKernelSetWhitelistEmptySendsArray(t *testing.T) {
	bodies := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/whitelist/global/white-list" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		bodies <- string(raw)
	}))
	defer server.Close()

	k := newKernel(server.URL)
	for _, commands := range [][]string{nil, []string{}} {
		if err := k.setWhitelist(commands); err != nil {
			t.Fatalf("setWhitelist(%v): %v", commands, err)
		}
		raw := <-bodies
		if !strings.Contains(raw, `"white_list":[]`) {
			t.Fatalf("body %s does not contain \"white_list\":[]", raw)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			t.Fatalf("body %s: %v", raw, err)
		}
		if got := string(fields["white_list"]); got != "[]" {
			t.Fatalf("white_list = %s, want []", got)
		}
	}
}

func TestKernelSetNetworkPolicyValidatesLocally(t *testing.T) {
	bodies := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies <- string(raw)
	}))
	defer server.Close()

	k := newKernel(server.URL)
	if err := k.setNetworkPolicy("allow_loopback"); err == nil {
		t.Fatal("unsupported policy accepted")
	}
	select {
	case raw := <-bodies:
		t.Fatalf("unsupported policy sent to kernel: %s", raw)
	default:
	}
	if err := k.setNetworkPolicy("custom"); err != nil {
		t.Fatalf("custom policy: %v", err)
	}
	raw := <-bodies
	if !strings.Contains(raw, `"networkPolicy":"custom"`) {
		t.Fatalf("body = %s", raw)
	}
}

func TestKernelError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()

	k := newKernel(server.URL)
	err := k.setBashMode("sandbox")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func isSymlink(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	return info.Mode()&os.ModeSymlink != 0
}
