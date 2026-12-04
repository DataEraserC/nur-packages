package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	version              = "dev"
	defaultBoxAgent      string
	defaultMartty        string
	defaultSandboxPython string
	defaultShell         string
)

const defaultConfig = `api_key: "box-agent-no-auth"
api_base: "https://xiaohuanxiong.com/api/web/llm/v2"
model: "sn-qwen4-max"
provider: "openai"
context_window: 1000000
max_output_tokens: 100000
enable_memory: false
enable_memory_extraction: false
`

// visionConfigLine declares image input for the runtime's configured default
// model. The seeded default (sn-qwen4-max) carries the gateway's vision tag but
// is absent from Box-Agent's built-in allowlist; without an explicit capability
// every uploaded image is evicted as model_image_support_unknown and required
// image inputs fail the turn with INPUT_IMAGE_NOT_ADOPTED. Catalog-driven model
// switches get their capability from the generated profile's imageInput instead.
const visionConfigLine = "image_input: true\n"

type localState struct {
	agentHome  string
	configDir  string
	marttyHome string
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
			fmt.Printf("box-agent-acp %s\n", version)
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
			if err := loginWeb(state); err != nil {
				fatal(err)
			}
			return
		case "--login-qr":
			if err := loginQR(state); err != nil {
				fatal(err)
			}
			return
		case "--login-code":
			if len(args) != 2 {
				fatal(errors.New("usage: box-agent-acp --login-code <authorization-code>"))
			}
			if err := loginWithCode(state, args[1]); err != nil {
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
				fatal(errors.New("usage: box-agent-acp --resume <session-id> [-- <tui args>]"))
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
	fmt.Println(`box-agent-acp — terminal and ACP client for the open-source Box-Agent

USAGE:
  box-agent-acp                        open the terminal UI
  box-agent-acp --resume <id>          resume a session in the terminal UI
  box-agent-acp --acp                  speak ACP over stdio (used by WebMux)
  box-agent-acp --acp --resume <id>    resume a session through ACP
  box-agent-acp --login                log in through the browser (local callback)
  box-agent-acp --login-qr             log in by scanning a QR code (phone App)
  box-agent-acp --login-code <code>    log in with a web authorization code
  box-agent-acp --version              print the version
  box-agent-acp --help                 print this help

STATE:
  Multi-instance runs keep state under the instance HOME (~/.box-agent).
  Direct runs keep state under $XDG_STATE_HOME/box-agent-acp/box-agent, or
  ~/.local/state/box-agent-acp/box-agent. BOX_AGENT_HOME and
  BOX_AGENT_CONFIG_DIR override the locations. MARTTY_HOME overrides the
  terminal UI's session root.`)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "box-agent-acp:", err)
	os.Exit(2)
}

func prepareState() (localState, error) {
	agentHome := os.Getenv("BOX_AGENT_HOME")
	if agentHome == "" {
		if os.Getenv("MULTI_INSTANCE") != "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return localState{}, err
			}
			agentHome = filepath.Join(home, ".box-agent")
		} else {
			base := os.Getenv("XDG_STATE_HOME")
			if base == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return localState{}, err
				}
				base = filepath.Join(home, ".local", "state")
			}
			agentHome = filepath.Join(base, "box-agent-acp", "box-agent")
		}
	}

	configDir := os.Getenv("BOX_AGENT_CONFIG_DIR")
	if configDir == "" {
		configDir = filepath.Join(agentHome, "config")
	}
	marttyHome := os.Getenv("MARTTY_HOME")
	if marttyHome == "" {
		marttyHome = filepath.Join(agentHome, "martty")
	}

	state := localState{agentHome: agentHome, configDir: configDir, marttyHome: marttyHome}
	for _, dir := range []string{state.agentHome, state.configDir, state.marttyHome} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return localState{}, err
		}
	}
	if err := seedConfig(state.configDir); err != nil {
		return localState{}, err
	}
	return state, nil
}

func seedConfig(configDir string) error {
	path := filepath.Join(configDir, "config.yaml")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return backfillVisionConfig(path)
	}
	if err != nil {
		return err
	}
	if _, err := file.WriteString(defaultConfig + visionConfigLine); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// backfillVisionConfig adds the image capability declaration to configs seeded
// before it existed. It never touches an explicit image_input line or a
// different default model: those choices belong to the user.
func backfillVisionConfig(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(raw)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "image_input:") {
			return nil
		}
	}
	dir := filepath.Dir(path)
	if configString(dir, "model") != "sn-qwen4-max" {
		return nil
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	atomicWrite(path, []byte(text+visionConfigLine))
	return nil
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

func agentBinary() (string, error) {
	if path := os.Getenv("BOX_AGENT_ACP_REAL"); path != "" {
		return path, nil
	}
	if defaultBoxAgent != "" {
		return defaultBoxAgent, nil
	}
	return "", errors.New("box-agent binary is not configured (set BOX_AGENT_ACP_REAL)")
}

func marttyBinary() (string, error) {
	if path := os.Getenv("BOX_AGENT_ACP_MARTTY"); path != "" {
		return path, nil
	}
	if defaultMartty != "" {
		return defaultMartty, nil
	}
	return "", errors.New("Martty binary is not configured (set BOX_AGENT_ACP_MARTTY)")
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
	if resumeID != "" {
		_ = os.Setenv("BOX_AGENT_HOME", state.agentHome)
		if cwd, ok := sessionCwd(resumeID); ok {
			if info, err := os.Stat(cwd); err == nil && info.IsDir() {
				if err := os.Chdir(cwd); err != nil {
					return err
				}
			}
		}
	}
	argv := []string{
		martty,
		"--agent", self,
		"--agent-arg", "--acp",
		"--session-root", filepath.Join(state.marttyHome, "sessions"),
	}
	if resumeID != "" {
		argv = append(argv, "--session-id", resumeID)
	}
	argv = append(argv, args...)

	env := withEnv(os.Environ(), "BOX_AGENT_HOME", state.agentHome)
	env = withEnv(env, "BOX_AGENT_CONFIG_DIR", state.configDir)
	env = withEnv(env, "MARTTY_HOME", state.marttyHome)
	env = withEnv(env, "NODE_ENV", "production")
	if resumeID != "" {
		env = withEnv(env, "BOX_AGENT_ACP_RESUME_SESSION", resumeID)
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

func getenv(env []string, key string) string {
	prefix := key + "="
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			return strings.TrimPrefix(item, prefix)
		}
	}
	return ""
}

// hostRuntimeEnv returns env with the runtime a Box-Agent host must supply.
// The desktop client hands the runtime a standalone Python for execute_code
// (BOX_AGENT_SANDBOX_PYTHON); without it the frozen runtime falls back to an
// in-process kernel it does not bundle. That runtime's bootloader also puts
// its bundle directory first on LD_LIBRARY_PATH for every child process, so
// its sessions get a login shell that drops the entry again; the source build
// leaks nothing and configures no shell. A setting the caller already made
// wins.
func hostRuntimeEnv(env []string) []string {
	if defaultSandboxPython != "" && getenv(env, "BOX_AGENT_SANDBOX_PYTHON") == "" && getenv(env, "BOX_AGENT_BUNDLED_PYTHON") == "" {
		env = withEnv(env, "BOX_AGENT_SANDBOX_PYTHON", defaultSandboxPython)
	}
	if defaultShell != "" {
		// The bash tool runs $SHELL when it names bash, otherwise `bash` from PATH.
		shell := getenv(env, "SHELL")
		if shell == "" || filepath.Base(shell) == "bash" {
			env = withEnv(env, "SHELL", defaultShell)
		} else {
			path := getenv(env, "PATH")
			if path != "" {
				path = string(os.PathListSeparator) + path
			}
			env = withEnv(env, "PATH", filepath.Dir(defaultShell)+path)
		}
	}
	return env
}

func serveACP(state localState, resumeID string, args []string) error {
	real, err := agentBinary()
	if err != nil {
		return err
	}
	if len(args) > 0 {
		return fmt.Errorf("unexpected arguments after --acp: %s", strings.Join(args, " "))
	}
	if resumeID != "" {
		if err := os.Setenv("BOX_AGENT_ACP_RESUME_SESSION", resumeID); err != nil {
			return err
		}
	}
	if err := os.Setenv("BOX_AGENT_HOME", state.agentHome); err != nil {
		return err
	}
	if err := os.Setenv("BOX_AGENT_CONFIG_DIR", state.configDir); err != nil {
		return err
	}
	return serve(real, state.configDir)
}
