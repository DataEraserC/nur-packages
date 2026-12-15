package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// commandInfo is one slash command the proxy answers itself. The kernel sends
// prompts that start with "/name" to its own command table, so the proxy has to
// claim these before forwarding.
type commandInfo struct {
	Name        string
	Description string
}

var proxyCommands = []commandInfo{
	{Name: "status", Description: "Show this chat's bash mode, sandbox network policy and permission rules"},
	{Name: "bash-mode", Description: "Set the bash mode: sandbox, always_ask or always_allow"},
	{Name: "network", Description: "Set the sandbox network policy: allow_all, deny_all or custom"},
	{Name: "perm", Description: "Set a permission rule: /perm <name> allow|ask|deny"},
	{Name: "whitelist", Description: "Show, add, remove or clear the bash command whitelist"},
	{Name: "session", Description: "Run a session action: abort, summarize, todo or diff"},
	{Name: "help", Description: "List the commands this proxy adds"},
}

func parseCommand(text string) (string, []string, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", nil, false
	}
	fields := strings.Fields(trimmed[1:])
	if len(fields) == 0 {
		return "", nil, false
	}
	name := fields[0]
	for _, command := range proxyCommands {
		if command.Name == name {
			return name, fields[1:], true
		}
	}
	return "", nil, false
}

// runCommand executes one proxy command and returns the text shown in the
// chat. Failures are reported as text: a command cannot fail the turn.
func (s *proxyState) runCommand(sessionID, name string, args []string) string {
	switch name {
	case "help":
		return helpText()
	case "status":
		return s.statusText()
	case "bash-mode":
		return s.bashModeText(sessionID, args)
	case "network":
		return s.networkText(sessionID, args)
	case "perm":
		return s.permText(sessionID, args)
	case "whitelist":
		return s.whitelistText(sessionID, args)
	case "session":
		return s.sessionText(sessionID, args)
	}
	return "unknown command /" + name
}

func helpText() string {
	var b strings.Builder
	b.WriteString("codearts-acp-proxy commands\n")
	for _, command := range proxyCommands {
		fmt.Fprintf(&b, "/%s — %s\n", command.Name, command.Description)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *proxyState) statusText() string {
	p, err := readPrefs(s.kernel)
	if err != nil {
		return "error: " + err.Error()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "bash mode: %s\n", p.BashMode)
	fmt.Fprintf(&b, "sandbox network: %s\n", p.Network)
	for _, name := range permissionNames {
		fmt.Fprintf(&b, "%s: %s\n", strings.ReplaceAll(name, "_", " "), p.Permissions[name])
	}
	if commands, err := s.kernel.whitelist(); err != nil {
		fmt.Fprintf(&b, "whitelist: error: %s\n", err)
	} else if len(commands) == 0 {
		b.WriteString("whitelist: (empty)\n")
	} else {
		fmt.Fprintf(&b, "whitelist: %s\n", strings.Join(commands, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *proxyState) bashModeText(sessionID string, args []string) string {
	if len(args) != 1 {
		return "usage: /bash-mode sandbox|always_ask|always_allow"
	}
	return s.setOptionText(sessionID, "bash_mode", args[0])
}

func (s *proxyState) networkText(sessionID string, args []string) string {
	if len(args) != 1 {
		return "usage: /network allow_all|deny_all|custom"
	}
	return s.setOptionText(sessionID, "sandbox_net", args[0])
}

func (s *proxyState) permText(sessionID string, args []string) string {
	if len(args) != 2 {
		return "usage: /perm <" + strings.Join(permissionNames, "|") + "> allow|ask|deny"
	}
	return s.setOptionText(sessionID, "perm_"+args[0], args[1])
}

// setOptionText shares the validation and apply path with
// session/set_config_option, so a command cannot set a value the UI rejects.
func (s *proxyState) setOptionText(sessionID, id, value string) string {
	p, ok := s.sessionPrefs(sessionID)
	if !ok {
		current, err := readPrefs(s.kernel)
		if err != nil {
			return "error: " + err.Error()
		}
		p = current
	}
	owned, err := p.set(id, value)
	if !owned {
		return "unknown option " + id
	}
	if err != nil {
		return "error: " + err.Error()
	}
	if err := p.apply(s.kernel); err != nil {
		return "error: " + err.Error()
	}
	if err := s.store.save(sessionID, p); err != nil {
		return "error: " + err.Error()
	}
	s.mu.Lock()
	s.prefs[sessionID] = p
	s.mu.Unlock()
	s.emitOptions(sessionID, p)
	return fmt.Sprintf("%s = %s", id, value)
}

// whitelistText keeps the whitelist in the session snapshot as well: the
// kernel reads it from the same per-run storage as the permission rules, so a
// reload would otherwise fall back to the account copy.
func (s *proxyState) whitelistText(sessionID string, args []string) string {
	p, ok := s.sessionPrefs(sessionID)
	if !ok {
		current, err := readPrefs(s.kernel)
		if err != nil {
			return "error: " + err.Error()
		}
		p = current
	}
	commands := append([]string{}, p.Whitelist...)
	if len(args) == 0 || args[0] == "list" {
		if len(commands) == 0 {
			return "whitelist: (empty)"
		}
		return "whitelist: " + strings.Join(commands, ", ")
	}
	switch args[0] {
	case "add":
		if len(args) < 2 {
			return "usage: /whitelist add <command>..."
		}
		for _, add := range args[1:] {
			if !contains(commands, add) {
				commands = append(commands, add)
			}
		}
	case "remove":
		if len(args) < 2 {
			return "usage: /whitelist remove <command>..."
		}
		for _, drop := range args[1:] {
			commands = remove(commands, drop)
		}
	case "clear":
		commands = []string{}
	default:
		return "usage: /whitelist [list|add|remove|clear] [command...]"
	}
	p.Whitelist = commands
	if err := p.apply(s.kernel); err != nil {
		return "error: " + err.Error()
	}
	if err := s.store.save(sessionID, p); err != nil {
		return "error: " + err.Error()
	}
	s.mu.Lock()
	s.prefs[sessionID] = p
	s.mu.Unlock()
	if len(commands) == 0 {
		return "whitelist: (empty)"
	}
	return "whitelist: " + strings.Join(commands, ", ")
}

func (s *proxyState) sessionText(sessionID string, args []string) string {
	if len(args) == 0 {
		return "usage: /session abort|summarize|todo|diff"
	}
	if sessionID == "" {
		return "error: no session"
	}
	switch args[0] {
	case "abort":
		if err := s.kernel.abortSession(sessionID); err != nil {
			return "error: " + err.Error()
		}
		return "aborted " + sessionID
	case "summarize":
		if err := s.kernel.summarizeSession(sessionID); err != nil {
			return "error: " + err.Error()
		}
		return "summarized " + sessionID
	case "todo":
		raw, err := s.kernel.sessionTodo(sessionID)
		if err != nil {
			return "error: " + err.Error()
		}
		return prettyJSON(raw)
	case "diff":
		raw, err := s.kernel.sessionDiff(sessionID)
		if err != nil {
			return "error: " + err.Error()
		}
		return prettyJSON(raw)
	}
	return "usage: /session abort|summarize|todo|diff"
}

func prettyJSON(raw json.RawMessage) string {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return string(raw)
	}
	if string(encoded) == "null" {
		return "(none)"
	}
	return string(encoded)
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func remove(list []string, drop string) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		if item != drop {
			out = append(out, item)
		}
	}
	return out
}
