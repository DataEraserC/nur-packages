package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	version       = "dev"
	defaultEngine string
	defaultMartty string
	// service-version header the desktop client sends; keep it identical.
	defaultVersion = "2.6.1"
	// clientVersion is stamped with the desktop deb version at build time and
	// sent in login/refresh device payloads, matching what the GUI reports.
	clientVersion = "0.0.0"
)

// The bridge keeps the engine's whole XDG tree under one state root so the
// OpenCode-shaped storage (sessions, auth, config, logs) stays inside the
// account or instance that owns it.
type localState struct {
	home        string // bridge state root
	engineRoot  string // XDG_* root handed to the engine process
	configPath  string // MOBILECLAW_CONFIG_PATH (engine.json)
	tokenPath   string // bridge-owned token store
	logDir      string
	desktopHome string // OPENCODE_TEST_HOME: private desktop config copy for the engine
}

func main() {
	args := os.Args[1:]
	if strings.HasSuffix(filepath.Base(os.Args[0]), "-resume") {
		args = append([]string{"--resume"}, args...)
	}
	if len(args) == 1 {
		switch args[0] {
		case "--acp-proxy-version":
			fmt.Println(version)
			return
		case "--version", "-V":
			fmt.Printf("mobileclaw-acp %s\n", version)
			return
		case "--help", "-h":
			usage()
			return
		}
	}

	state, err := prepareState()
	if err != nil {
		fatal(err)
	}
	if len(args) > 0 {
		switch args[0] {
		case "--login":
			// One login entry, zcode `login --provider` style: the first
			// argument picks the method, bare --login stays the QR flow.
			method, rest := "qr", args[1:]
			if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
				method, rest = rest[0], rest[1:]
			}
			switch method {
			case "qr":
				if len(rest) > 0 {
					fatal(errors.New("usage: mobileclaw-acp --login qr"))
				}
				if err := loginQR(state); err != nil {
					fatal(err)
				}
			case "sms":
				if len(rest) != 1 {
					fatal(errors.New("usage: mobileclaw-acp --login sms <phone>"))
				}
				if err := loginPhone(state, rest[0]); err != nil {
					fatal(err)
				}
			case "password":
				if len(rest) != 1 {
					fatal(errors.New("usage: mobileclaw-acp --login password <phone>"))
				}
				if err := loginPassword(state, rest[0]); err != nil {
					fatal(err)
				}
			default:
				fatal(fmt.Errorf("unknown login method %q (qr, sms, password)", method))
			}
			return
		case "--login-status":
			if err := printLoginStatus(state); err != nil {
				fatal(err)
			}
			return
		case "--logout":
			if err := logout(state); err != nil {
				fatal(err)
			}
			return
		case "--acp":
			resumeID, rest, err := takeResume(args[1:])
			if err != nil {
				fatal(err)
			}
			if err := serveACP(state, resumeID, rest); err != nil {
				fatal(err)
			}
			return
		case "--resume":
			if len(args) < 2 {
				fatal(errors.New("usage: mobileclaw-acp --resume <session-id> [-- <tui args>]"))
			}
			if err := runTUI(state, args[1], args[2:]); err != nil {
				fatal(err)
			}
			return
		}
	}
	resumeID, rest, err := takeResume(args)
	if err != nil {
		fatal(err)
	}
	if err := runTUI(state, resumeID, rest); err != nil {
		fatal(err)
	}
}

func usage() {
	fmt.Println(`mobileclaw-acp — terminal and ACP client for the MobileClaw agent engine

USAGE:
  mobileclaw-acp                       open the terminal UI
  mobileclaw-acp --resume <id>         resume an engine session in the terminal UI
  mobileclaw-acp --acp                 speak ACP over stdio (used by WebMux)
  mobileclaw-acp --login               log in by scanning a QR code in the terminal
  mobileclaw-acp --login qr            same as --login
  mobileclaw-acp --login sms <phone>   log in with an SMS code sent to the phone
  mobileclaw-acp --login password <phone>
                                       log in with the account password (input hidden)
  mobileclaw-acp --login-status        show whether a usable token is present
  mobileclaw-acp --logout              forget the bridge's own login
  mobileclaw-acp --version             print the version
  mobileclaw-acp --help                print this help

STATE:
  Multi-instance runs keep state under the instance HOME (~/.mobileclaw-acp).
  Direct runs keep state under $XDG_STATE_HOME/mobileclaw-acp, independent
  from both the desktop client and other accounts. MOBILECLAW_ACP_HOME
  overrides the root. Login tokens live in <root>/bridge/token.json; the
  desktop client's own ~/.config/com.cmss.mobileclaw-desktop/config.json is
  reused read-only when it holds a valid token.`)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "mobileclaw-acp:", err)
	os.Exit(2)
}

func prepareState() (localState, error) {
	home := os.Getenv("MOBILECLAW_ACP_HOME")
	if home == "" {
		if os.Getenv("MULTI_INSTANCE") != "" {
			dir, err := os.UserHomeDir()
			if err != nil {
				return localState{}, err
			}
			home = filepath.Join(dir, ".mobileclaw-acp")
		} else {
			base := os.Getenv("XDG_STATE_HOME")
			if base == "" {
				dir, err := os.UserHomeDir()
				if err != nil {
					return localState{}, err
				}
				base = filepath.Join(dir, ".local", "state")
			}
			home = filepath.Join(base, "mobileclaw-acp")
		}
	}

	state := localState{
		home:       home,
		engineRoot: filepath.Join(home, "engine"),
		configPath: filepath.Join(home, "engine.json"),
		tokenPath:  filepath.Join(home, "bridge", "token.json"),
		logDir:     filepath.Join(home, "log"),
	}
	for _, dir := range []string{
		state.home,
		filepath.Join(state.engineRoot, "data"),
		filepath.Join(state.engineRoot, "config"),
		filepath.Join(state.engineRoot, "state"),
		filepath.Join(state.engineRoot, "cache"),
		state.logDir,
		filepath.Dir(state.tokenPath),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return localState{}, err
		}
	}
	return state, nil
}

func takeResume(args []string) (string, []string, error) {
	rest := make([]string, 0, len(args))
	resumeID := ""
	for i := 0; i < len(args); i++ {
		if args[i] != "--resume" {
			rest = append(rest, args[i])
			continue
		}
		if i+1 >= len(args) {
			return "", nil, errors.New("--resume requires a session id")
		}
		if resumeID != "" {
			return "", nil, errors.New("--resume may only be given once")
		}
		resumeID = args[i+1]
		i++
	}
	return resumeID, rest, nil
}

func enginePaths() (node string, engineJS string, err error) {
	if path := os.Getenv("MOBILECLAW_ACP_ENGINE_DIR"); path != "" {
		return filepath.Join(path, "node"), filepath.Join(path, "engine-node.js"), nil
	}
	if defaultEngine != "" {
		return filepath.Join(defaultEngine, "node"), filepath.Join(defaultEngine, "engine-node.js"), nil
	}
	return "", "", errors.New("engine is not configured (build with mobileclaw-engine, or set MOBILECLAW_ACP_ENGINE_DIR)")
}

func marttyBinary() (string, error) {
	if path := os.Getenv("MOBILECLAW_ACP_MARTTY"); path != "" {
		return path, nil
	}
	if defaultMartty != "" {
		return defaultMartty, nil
	}
	return "", errors.New("Martty binary is not configured (set MOBILECLAW_ACP_MARTTY)")
}

func runTUI(state localState, resumeID string, args []string) error {
	martty, err := marttyBinary()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	argv := []string{
		martty,
		"--agent", self,
		"--agent-arg", "--acp",
		"--session-root", filepath.Join(state.home, "martty", "sessions"),
	}
	if resumeID != "" {
		argv = append(argv, "--session-id", resumeID)
		// Martty's --session-id resumes only its own durable JSONL sessions;
		// a WebMux ACP session has no such file. Pass the id through to the
		// agent as --acp --resume <id> so the bridge binds Martty's initial
		// session/new to the engine session WebMux wants resumed.
		argv = append(argv, "--agent-arg", "--resume", "--agent-arg", resumeID)
	}
	argv = append(argv, args...)

	env := withEnv(os.Environ(), "MOBILECLAW_ACP_HOME", state.home)
	if resumeID != "" {
		env = withEnv(env, "MOBILECLAW_ACP_RESUME_SESSION", resumeID)
	}
	return syscall.Exec(martty, argv, env)
}

func withEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, item := range env {
		if !strings.HasPrefix(item, prefix) {
			out = append(out, item)
		}
	}
	return append(out, prefix+value)
}

// prepareEngineDesktopConfig gives the engine a DesktopConfig it can read
// without touching the paired desktop's read-only config file. The engine's
// CIDC-RP-48 routes use that token, so it must be the bridge's freshly
// refreshed one rather than the desktop's stale copy.
func prepareEngineDesktopConfig(state localState, token string) (string, error) {
	if desktopConfigPath == "" || token == "" || strings.HasPrefix(token, "expired:") {
		return "", errors.New("no usable token for the engine desktop config")
	}
	raw, err := readFileLimited(desktopConfigPath, 1<<20)
	if err != nil {
		return "", err
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", err
	}
	fingerprint, _ := cfg["systemFingerprint"].(string)
	if fingerprint == "" {
		return "", errors.New("desktop config has no systemFingerprint")
	}
	encrypted, err := encryptDesktopToken(token, fingerprint)
	if err != nil {
		return "", err
	}
	cfg["token"] = encrypted
	home := filepath.Join(state.home, "desktop-config-home")
	dir := filepath.Join(home, ".config", "com.cmss.mobileclaw-desktop")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeFileSync0600(filepath.Join(dir, "config.json"), out); err != nil {
		return "", err
	}
	return home, nil
}

func serveACP(state localState, resumeID string, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected arguments after --acp: %s", strings.Join(args, " "))
	}
	// The desktop rebinds its token with aiProvider on every bootstrap; do
	// the same here so a token from a previous session is usable for the
	// gateway models immediately instead of waiting for near-expiry refresh.
	refreshIfNeeded(state, true)
	// Mirror the desktop's gateway model list into engine.json before the
	// engine starts, so CIDC-RP-48 models are accepted and appear in the ACP
	// model picker. Non-fatal when offline or logged out.
	syncAICTCModels(state)

	// Token plumbing: the desktop client's own login is read by the engine
	// itself (DesktopConfig), so it needs no wiring. A bridge-owned token
	// (token.json or MOBILECLAW_ACP_TOKEN) is stamped into the workspace
	// engine.json instead, because the engine only falls back to
	// DesktopConfig when no provider apiKey is configured. An expired bridge
	// token must NOT be stamped — tokenSource returns it with an "expired:"
	// prefix, and stamping that string is what produced the engine's
	// 401 "Invalid token" (2026-11-29): clear the stale stamp instead, so a
	// paired desktop login can take over.
	token, source := tokenSource(state)
	switch {
	case token == "":
		fmt.Fprintln(os.Stderr, "mobileclaw-acp: no login token; prompts will fail until `mobileclaw-acp --login`")
	case strings.HasPrefix(token, "expired:"):
		fmt.Fprintln(os.Stderr, "mobileclaw-acp: bridge token expired; run `mobileclaw-acp --login <method>` — the paired desktop login, if any, takes over")
		if err := clearEngineToken(state); err != nil {
			return err
		}
	case source == "desktop login (~/.config/com.cmss.mobileclaw-desktop)":
		// engine reads it natively
	default:
		if err := materializeEngineToken(state, token); err != nil {
			return err
		}
	}

	if err := ensureEngineDefaultModel(state); err != nil {
		fmt.Fprintln(os.Stderr, "mobileclaw-acp: engine default model bootstrap failed:", err)
	}
	if home, err := prepareEngineDesktopConfig(state, token); err != nil {
		fmt.Fprintln(os.Stderr, "mobileclaw-acp: engine desktop config copy failed:", err)
	} else {
		state.desktopHome = home
	}

	engine, err := startEngine(state)
	if err != nil {
		return err
	}
	defer engine.Stop()

	// ACP clients stop the agent with a signal; WebMux SIGTERMs the PTY root.
	// The engine child is not in our process tree beyond the direct child, so
	// take it down here instead of leaving an orphan server behind.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		sig := <-sigCh
		fmt.Fprintln(os.Stderr, "mobileclaw-acp:", sig, "- stopping engine")
		engine.Stop()
		os.Exit(143)
	}()

	proxy := newACPProxy(engine, state)
	if resumeID != "" {
		proxy.resumeSession = resumeID
	}
	events := engine.StartEvents()
	go proxy.pumpEvents(events)
	if err := proxy.serve(os.Stdin, os.Stdout); err != nil {
		return err
	}
	return engine.Wait()
}

// clearEngineToken removes a previously stamped provider apiKey from
// engine.json, so the engine stops using a stale bridge token and falls back
// to DesktopConfig — the paired desktop login, when it holds one. It is the
// counterpart of materializeEngineToken for the expired-token path: leaving
// the old stamp in place would keep the dead token winning over DesktopConfig.
func clearEngineToken(state localState) error {
	raw, err := readFileLimited(state.configPath, 16<<20)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var config map[string]any
	if json.Unmarshal(raw, &config) != nil {
		return nil
	}
	provider, _ := config["provider"].(map[string]any)
	if provider == nil {
		return nil
	}
	changed := false
	for _, providerID := range engineTokenProviders {
		entry, _ := provider[providerID].(map[string]any)
		if entry == nil {
			continue
		}
		options, _ := entry["options"].(map[string]any)
		if options == nil {
			continue
		}
		if _, ok := options["apiKey"]; ok {
			delete(options, "apiKey")
			changed = true
		}
	}
	if !changed {
		return nil
	}
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return writeFileSync0600(state.configPath, encoded)
}

// engineTokenProviders are the provider entries that carry the bridge token
// as an explicit apiKey. The CIDC gateway provider must be among them: a
// bridge-only login has no desktop config for the engine to read, and
// CIDC-RP-48's route only falls back to DesktopConfig when apiKey is absent,
// so a freshly logged-in instance got 401 "missing token" on every prompt
// (2026-12-13). syncAICTCModels rewrites the CIDC entry, so the stamp has to
// run after it on every start.
var engineTokenProviders = []string{"ecloud-desktop", "ecloud", aictcProviderID}

// materializeEngineToken stamps a bridge-owned token into engine.json as the
// provider apiKey (plain value; the engine treats it as-is). The file is
// merged over the engine's embedded baseline, so only the provider options
// are ours; everything else keeps coming from the baseline.
func materializeEngineToken(state localState, token string) error {
	var config map[string]any
	if raw, err := readFileLimited(state.configPath, 16<<20); err == nil {
		_ = json.Unmarshal(raw, &config)
	}
	if config == nil {
		config = map[string]any{}
	}
	provider, _ := config["provider"].(map[string]any)
	if provider == nil {
		provider = map[string]any{}
		config["provider"] = provider
	}
	for _, providerID := range engineTokenProviders {
		entry, _ := provider[providerID].(map[string]any)
		if entry == nil {
			entry = map[string]any{}
			provider[providerID] = entry
		}
		options, _ := entry["options"].(map[string]any)
		if options == nil {
			options = map[string]any{}
			entry["options"] = options
		}
		options["apiKey"] = token
	}
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return writeFileSync0600(state.configPath, encoded)
}

// engineDefaultModel is the vendor model the bridge bootstraps engine.json
// with. The engine's embedded baseline default ("ecloud-desktop/agent-os") is
// an internal alias the vendor gateway answers with a bare 500 on every
// chat/completions call; through a bound bridge token (2026-11-30, curl
// against the live gateway) only glm-4.6v answers — glm-4.6, MiniMax-M2.1,
// glm-5.3 and deepseek-v4.1-flash do not, they ride the account's aiProvider
// entitlement which the desktop writes for its own engine.json, not ours.
const engineDefaultModel = "ecloud-desktop/glm-4.6v"

// ensureEngineDefaultModel bootstraps engine.json with a vendor-usable
// default model. A fresh root gets a minimal config (the engine's own
// first-run file would carry the broken baseline default); an existing value
// always wins: the engine persists its own config here, and the
// desktop-paired setup carries a working model already.
func ensureEngineDefaultModel(state localState) error {
	var config map[string]any
	raw, err := readFileLimited(state.configPath, 16<<20)
	switch {
	case os.IsNotExist(err):
		config = map[string]any{}
	case err != nil:
		return err
	default:
		if json.Unmarshal(raw, &config) != nil || config == nil {
			return nil // not ours to repair
		}
	}
	if v, _ := config["model"].(string); strings.TrimSpace(v) != "" {
		return nil
	}
	config["model"] = engineDefaultModel
	if _, ok := config["small_model"]; !ok {
		config["small_model"] = engineDefaultModel
	}
	if _, ok := config["vision_model"]; !ok {
		config["vision_model"] = engineDefaultModel
	}
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return writeFileSync0600(state.configPath, encoded)
}
