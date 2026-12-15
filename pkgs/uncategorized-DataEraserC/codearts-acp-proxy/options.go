package main

import "encoding/json"

// choice is one value of a select option.
type choice struct {
	Value       string
	Name        string
	Description string
}

// optionSpec describes a config option the proxy adds to every ACP session.
type optionSpec struct {
	ID          string
	Name        string
	Description string
	Choices     []choice
}

// permissionNames are the four tool permission rules the kernel's ACP surface
// never shows. They are the rules that decide whether a write or a fetch may
// leave the workspace.
var permissionNames = []string{
	"external_directory_read",
	"external_directory_write",
	"dotfile",
	"websearch",
}

var actionChoices = []choice{
	{Value: "allow", Name: "allow"},
	{Value: "ask", Name: "ask"},
	{Value: "deny", Name: "deny"},
}

var networkChoices = []choice{
	{Value: "allow_all", Name: "allow all", Description: "Any host"},
	{Value: "deny_all", Name: "deny all", Description: "No network"},
	{Value: "custom", Name: "custom", Description: "Hosts allowed by the sandbox configuration"},
}

func validNetworkPolicy(policy string) bool {
	for _, c := range networkChoices {
		if c.Value == policy {
			return true
		}
	}
	return false
}

// optionSpecs is the order clients see them in: the one that decides whether a
// tool call runs at all comes first.
var optionSpecs = []optionSpec{
	{
		ID:          "bash_mode",
		Name:        "Bash Mode",
		Description: "How the bash tool runs commands: in the sandbox runner, asking first, or without asking.",
		Choices: []choice{
			{Value: "sandbox", Name: "sandbox", Description: "Run every command in the sandbox runner"},
			{Value: "always_ask", Name: "always ask", Description: "Ask unless the command is whitelisted"},
			{Value: "always_allow", Name: "always allow", Description: "Run commands without asking"},
		},
	},
	{
		ID:          "sandbox_net",
		Name:        "Sandbox Network",
		Description: "Network access allowed to commands running in the sandbox.",
		Choices:     networkChoices,
	},
	{
		ID:          "perm_external_directory_read",
		Name:        "Read Outside Workspace",
		Description: "Whether tools may read files outside the project directory.",
		Choices:     actionChoices,
	},
	{
		ID:          "perm_external_directory_write",
		Name:        "Write Outside Workspace",
		Description: "Whether tools may write files outside the project directory.",
		Choices:     actionChoices,
	},
	{
		ID:          "perm_dotfile",
		Name:        "Dotfiles",
		Description: "Whether tools may read or write dotfiles.",
		Choices:     actionChoices,
	},
	{
		ID:          "perm_websearch",
		Name:        "Web Search",
		Description: "Whether the web search and fetch tools may run.",
		Choices:     actionChoices,
	},
}

// prefs is one session's snapshot of the settings the proxy owns. The kernel
// keeps a single copy per data directory, so the snapshot is what makes a chat
// keep its own values across a restart.
type prefs struct {
	BashMode    string            `json:"bashMode"`
	Network     string            `json:"network"`
	Permissions map[string]string `json:"permissions"`
	Whitelist   []string          `json:"whitelist,omitempty"`
}

// defaultPrefs is what a session starts with when the kernel reports nothing,
// which is also the kernel's own fallback for a fresh data directory.
func defaultPrefs() prefs {
	p := prefs{BashMode: "sandbox", Network: "deny_all", Permissions: map[string]string{}}
	for _, name := range permissionNames {
		p.Permissions[name] = "allow"
	}
	return p
}

// normalized replaces a network policy the vendor no longer accepts with the
// default, so snapshots written by older proxies still load and never reach
// the kernel with an unsupported value.
func (p prefs) normalized() prefs {
	if !validNetworkPolicy(p.Network) {
		p.Network = defaultPrefs().Network
	}
	return p
}

// readPrefs takes the current values from the kernel.
func readPrefs(k settings) (prefs, error) {
	p := defaultPrefs()
	mode, err := k.bashMode()
	if err != nil {
		return p, err
	}
	if mode != "" {
		p.BashMode = mode
	}
	policy, err := k.networkPolicy()
	if err != nil {
		return p, err
	}
	if validNetworkPolicy(policy) {
		p.Network = policy
	}
	rules, err := k.permissions()
	if err != nil {
		return p, err
	}
	for _, rule := range rules {
		if rule.Pattern != "*" || rule.Action == "" {
			continue
		}
		if _, ok := p.Permissions[rule.Permission]; ok {
			p.Permissions[rule.Permission] = rule.Action
		}
	}
	commands, err := k.whitelist()
	if err != nil {
		return p, err
	}
	p.Whitelist = commands
	return p, nil
}

// apply pushes the snapshot into the kernel. Every setting is read at tool
// call time or kept in kernel memory, so this is what makes the values real;
// writing files under the kernel's data directory would not be picked up.
func (p prefs) apply(k settings) error {
	p = p.normalized()
	if mode, err := k.bashMode(); err != nil {
		return err
	} else if mode != p.BashMode {
		if err := k.setBashMode(p.BashMode); err != nil {
			return err
		}
	}
	if policy, err := k.networkPolicy(); err != nil {
		return err
	} else if policy != p.Network {
		if err := k.setNetworkPolicy(p.Network); err != nil {
			return err
		}
	}
	rules, err := k.permissions()
	if err != nil {
		return err
	}
	current := map[string]string{}
	for _, rule := range rules {
		if rule.Pattern == "*" {
			current[rule.Permission] = rule.Action
		}
	}
	for _, name := range permissionNames {
		want := p.Permissions[name]
		if want == "" || current[name] == want {
			continue
		}
		if err := k.setPermission(name, want); err != nil {
			return err
		}
	}
	wantCommands := append([]string{}, p.Whitelist...)
	have, err := k.whitelist()
	if err != nil {
		return err
	}
	if !sameSet(have, wantCommands) {
		if err := k.setWhitelist(wantCommands); err != nil {
			return err
		}
	}
	return nil
}

// sameSet compares command lists the way the whitelist treats them: as a set of
// allowed commands, not a sequence.
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, item := range a {
		seen[item]++
	}
	for _, item := range b {
		if seen[item] == 0 {
			return false
		}
		seen[item]--
	}
	return true
}

// options renders the snapshot in the ACP config option shape.
func (p prefs) options() []json.RawMessage {
	out := make([]json.RawMessage, 0, len(optionSpecs))
	for _, spec := range optionSpecs {
		current := p.value(spec.ID)
		choices := make([]map[string]string, 0, len(spec.Choices))
		for _, c := range spec.Choices {
			item := map[string]string{"value": c.Value, "name": c.Name}
			if c.Description != "" {
				item["description"] = c.Description
			}
			choices = append(choices, item)
		}
		encoded, err := json.Marshal(map[string]any{
			"id":           spec.ID,
			"name":         spec.Name,
			"description":  spec.Description,
			"type":         "select",
			"currentValue": current,
			"options":      choices,
		})
		if err != nil {
			continue
		}
		out = append(out, encoded)
	}
	return out
}

func (p prefs) value(id string) string {
	switch id {
	case "bash_mode":
		return p.BashMode
	case "sandbox_net":
		return p.Network
	}
	name := id
	if len(id) > len("perm_") && id[:len("perm_")] == "perm_" {
		name = id[len("perm_"):]
	}
	return p.Permissions[name]
}

// set records one option value, rejecting ids and values the proxy does not
// serve. It reports whether the id belongs to the proxy.
func (p *prefs) set(id, value string) (owned bool, err error) {
	spec, ok := specByID(id)
	if !ok {
		return false, nil
	}
	valid := false
	for _, c := range spec.Choices {
		if c.Value == value {
			valid = true
			break
		}
	}
	if !valid {
		return true, errUnknownValue(id, value)
	}
	switch id {
	case "bash_mode":
		p.BashMode = value
	case "sandbox_net":
		p.Network = value
	default:
		if p.Permissions == nil {
			p.Permissions = map[string]string{}
		}
		p.Permissions[id[len("perm_"):]] = value
	}
	return true, nil
}

func specByID(id string) (optionSpec, bool) {
	for _, spec := range optionSpecs {
		if spec.ID == id {
			return spec, true
		}
	}
	return optionSpec{}, false
}

// mergeOptions rewrites a configOptions array so it carries the proxy's
// options with their current values. Vendor options stay in their order; an
// option is replaced in place when the vendor reports the same id.
func mergeOptions(raw json.RawMessage, ours []json.RawMessage) (json.RawMessage, error) {
	var list []json.RawMessage
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
	}
	positions := map[string]int{}
	for i, item := range list {
		var id struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(item, &id) == nil && id.ID != "" {
			positions[id.ID] = i
		}
	}
	for _, item := range ours {
		var id struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(item, &id) != nil || id.ID == "" {
			continue
		}
		if at, ok := positions[id.ID]; ok {
			list[at] = item
			continue
		}
		positions[id.ID] = len(list)
		list = append(list, item)
	}
	return json.Marshal(list)
}

// mergeCommands adds the proxy's slash commands to the kernel's list. The
// kernel's order is kept and the proxy's commands follow it, so a name the
// vendor already ships is not shadowed.
func mergeCommands(raw json.RawMessage, names []commandInfo) (json.RawMessage, error) {
	var list []json.RawMessage
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
	}
	present := map[string]bool{}
	for _, item := range list {
		var name struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(item, &name) == nil && name.Name != "" {
			present[name.Name] = true
		}
	}
	for _, command := range names {
		if present[command.Name] {
			continue
		}
		encoded, err := json.Marshal(map[string]string{"name": command.Name, "description": command.Description})
		if err != nil {
			return nil, err
		}
		list = append(list, encoded)
	}
	return json.Marshal(list)
}
