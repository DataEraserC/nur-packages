package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// kernel is the local HTTP API of the kernel this proxy started. The ACP
// process serves it on loopback; it is the only supported way to change the
// settings the ACP surface does not expose.
type kernel struct {
	base   string
	client *http.Client
}

func newKernel(base string) *kernel {
	return &kernel{base: base, client: &http.Client{Timeout: 5 * time.Second}}
}

type permissionRule struct {
	Permission string `json:"permission"`
	Pattern    string `json:"pattern"`
	Action     string `json:"action"`
}

func (k *kernel) getJSON(path string, out any) error {
	resp, err := k.client.Get(k.base + path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, trimBody(body))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	return nil
}

func (k *kernel) sendJSON(method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		encoded, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, k.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, trimBody(raw))
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	return nil
}

func trimBody(body []byte) string {
	const limit = 240
	if len(body) <= limit {
		return string(body)
	}
	return string(body[:limit]) + "…"
}

// waitReady blocks until the kernel answers on its HTTP port. The ACP stream
// works before then; only the settings calls need it.
func (k *kernel) waitReady() error {
	deadline := time.Now().Add(10 * time.Second)
	var last error
	for {
		var out struct {
			Mode string `json:"mode"`
		}
		if err := k.getJSON("/permission/bash/mode", &out); err == nil {
			return nil
		} else {
			last = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("kernel did not answer: %w", last)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (k *kernel) bashMode() (string, error) {
	var out struct {
		Mode string `json:"mode"`
	}
	err := k.getJSON("/permission/bash/mode", &out)
	return out.Mode, err
}

func (k *kernel) setBashMode(mode string) error {
	return k.sendJSON(http.MethodPost, "/permission/bash/mode", map[string]string{"mode": mode}, nil)
}

func (k *kernel) networkPolicy() (string, error) {
	var out struct {
		Policy string `json:"policy"`
	}
	err := k.getJSON("/sandbox/network-policy", &out)
	return out.Policy, err
}

func (k *kernel) setNetworkPolicy(policy string) error {
	if !validNetworkPolicy(policy) {
		return fmt.Errorf("unsupported network policy %q", policy)
	}
	return k.sendJSON(http.MethodPost, "/sandbox/network-policy", map[string]string{"networkPolicy": policy}, nil)
}

func (k *kernel) permissions() ([]permissionRule, error) {
	var rules []permissionRule
	err := k.getJSON("/permission/global", &rules)
	return rules, err
}

// setPermission changes one tool's global rule and leaves every other rule as
// it is. The endpoint replaces the rules it is given, so the caller's list is
// rewritten rather than patched.
func (k *kernel) setPermission(permission, action string) error {
	rules, err := k.permissions()
	if err != nil {
		return err
	}
	found := false
	for i := range rules {
		if rules[i].Permission != permission {
			continue
		}
		if rules[i].Pattern == "*" {
			rules[i].Action = action
			found = true
			continue
		}
	}
	if !found {
		rules = append(rules, permissionRule{Permission: permission, Pattern: "*", Action: action})
	}
	return k.sendJSON(http.MethodPut, "/permission/global", rules, nil)
}

func (k *kernel) whitelist() ([]string, error) {
	var out struct {
		WhiteList []string `json:"white_list"`
	}
	err := k.getJSON("/whitelist/global/white-list", &out)
	if err != nil {
		return nil, err
	}
	commands := make([]string, 0, len(out.WhiteList))
	for _, entry := range out.WhiteList {
		commands = append(commands, stripPatternSuffix(entry))
	}
	return commands, nil
}

func (k *kernel) setWhitelist(commands []string) error {
	if len(commands) == 0 {
		commands = []string{}
	}
	return k.sendJSON(http.MethodPost, "/whitelist/global/white-list", map[string]any{
		"action":     "modify",
		"white_list": commands,
	}, nil)
}

// stripPatternSuffix turns the read form of a whitelist entry ("ls *") back
// into the command the write endpoint expects ("ls").
func stripPatternSuffix(entry string) string {
	if len(entry) > 2 && entry[len(entry)-2:] == " *" {
		return entry[:len(entry)-2]
	}
	return entry
}

func (k *kernel) abortSession(id string) error {
	return k.sendJSON(http.MethodPost, "/session/"+id+"/abort", nil, nil)
}

func (k *kernel) summarizeSession(id string) error {
	return k.sendJSON(http.MethodPost, "/session/"+id+"/summarize", nil, nil)
}

func (k *kernel) sessionTodo(id string) (json.RawMessage, error) {
	var out json.RawMessage
	err := k.getJSON("/session/"+id+"/todo", &out)
	return out, err
}

func (k *kernel) sessionDiff(id string) (json.RawMessage, error) {
	var out json.RawMessage
	err := k.getJSON("/session/"+id+"/diff", &out)
	return out, err
}
