package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
)

const modelOptionID = "model"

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
			for _, provider := range response.Providers {
				for modelID := range provider.Models {
					catalog[provider.ID+"/"+modelID] = provider.ID + " / " + modelID
				}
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
	current := m.selections[sessionID]
	if current == "" {
		current = m.defaultMdl
	}
	if _, ok := m.catalog[current]; !ok {
		current = ""
	}
	option := map[string]any{
		"id":    modelOptionID,
		"name":  "Model",
		"type":  "select",
		"items": options,
	}
	if current != "" {
		option["currentValue"] = current
	}
	return []map[string]any{option}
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
