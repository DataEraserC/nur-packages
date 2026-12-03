package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Model selection for the ACP chat. box-agent has no session/set_config_option
// and no config options of its own, but it honours the desktop client's
// per-prompt `_meta.llm_binding` extension. The proxy publishes a standard ACP
// "model" option, remembers the choice per session, and injects the binding on
// each prompt. The catalog comes from the account gateway, which needs the
// login token from auth.json.

const (
	catalogPath                = "/api/web/llm/v2/model_catalog"
	catalogFreshFor            = time.Hour
	catalogRetryAfter          = time.Minute
	catalogFetchTimeout        = 4 * time.Second
	modelOptionID              = "model"
	permissionModeOptionID     = "permission_mode"
	thoughtLevelOptionID       = "thought_level"
	permissionModeDefault      = "default"
	permissionModeUnrestricted = "unrestricted_filesystem"
	permissionModeFull         = "full_access"
	maxCatalogModels           = 100
	maxSelectionEntries        = 200
	catalogCacheFileName       = "model-catalog-cache.json"
	selectionFileName          = "model-selection.json"
	permissionModeFileName     = "permission-mode.json"
	thoughtLevelFileName       = "thought-level.json"
	modelProfilesFileName      = "model-profiles.json"
	defaultContextWindow       = 1_000_000
	defaultMaxOutputToken      = 100_000
)

type thinkingDisplayLevel struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// thinkingCapability is the hosted catalog metadata that lets Box-Agent accept
// _meta.raccoon_thinking_level for a model.
type thinkingCapability struct {
	Managed       bool                   `json:"managed"`
	Supported     bool                   `json:"supported"`
	CanDisable    bool                   `json:"can_disable"`
	DisplayLevels []thinkingDisplayLevel `json:"display_levels"`
	DefaultLevel  string                 `json:"default_level"`
}

type catalogModel struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	Description   string              `json:"description,omitempty"`
	ContextWindow int                 `json:"contextWindow,omitempty"`
	MaxTokens     int                 `json:"maxTokens,omitempty"`
	Thinking      *thinkingCapability `json:"thinking,omitempty"`
	Vision        bool                `json:"vision,omitempty"`
}

type catalogCache struct {
	FetchedAt int64          `json:"fetchedAt"`
	Models    []catalogModel `json:"models"`
}

type modelSelection struct {
	Model         string `json:"model"`
	ContextWindow int    `json:"contextWindow,omitempty"`
	MaxTokens     int    `json:"maxTokens,omitempty"`
}

type modelStore struct {
	mu sync.Mutex

	configDir string
	origin    string
	client    *http.Client

	defaultModel    string
	contextWindow   int
	maxOutputTokens int

	catalog         []catalogModel
	catalogAt       time.Time
	lastTry         time.Time
	selection       map[string]modelSelection
	permissionModes map[string]string
	thoughtLevels   map[string]string

	profileID       string
	profileRevision string
}

func newModelStore(configDir string) *modelStore {
	store := &modelStore{
		configDir:       configDir,
		origin:          modelOrigin(),
		client:          &http.Client{Timeout: catalogFetchTimeout},
		defaultModel:    defaultContextWindowModel(configDir),
		contextWindow:   configInt(configDir, "context_window", defaultContextWindow),
		maxOutputTokens: configInt(configDir, "max_output_tokens", defaultMaxOutputToken),
		selection:       map[string]modelSelection{},
		permissionModes: map[string]string{},
		thoughtLevels:   map[string]string{},
	}
	store.loadCache()
	store.loadSelection()
	store.loadPermissionModes()
	store.loadThoughtLevels()
	return store
}

func modelOrigin() string {
	origin := os.Getenv("XIAOHUANXIONG_LLM_ORIGIN")
	if origin == "" {
		origin = loginBase()
	}
	return strings.TrimRight(origin, "/")
}

// defaultContextWindowModel reads the model configured for the runtime, which
// is the value the agent uses when no binding is injected.
func defaultContextWindowModel(configDir string) string {
	if value := configString(configDir, "model"); value != "" {
		return value
	}
	return "raccoon-090dd3"
}

func configString(configDir, key string) string {
	raw, err := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, key+":")
		if !ok {
			continue
		}
		return strings.Trim(strings.TrimSpace(rest), `"'`)
	}
	return ""
}

func configInt(configDir, key string, fallback int) int {
	value, err := strconv.Atoi(configString(configDir, key))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func (s *modelStore) loadCache() {
	raw, err := os.ReadFile(filepath.Join(s.configDir, catalogCacheFileName))
	if err != nil {
		return
	}
	var cache catalogCache
	if json.Unmarshal(raw, &cache) != nil || len(cache.Models) == 0 {
		return
	}
	s.catalog = cache.Models
	s.catalogAt = time.Unix(cache.FetchedAt, 0)
	s.ensureProfileLocked()
}

func (s *modelStore) loadSelection() {
	raw, err := os.ReadFile(filepath.Join(s.configDir, selectionFileName))
	if err != nil {
		return
	}
	var selection map[string]modelSelection
	if json.Unmarshal(raw, &selection) != nil {
		return
	}
	for id, value := range selection {
		if id != "" && value.Model != "" {
			s.selection[id] = value
		}
	}
}

func (s *modelStore) saveSelectionLocked() {
	if len(s.selection) > maxSelectionEntries {
		// Old entries only matter while their session can be resumed; keep the
		// file bounded by dropping arbitrary entries down to half the cap.
		for id := range s.selection {
			delete(s.selection, id)
			if len(s.selection) <= maxSelectionEntries/2 {
				break
			}
		}
	}
	encoded, err := json.MarshalIndent(s.selection, "", "  ")
	if err != nil {
		return
	}
	atomicWrite(filepath.Join(s.configDir, selectionFileName), append(encoded, '\n'))
}

func (s *modelStore) loadPermissionModes() {
	raw, err := os.ReadFile(filepath.Join(s.configDir, permissionModeFileName))
	if err != nil {
		return
	}
	var modes map[string]string
	if json.Unmarshal(raw, &modes) != nil {
		return
	}
	for id, value := range modes {
		if id != "" && validPermissionMode(value) {
			s.permissionModes[id] = value
		}
	}
}

func (s *modelStore) savePermissionModesLocked() {
	if len(s.permissionModes) > maxSelectionEntries {
		for id := range s.permissionModes {
			delete(s.permissionModes, id)
			if len(s.permissionModes) <= maxSelectionEntries/2 {
				break
			}
		}
	}
	encoded, err := json.MarshalIndent(s.permissionModes, "", "  ")
	if err != nil {
		return
	}
	atomicWrite(filepath.Join(s.configDir, permissionModeFileName), append(encoded, '\n'))
}

func validPermissionMode(value string) bool {
	switch value {
	case permissionModeDefault, permissionModeUnrestricted, permissionModeFull:
		return true
	}
	return false
}

func (s *modelStore) permissionMode(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode, ok := s.permissionModes[sessionID]; ok && validPermissionMode(mode) {
		return mode
	}
	return permissionModeDefault
}

func (s *modelStore) selectPermissionMode(sessionID, mode string) bool {
	if !validPermissionMode(mode) {
		return false
	}
	s.mu.Lock()
	s.permissionModes[sessionID] = mode
	s.savePermissionModesLocked()
	s.mu.Unlock()
	return true
}

func (s *modelStore) loadThoughtLevels() {
	raw, err := os.ReadFile(filepath.Join(s.configDir, thoughtLevelFileName))
	if err != nil {
		return
	}
	var levels map[string]string
	if json.Unmarshal(raw, &levels) != nil {
		return
	}
	for id, value := range levels {
		if id != "" && value != "" {
			s.thoughtLevels[id] = value
		}
	}
}

func (s *modelStore) saveThoughtLevelsLocked() {
	if len(s.thoughtLevels) > maxSelectionEntries {
		for id := range s.thoughtLevels {
			delete(s.thoughtLevels, id)
			if len(s.thoughtLevels) <= maxSelectionEntries/2 {
				break
			}
		}
	}
	encoded, err := json.MarshalIndent(s.thoughtLevels, "", "  ")
	if err != nil {
		return
	}
	atomicWrite(filepath.Join(s.configDir, thoughtLevelFileName), append(encoded, '\n'))
}

var effortLevels = []string{"fast", "medium", "high", "xhigh", "max"}

func validEffortLevel(value string) bool {
	for _, level := range effortLevels {
		if value == level {
			return true
		}
	}
	return false
}

// thinkingForModelLocked returns the hosted capability for a model, if any.
// The caller must hold s.mu.
func (s *modelStore) thinkingForModelLocked(model string) *thinkingCapability {
	for _, candidate := range s.catalog {
		if candidate.ID == model {
			return candidate.Thinking
		}
	}
	return nil
}

func validThinkingValue(capability *thinkingCapability, value string) bool {
	if capability == nil {
		return validEffortLevel(value)
	}
	if value == "off" {
		return capability.CanDisable
	}
	for _, level := range capability.DisplayLevels {
		if level.Value == value {
			return true
		}
	}
	return false
}

func defaultThinkingValue(capability *thinkingCapability) string {
	if capability == nil {
		return "medium"
	}
	if validThinkingValue(capability, capability.DefaultLevel) {
		return capability.DefaultLevel
	}
	if capability.CanDisable {
		return "off"
	}
	if len(capability.DisplayLevels) > 0 {
		return capability.DisplayLevels[0].Value
	}
	return ""
}

// thoughtLevel returns the stored level, or the model's catalog default.
func (s *modelStore) thoughtLevel(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value := s.thoughtLevels[sessionID]; value != "" {
		return value
	}
	model := s.defaultModel
	if selection, ok := s.selection[sessionID]; ok && selection.Model != "" {
		model = selection.Model
	}
	return defaultThinkingValue(s.thinkingForModelLocked(model))
}

func (s *modelStore) selectThoughtLevel(sessionID, value string) bool {
	models := s.models()
	s.mu.Lock()
	defer s.mu.Unlock()
	model := s.defaultModel
	if selection, ok := s.selection[sessionID]; ok && selection.Model != "" {
		model = selection.Model
	}
	var capability *thinkingCapability
	for _, candidate := range models {
		if candidate.ID == model {
			capability = candidate.Thinking
			break
		}
	}
	if !validThinkingValue(capability, value) {
		return false
	}
	s.thoughtLevels[sessionID] = value
	s.saveThoughtLevelsLocked()
	return true
}

// thoughtMeta is the _meta fragment for the session's reasoning choice. It
// never emits both raccoon_thinking_level and reasoning_effort because the
// runtime rejects that combination.
func (s *modelStore) thoughtMeta(sessionID string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	level := s.thoughtLevels[sessionID]
	if level == "" {
		return nil
	}
	model := s.defaultModel
	if selection, ok := s.selection[sessionID]; ok && selection.Model != "" {
		model = selection.Model
	}
	capability := s.thinkingForModelLocked(model)
	if capability != nil && s.profileRevision != "" {
		if level == "off" && !capability.CanDisable {
			return nil
		}
		return map[string]any{"raccoon_thinking_level": level}
	}
	return map[string]any{"reasoning_effort": effortForLevel(level)}
}

func effortForLevel(level string) string {
	switch level {
	case "level_1", "level_2":
		return "fast"
	case "level_3":
		return "medium"
	case "level_4":
		return "high"
	case "level_5":
		return "max"
	}
	if validEffortLevel(level) {
		return level
	}
	return "medium"
}

// ensureProfileLocked freezes the catalog's thinking capabilities into the
// model-profile registry Box-Agent reads. Without this the runtime rejects
// raccoon_thinking_level ("requires a hosted catalog capability").
func (s *modelStore) ensureProfileLocked() {
	capabilities := map[string]thinkingCapability{}
	vision := map[string]bool{}
	for _, model := range s.catalog {
		if model.Thinking != nil && model.Thinking.Managed && model.Thinking.Supported {
			capabilities[model.ID] = *model.Thinking
		}
		vision[model.ID] = model.Vision
	}
	authFile := filepath.Join(s.configDir, "auth.json")
	apiBase := strings.TrimRight(configString(s.configDir, "api_base"), "/")
	if apiBase == "" {
		apiBase = strings.TrimRight(s.origin, "/") + "/api/web/llm/v2"
	}
	if len(capabilities) == 0 {
		s.profileID, s.profileRevision = "", ""
		return
	}
	if _, err := os.Stat(authFile); err != nil {
		s.profileID, s.profileRevision = "", ""
		return
	}
	canonical := map[string]any{
		"provider":              "openai",
		"apiBase":               apiBase,
		"authFile":              authFile,
		"defaultModel":          s.defaultModel,
		"contextWindow":         s.contextWindow,
		"maxTokens":             s.maxOutputTokens,
		"timeout":               1200,
		"raccoonThinkingModels": capabilities,
		"modelVision":           vision,
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		s.profileID, s.profileRevision = "", ""
		return
	}
	sum := sha256.Sum256(raw)
	revision := hex.EncodeToString(sum[:])
	profileID := "acp-native:" + revision[:16]
	profile := map[string]any{
		"profileId":             profileID,
		"profileRevision":       revision,
		"provider":              "openai",
		"apiBase":               apiBase,
		"apiKey":                "box-agent-auth-json",
		"authFile":              authFile,
		"defaultModel":          s.defaultModel,
		"contextWindow":         s.contextWindow,
		"maxTokens":             s.maxOutputTokens,
		"timeout":               1200,
		"raccoonThinkingModels": capabilities,
	}
	// imageInput belongs to the profile's default model only; the runtime
	// ignores it for other models. Declare it from the catalog's vision tag so
	// hosted models outside the runtime allowlist still accept image inputs.
	for _, model := range s.catalog {
		if model.ID == s.defaultModel {
			profile["imageInput"] = model.Vision
			break
		}
	}
	profiles := map[string]any{revision: profile}
	// A session may pin a different catalog model. Give each vision model its
	// own single-model revision so switching never inherits the default
	// model's capability declaration.
	for _, model := range s.catalog {
		if model.ID == s.defaultModel || !model.Vision {
			continue
		}
		variant := map[string]any{}
		for key, value := range profile {
			variant[key] = value
		}
		delete(variant, "profileId")
		delete(variant, "profileRevision")
		window, maxTokens := model.ContextWindow, model.MaxTokens
		if window <= 0 {
			window = s.contextWindow
		}
		if maxTokens <= 0 {
			maxTokens = s.maxOutputTokens
		}
		variant["defaultModel"] = model.ID
		variant["contextWindow"] = window
		variant["maxTokens"] = maxTokens
		variant["imageInput"] = true
		variantRaw, err := json.Marshal(variant)
		if err != nil {
			continue
		}
		variantSum := sha256.Sum256(variantRaw)
		variantRevision := hex.EncodeToString(variantSum[:])
		variant["profileId"] = "acp-native:" + variantRevision[:16]
		variant["profileRevision"] = variantRevision
		profiles[variantRevision] = variant
	}
	registry := map[string]any{
		"version":  1,
		"profiles": profiles,
	}
	encoded, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		s.profileID, s.profileRevision = "", ""
		return
	}
	encoded = append(encoded, '\n')
	path := filepath.Join(s.configDir, modelProfilesFileName)
	if existing, err := os.ReadFile(path); err == nil && string(existing) == string(encoded) {
		s.profileID, s.profileRevision = profileID, revision
		return
	}
	atomicWrite(path, encoded)
	s.profileID, s.profileRevision = profileID, revision
}

func (s *modelStore) saveCacheLocked() {
	encoded, err := json.Marshal(catalogCache{FetchedAt: s.catalogAt.Unix(), Models: s.catalog})
	if err != nil {
		return
	}
	atomicWrite(filepath.Join(s.configDir, catalogCacheFileName), append(encoded, '\n'))
}

func atomicWrite(path string, data []byte) {
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return
	}
	name := temp.Name()
	defer os.Remove(name)
	if temp.Chmod(0o600) != nil {
		temp.Close()
		return
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return
	}
	if err := temp.Close(); err != nil {
		return
	}
	_ = os.Rename(name, path)
}

func (s *modelStore) accessToken() string {
	raw, err := os.ReadFile(authPath(localState{configDir: s.configDir}))
	if err != nil {
		return ""
	}
	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.AccessToken)
}

// models returns the cached catalog, refreshing it when stale. Failures leave
// the previous list in place and are retried at most once a minute.
func (s *modelStore) models() []catalogModel {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.catalog) > 0 && time.Since(s.catalogAt) < catalogFreshFor {
		return append([]catalogModel(nil), s.catalog...)
	}
	if !s.lastTry.IsZero() && time.Since(s.lastTry) < catalogRetryAfter {
		return append([]catalogModel(nil), s.catalog...)
	}
	s.lastTry = time.Now()
	token := s.accessToken()
	if token == "" {
		return append([]catalogModel(nil), s.catalog...)
	}
	catalog, err := s.fetchCatalog(token)
	if err != nil || len(catalog) == 0 {
		return append([]catalogModel(nil), s.catalog...)
	}
	s.catalog = catalog
	s.catalogAt = time.Now()
	s.ensureProfileLocked()
	s.saveCacheLocked()
	return append([]catalogModel(nil), s.catalog...)
}

func (s *modelStore) fetchCatalog(token string) ([]catalogModel, error) {
	request, err := http.NewRequest(http.MethodGet, s.origin+catalogPath, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := s.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model catalog HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return parseCatalog(raw)
}

func parseCatalog(raw []byte) ([]catalogModel, error) {
	var envelope struct {
		Code *int `json:"code"`
		Data struct {
			Categories []struct {
				Type   string `json:"type"`
				Models []struct {
					Name   string   `json:"name"`
					Model  string   `json:"model_name"`
					Desc   string   `json:"description"`
					Tags   []string `json:"tags"`
					Params struct {
						ContextWindow   int                 `json:"context_window"`
						MaxTokens       int                 `json:"max_output_tokens"`
						RaccoonThinking *thinkingCapability `json:"raccoon_thinking"`
					} `json:"params"`
				} `json:"models"`
			} `json:"categories"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if envelope.Code != nil && *envelope.Code != 0 {
		return nil, errors.New("model catalog rejected")
	}
	models := make([]catalogModel, 0, 32)
	seen := map[string]bool{}
	for _, category := range envelope.Data.Categories {
		if category.Type != "chat" {
			continue
		}
		for _, item := range category.Models {
			id := strings.TrimSpace(item.Model)
			if id == "" {
				id = strings.TrimSpace(item.Name)
			}
			if id == "" || seen[id] || len(models) >= maxCatalogModels {
				continue
			}
			seen[id] = true
			description := strings.TrimSpace(item.Desc)
			if description == "" && len(item.Tags) > 0 {
				description = strings.Join(item.Tags, ", ")
			}
			if len(description) > 160 {
				description = description[:160]
			}
			vision := false
			for _, tag := range item.Tags {
				if strings.EqualFold(strings.TrimSpace(tag), "vision") {
					vision = true
					break
				}
			}
			models = append(models, catalogModel{
				ID:            id,
				Name:          firstNonEmpty(strings.TrimSpace(item.Name), id),
				Description:   description,
				ContextWindow: item.Params.ContextWindow,
				MaxTokens:     item.Params.MaxTokens,
				Thinking:      normalizeThinkingCapability(item.Params.RaccoonThinking),
				Vision:        vision,
			})
		}
	}
	return models, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func normalizeThinkingCapability(capability *thinkingCapability) *thinkingCapability {
	if capability == nil || !capability.Managed || !capability.Supported {
		return nil
	}
	levels := make([]thinkingDisplayLevel, 0, len(capability.DisplayLevels))
	for _, level := range capability.DisplayLevels {
		switch level.Value {
		case "level_1", "level_2", "level_3", "level_4", "level_5":
			if strings.TrimSpace(level.Label) != "" {
				levels = append(levels, thinkingDisplayLevel{Value: level.Value, Label: level.Label})
			}
		}
	}
	if len(levels) == 0 {
		return nil
	}
	normalized := *capability
	normalized.DisplayLevels = levels
	if !validThinkingValue(&normalized, normalized.DefaultLevel) {
		if normalized.CanDisable {
			normalized.DefaultLevel = "off"
		} else {
			normalized.DefaultLevel = levels[0].Value
		}
	}
	return &normalized
}

func (s *modelStore) selected(sessionID string) (modelSelection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	selection, ok := s.selection[sessionID]
	return selection, ok && selection.Model != ""
}

func (s *modelStore) selectModel(sessionID, model string) (modelSelection, bool) {
	models := s.models()
	if model == "" {
		return modelSelection{}, false
	}
	found := false
	for _, candidate := range models {
		if candidate.ID == model {
			found = true
			break
		}
	}
	if !found && model != s.defaultModel {
		return modelSelection{}, false
	}
	selection := modelSelection{Model: model}
	for _, candidate := range models {
		if candidate.ID == model {
			selection.ContextWindow = candidate.ContextWindow
			selection.MaxTokens = candidate.MaxTokens
			break
		}
	}
	if selection.ContextWindow <= 0 {
		selection.ContextWindow = s.contextWindow
	}
	if selection.MaxTokens <= 0 {
		selection.MaxTokens = s.maxOutputTokens
	}
	s.mu.Lock()
	s.selection[sessionID] = selection
	if level, ok := s.thoughtLevels[sessionID]; ok && level != "" && !validThinkingValue(s.thinkingForModelLocked(model), level) {
		delete(s.thoughtLevels, sessionID)
		s.saveThoughtLevelsLocked()
	}
	s.saveSelectionLocked()
	s.mu.Unlock()
	return selection, true
}

// binding returns the per-prompt llm_binding for a session. The default model
// also gets a binding so a generated model profile (and its thinking
// capabilities) is always in effect.
func (s *modelStore) binding(sessionID string) map[string]any {
	s.models()
	s.mu.Lock()
	defer s.mu.Unlock()
	selection, ok := s.selection[sessionID]
	if !ok || selection.Model == "" {
		selection = modelSelection{
			Model:         s.defaultModel,
			ContextWindow: s.contextWindow,
			MaxTokens:     s.maxOutputTokens,
		}
	}
	binding := map[string]any{
		"source":        "builtin",
		"model":         selection.Model,
		"contextWindow": selection.ContextWindow,
		"maxTokens":     selection.MaxTokens,
	}
	if s.profileRevision != "" {
		binding["source"] = "profile"
		binding["version"] = 2
		binding["profileId"] = s.profileID
		binding["profileRevision"] = s.profileRevision
		binding["routingMode"] = "manual"
		// A pinned vision model routes through its own single-model revision
		// so the runtime sees imageInput=true for that exact model.
		for _, model := range s.catalog {
			if model.ID != selection.Model || model.ID == s.defaultModel || !model.Vision {
				continue
			}
			if revision, id, ok := s.variantProfileLocked(model); ok {
				binding["profileId"] = id
				binding["profileRevision"] = revision
			}
			break
		}
	}
	return binding
}

// variantProfileLocked looks up a vision model's single-model profile revision
// as ensureProfileLocked wrote it. The caller must hold s.mu.
func (s *modelStore) variantProfileLocked(target catalogModel) (revision, id string, ok bool) {
	path := filepath.Join(s.configDir, modelProfilesFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	var registry struct {
		Profiles map[string]struct {
			ProfileID       string `json:"profileId"`
			ProfileRevision string `json:"profileRevision"`
			DefaultModel    string `json:"defaultModel"`
			ImageInput      *bool  `json:"imageInput"`
		} `json:"profiles"`
	}
	if json.Unmarshal(raw, &registry) != nil {
		return "", "", false
	}
	for key, profile := range registry.Profiles {
		if profile.DefaultModel == target.ID && profile.ImageInput != nil && *profile.ImageInput &&
			profile.ProfileRevision == key && profile.ProfileID != "" {
			return key, profile.ProfileID, true
		}
	}
	return "", "", false
}

type selectOption struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type configOption struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	Category     string         `json:"category,omitempty"`
	Type         string         `json:"type"`
	CurrentValue string         `json:"currentValue"`
	Options      []selectOption `json:"options"`
}

// configOptions publishes the model picker. The current value is the session's
// saved choice, or the runtime's configured model before any choice is made.
func (s *modelStore) configOptions(sessionID string) []configOption {
	current := s.defaultModel
	if selection, ok := s.selected(sessionID); ok {
		current = selection.Model
	}
	models := s.models()
	options := make([]selectOption, 0, len(models)+1)
	seen := map[string]bool{}
	for _, model := range models {
		if seen[model.ID] {
			continue
		}
		seen[model.ID] = true
		options = append(options, selectOption{Value: model.ID, Name: model.Name, Description: model.Description})
	}
	if !seen[current] {
		options = append([]selectOption{{Value: current, Name: current}}, options...)
	}
	return append([]configOption{
		{
			ID:           modelOptionID,
			Name:         "Model",
			Description:  "Model used for the next turn",
			Category:     "model",
			Type:         "select",
			CurrentValue: current,
			Options:      options,
		},
		{
			ID:           permissionModeOptionID,
			Name:         "Permission Mode",
			Description:  "Filesystem and approval scope for this session",
			Category:     "permissions",
			Type:         "select",
			CurrentValue: s.permissionMode(sessionID),
			Options: []selectOption{
				{Value: permissionModeDefault, Name: "Standard"},
				{Value: permissionModeUnrestricted, Name: "Extended"},
				{Value: permissionModeFull, Name: "Full"},
			},
		},
	}, s.thoughtOption(sessionID, models, current)...)
}

var effortLabels = map[string]string{
	"fast":   "Fast",
	"medium": "Medium",
	"high":   "High",
	"xhigh":  "Extra High",
	"max":    "Max",
}

func (s *modelStore) thoughtOption(sessionID string, models []catalogModel, model string) []configOption {
	var capability *thinkingCapability
	for _, candidate := range models {
		if candidate.ID == model {
			capability = candidate.Thinking
			break
		}
	}
	value := s.thoughtLevel(sessionID)
	if !validThinkingValue(capability, value) || value == "" {
		value = defaultThinkingValue(capability)
	}
	options := make([]selectOption, 0, len(effortLevels)+1)
	if capability != nil {
		if capability.CanDisable {
			options = append(options, selectOption{Value: "off", Name: "Off"})
		}
		for _, level := range capability.DisplayLevels {
			options = append(options, selectOption{Value: level.Value, Name: level.Label})
		}
	} else {
		for _, level := range effortLevels {
			options = append(options, selectOption{Value: level, Name: effortLabels[level]})
		}
	}
	if len(options) == 0 {
		return nil
	}
	return []configOption{{
		ID:           thoughtLevelOptionID,
		Name:         "Thinking",
		Description:  "Reasoning effort for the next turn",
		Category:     "thought_level",
		Type:         "select",
		CurrentValue: value,
		Options:      options,
	}}
}
