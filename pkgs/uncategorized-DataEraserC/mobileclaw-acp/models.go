package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const modelOptionID = "model"

// aictcProviderID is the vendor's synthetic provider for the gateway models
// the desktop UI offers (glm-5.3, glm-5.3-flash, deepseek-v4.1-flash, ...).
// The engine already knows the provider ID, but it only accepts a model once
// the provider config lists it; otherwise chat/completions answers 500.
const aictcProviderID = "CIDC-RP-48"

// minModelOutputLimit is the output-token cap the engine is allowed to use for
// gateway models. The gateway's maxOutputLength (observed 32-384) is far below
// what the bundled desktop engine.json configures for the same models (32768);
// copying it verbatim made reasoning consume the whole budget and no visible
// text was produced ("当前模型输出中断", finish=length, tokens.output=0).
const minModelOutputLimit = 32768

// reasoningModelNames is the explicit set of gateway models that reason. The
// /desktop/gate/model/modelList response does not carry a reasoning flag, and
// the engine drops reasoning chunks unless the provider entry enables it, so
// the bridge supplies the flag itself for these models rather than defaulting
// every model to false.
var reasoningModelNames = map[string]bool{
	"deepseek-v4.1-flash": true,
}

// aictcModel is the subset of /desktop/gate/model/modelList needed to seed
// the engine's synthetic gateway provider.
type aictcModel struct {
	ModelName       string   `json:"modelName"`
	PkgTypes        []string `json:"pkgTypes"`
	MaxOutputLength int      `json:"maxOutputLength"`
	Reasoning       *bool    `json:"reasoning"`
}

// reasoning reports whether the model reasons. A gateway-supplied flag wins;
// otherwise the explicit model set above is used.
func (m aictcModel) reasoning() bool {
	if m.Reasoning != nil {
		return *m.Reasoning
	}
	return reasoningModelNames[m.ModelName]
}

// syncAICTCModels mirrors the desktop's model-list sync into engine.json.
// Failures are non-fatal: the bridge keeps the catalog the engine already
// has, so an offline or expired vendor session still yields a usable picker.
func syncAICTCModels(state localState) {
	token, _ := tokenSource(state)
	if token == "" || strings.HasPrefix(token, "expired:") {
		return
	}
	url := strings.TrimSuffix(managerBase, "/manager") + "/gate/model/modelList"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var models []aictcModel
	if err := json.NewDecoder(resp.Body).Decode(&models); err != nil || len(models) == 0 {
		return
	}

	raw, err := readFileLimited(state.configPath, 16<<20)
	if err != nil {
		return
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return
	}
	// The engine turns pkg_types into the `pkg-types` request header. Without
	// it the gateway answers 500 for the paid/gateway models even though the
	// token and model registration are valid. Default to the FREE plan; the
	// bridge is the sole auth source and does not read any desktop state.
	if _, ok := cfg["pkg_types"]; !ok {
		cfg["pkg_types"], _ = json.Marshal([]string{"FREE"})
	}
	providers := map[string]json.RawMessage{}
	if p, ok := cfg["provider"]; ok {
		_ = json.Unmarshal(p, &providers)
	}
	var gateway struct {
		Models map[string]any `json:"models"`
	}
	if p, ok := providers[aictcProviderID]; ok {
		_ = json.Unmarshal(p, &gateway)
	}
	if gateway.Models == nil {
		gateway.Models = map[string]any{}
	}
	added := 0
	for _, model := range models {
		if model.ModelName == "" {
			continue
		}
		// Never trust the gateway's maxOutputLength as the cap: it is a tiny
		// streaming budget (32-384) that the engine would hand to the model as
		// maxOutputTokens. Floor it at the desktop's 32768 and only grow for a
		// genuinely larger value.
		output := model.MaxOutputLength
		if output < minModelOutputLimit {
			output = minModelOutputLimit
		}
		reasoning := model.reasoning()
		if entry, exists := gateway.Models[model.ModelName]; exists {
			// Existing entries are rewritten on every sync so an instance that
			// already stored a small cap (and reasoning=false) self-heals
			// instead of staying truncated forever.
			obj, _ := entry.(map[string]any)
			if obj != nil {
				limit, _ := obj["limit"].(map[string]any)
				if limit == nil {
					limit = map[string]any{}
					obj["limit"] = limit
				}
				limit["output"] = output
				obj["reasoning"] = reasoning
				continue
			}
		}
		displayName := model.ModelName
		for _, pkg := range model.PkgTypes {
			if pkg == "FREE" {
				displayName += " (FREE)"
				break
			}
		}
		gateway.Models[model.ModelName] = map[string]any{
			"id": model.ModelName, "name": displayName,
			"release_date": "2024-01-01", "attachment": false,
			"reasoning": reasoning, "temperature": true, "tool_call": true,
			"cost":   map[string]any{"input": 0, "output": 0},
			"limit":  map[string]any{"context": 1024000, "output": output},
			"status": "active", "options": map[string]any{},
			"headers": map[string]any{}, "variants": map[string]any{},
		}
		added++
	}
	if added == 0 && len(gateway.Models) == 0 {
		return
	}
	// Match the desktop: when the gateway catalog is available, use one of
	// its models as the default so the ACP picker has a real current value.
	if len(gateway.Models) > 0 {
		var current struct {
			Model string `json:"model"`
		}
		if raw, ok := cfg["model"]; ok {
			_ = json.Unmarshal(raw, &current)
		}
		providerID, modelID, ok := splitModelID(current.Model)
		selected := ok && providerID == aictcProviderID
		if selected {
			_, selected = gateway.Models[modelID]
		}
		if !selected {
			names := make([]string, 0, len(gateway.Models))
			for name := range gateway.Models {
				names = append(names, name)
			}
			sort.Strings(names)
			preferred := names[0]
			for _, name := range names {
				if name == "glm-5.3" {
					preferred = name
					break
				}
			}
			cfg["model"], _ = json.Marshal(aictcProviderID + "/" + preferred)
		}
	}
	encoded, err := json.Marshal(gateway)
	if err != nil {
		return
	}
	providers[aictcProviderID] = encoded
	if cfg["provider"], err = json.Marshal(providers); err != nil {
		return
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileSync0600(state.configPath, out)
}

// modelStore renders the engine's provider catalog as an ACP configOptions
// entry and remembers the per-session model choice (persisted so a resumed
// session keeps its binding).
type modelStore struct {
	mu         sync.Mutex
	engine     *Engine
	state      localState
	catalog    map[string]string // "providerID/modelID" → display name
	defaultMdl string
	selections map[string]string // sessionID → "providerID/modelID"
	persisted  bool
}

func newModelStore(engine *Engine, state localState) *modelStore {
	return &modelStore{
		engine:     engine,
		state:      state,
		catalog:    nil,
		selections: map[string]string{},
	}
}

// load fetches the catalog from the engine once; an empty catalog (engine
// unreachable) keeps the picker off instead of lying about models.
func (m *modelStore) load() {
	m.mu.Lock()
	if m.catalog != nil {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	catalog := map[string]string{}
	if data, err := m.engine.do("GET", "/config/providers", nil); err == nil {
		var response struct {
			Providers []struct {
				ID     string                     `json:"id"`
				Models map[string]json.RawMessage `json:"models"`
			} `json:"providers"`
		}
		if json.Unmarshal(data, &response) == nil {
			gateway := map[string]string{}
			for _, provider := range response.Providers {
				for modelID, raw := range provider.Models {
					var info struct {
						Name string `json:"name"`
					}
					_ = json.Unmarshal(raw, &info)
					label := info.Name
					if label == "" {
						label = modelID
					}
					value := provider.ID + "/" + modelID
					name := provider.ID + " / " + label
					catalog[value] = name
					if provider.ID == aictcProviderID {
						gateway[value] = name
					}
				}
			}
			// Once the desktop gateway provider is configured, the picker
			// follows the vendor's own model list instead of the engine's
			// default providers; syncAICTCModels marks FREE models in the
			// name so the UI can show which ones are included in the plan.
			if len(gateway) > 0 {
				catalog = gateway
			}
		}
	}
	if data, err := m.engine.do("GET", "/config", nil); err == nil {
		var cfg struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(data, &cfg) == nil && cfg.Model != "" {
			m.mu.Lock()
			m.defaultMdl = cfg.Model
			m.mu.Unlock()
		}
	}

	m.mu.Lock()
	m.catalog = catalog
	m.mu.Unlock()
	m.loadSelections()
}

func (m *modelStore) selectionPath() string {
	return filepath.Join(filepath.Dir(m.state.tokenPath), "model-selection.json")
}

func (m *modelStore) loadSelections() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.persisted {
		return
	}
	m.persisted = true
	raw, err := readFileLimited(m.selectionPath(), 1<<20)
	if err != nil {
		return
	}
	var stored map[string]string
	if json.Unmarshal(raw, &stored) == nil {
		for k, v := range stored {
			m.selections[k] = v
		}
	}
}

func (m *modelStore) saveSelections() {
	encoded, err := json.Marshal(m.selections)
	if err != nil {
		return
	}
	_ = writeFileSync0600(m.selectionPath(), encoded)
}

func (m *modelStore) configOptions(sessionID, _ string) []map[string]any {
	m.load()
	m.mu.Lock()
	defer m.mu.Unlock()
	options := make([]map[string]any, 0, len(m.catalog))
	for value, name := range m.catalog {
		options = append(options, map[string]any{"value": value, "name": name})
	}
	sort.Slice(options, func(i, j int) bool {
		return options[i]["value"].(string) < options[j]["value"].(string)
	})
	current := m.selections[sessionID]
	if current == "" {
		current = m.defaultMdl
	}
	if _, ok := m.catalog[current]; !ok {
		current = ""
	}
	return []map[string]any{{
		"id":           modelOptionID,
		"name":         "Model",
		"type":         "select",
		"options":      options,
		"currentValue": current,
	}}
}

func (m *modelStore) selectModel(sessionID, value string) bool {
	m.load()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.catalog) > 0 {
		if _, ok := m.catalog[value]; !ok {
			return false
		}
	} else if !strings.Contains(value, "/") {
		return false
	}
	if m.selections[sessionID] == value {
		return true
	}
	m.selections[sessionID] = value
	m.saveSelections()
	return true
}

func (m *modelStore) binding(sessionID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.selections[sessionID]
}

// splitModelID splits "providerID/modelID" on the first slash: provider ids
// are validated slash-free by the engine, model ids may contain slashes.
func splitModelID(value string) (string, string, bool) {
	providerID, modelID, found := strings.Cut(value, "/")
	if !found || providerID == "" || modelID == "" {
		return "", "", false
	}
	return providerID, modelID, true
}

// configValueString accepts ACP's plain select value and an object form.
func configValueString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return strings.TrimSpace(value)
	}
	var object struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	if json.Unmarshal(raw, &object) == nil {
		return strings.TrimSpace(firstNonEmpty(object.ID, object.Value))
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
