package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	version         = "dev"
	defaultBoxAgent string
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

type localState struct {
	agentHome string
	configDir string
}

func main() {
	args := os.Args[1:]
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
		}
	}
	usage()
	os.Exit(2)
}

func usage() {
	fmt.Println(`box-agent-acp — headless ACP bridge for the open-source Box-Agent

USAGE:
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
  BOX_AGENT_CONFIG_DIR override the locations.`)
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

	state := localState{agentHome: agentHome, configDir: configDir}
	for _, dir := range []string{state.agentHome, state.configDir} {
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
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := file.WriteString(defaultConfig); err != nil {
		file.Close()
		return err
	}
	return file.Close()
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
