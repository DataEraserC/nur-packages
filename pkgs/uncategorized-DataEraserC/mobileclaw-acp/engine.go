package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Engine drives one headless `engine-node.js serve` child process: it picks a
// free loopback port, guards the HTTP API with a per-run bearer token, waits
// for /config to answer, and exposes the JSON endpoints plus the /event SSE
// stream the ACP bridge translates from.
type Engine struct {
	baseURL string
	token   string

	cmd      *exec.Cmd
	waitOnce sync.Once
	waitCh   chan struct{}
	waitErr  error

	client *http.Client
}

func startEngine(state localState) (*Engine, error) {
	node, engineJS, err := enginePaths()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(node); err != nil {
		return nil, fmt.Errorf("engine node runtime missing: %w", err)
	}
	if _, err := os.Stat(engineJS); err != nil {
		return nil, fmt.Errorf("engine bundle missing: %w", err)
	}
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}

	base := filterEnvPrefixes(os.Environ(),
		"MOBILECLAW_",
		"XDG_DATA_HOME=", "XDG_CONFIG_HOME=", "XDG_STATE_HOME=", "XDG_CACHE_HOME=",
	)
	env := append(base,
		"XDG_DATA_HOME="+filepath.Join(state.engineRoot, "data"),
		"XDG_CONFIG_HOME="+filepath.Join(state.engineRoot, "config"),
		"XDG_STATE_HOME="+filepath.Join(state.engineRoot, "state"),
		"XDG_CACHE_HOME="+filepath.Join(state.engineRoot, "cache"),
		"MOBILECLAW_CONFIG_PATH="+state.configPath,
		"MOBILECLAW_ENGINE_TOKEN="+token,
		"MOBILECLAW_SERVICE_VERSION="+serviceVersion(),
		"MOBILECLAW_NODE="+node,
		"MOBILECLAW_LOG_DIR="+state.logDir,
	)
	if state.desktopHome != "" {
		env = append(env, "OPENCODE_TEST_HOME="+state.desktopHome)
	}

	cmd := exec.Command(node, engineJS, "serve", "--port", strconv.Itoa(port), "--hostname", "127.0.0.1", "--print-logs")
	cmd.Env = env
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	// If the bridge dies without running its cleanup (SIGKILL, crash), the
	// kernel kills the engine through the parent-death signal instead of
	// leaving an orphan server bound to its port. Pdeathsig tracks the
	// *thread* that forks, so that thread is pinned for the process lifetime.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	runtime.LockOSThread()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start engine: %w", err)
	}

	engine := &Engine{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		token:   token,
		cmd:     cmd,
		waitCh:  make(chan struct{}),
		client:  &http.Client{Timeout: 60 * time.Second},
	}
	go func() {
		engine.waitOnce.Do(func() {
			engine.waitErr = cmd.Wait()
			close(engine.waitCh)
		})
	}()
	if err := engine.waitReady(); err != nil {
		engine.Stop()
		<-engine.waitCh
		return nil, err
	}
	return engine, nil
}

func serviceVersion() string {
	if v := os.Getenv("MOBILECLAW_SERVICE_VERSION"); v != "" {
		return v
	}
	return defaultVersion
}

func (e *Engine) waitReady() error {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		select {
		case <-e.waitCh:
			if e.waitErr != nil {
				return fmt.Errorf("engine exited during startup: %v", e.waitErr)
			}
		default:
		}
		if lastErr = e.probe(); lastErr == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("engine did not become ready within 30s: %v", lastErr)
}

func (e *Engine) probe() error {
	data, err := e.do(http.MethodGet, "/config", nil)
	if err != nil {
		return err
	}
	_ = data
	return nil
}

// Event is one envelope off the engine bus: {type, properties}.
type Event struct {
	Type       string          `json:"type"`
	Properties json.RawMessage `json:"properties"`
}

func (e *Engine) StartEvents() <-chan Event {
	ch := make(chan Event, 64)
	go e.streamEvents(ch)
	return ch
}

// streamEvents reads the /event SSE stream ("data: {...}" frames) and forwards
// parsed envelopes. A stream failure closes the channel; the bridge treats a
// dying event stream as the end of every active turn.
func (e *Engine) streamEvents(ch chan<- Event) {
	defer close(ch)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-e.waitCh
		cancel()
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.baseURL+"/event", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev Event
		if json.Unmarshal([]byte(line[6:]), &ev) != nil {
			continue
		}
		ch <- ev
	}
}

// EngineError is a non-2xx engine response. It keeps the status and body so
// the ACP layer can show the provider/model message instead of swallowing it.
type EngineError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *EngineError) Error() string {
	return fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, strings.TrimSpace(e.Body))
}

func (e *Engine) do(method, path string, body any) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequest(method, e.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, &EngineError{Method: method, Path: path, Status: resp.StatusCode, Body: string(data)}
	}
	return json.RawMessage(data), nil
}

func (e *Engine) createSession(directory string) (*SessionInfo, error) {
	path := "/session"
	if directory != "" {
		path += "?directory=" + url.QueryEscape(directory)
	}
	data, err := e.do(http.MethodPost, path, map[string]any{})
	if err != nil {
		return nil, err
	}
	var info SessionInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (e *Engine) Stop() {
	if e.cmd != nil && e.cmd.Process != nil {
		_ = e.cmd.Process.Kill()
	}
}

func (e *Engine) Wait() error {
	<-e.waitCh
	return e.waitErr
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func randomToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func filterEnvPrefixes(env []string, prefixes ...string) []string {
	out := make([]string, 0, len(env))
	for _, item := range env {
		drop := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(item, prefix) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, item)
		}
	}
	return out
}
