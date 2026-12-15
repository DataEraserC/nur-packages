package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// fileStore keeps one JSON snapshot per session under the proxy's state root.
type fileStore struct {
	root string
}

func newStore(root string) *fileStore {
	return &fileStore{root: filepath.Join(root, "sessions")}
}

func (s *fileStore) load(sessionID string) (prefs, bool) {
	if sessionID == "" {
		return prefs{}, false
	}
	data, err := os.ReadFile(s.path(sessionID))
	if err != nil {
		return prefs{}, false
	}
	var p prefs
	if err := json.Unmarshal(data, &p); err != nil {
		return prefs{}, false
	}
	if p.Permissions == nil {
		p.Permissions = map[string]string{}
	}
	return p.normalized(), true
}

func (s *fileStore) save(sessionID string, p prefs) error {
	if sessionID == "" {
		return errors.New("empty session id")
	}
	if p.Permissions == nil {
		p.Permissions = map[string]string{}
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.root, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(encoded, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path(sessionID))
}

// path maps a session id to a file name. Ids normally look like ses_<hex>, but
// the proxy must not build a path out of whatever the client sends.
func (s *fileStore) path(sessionID string) string {
	return filepath.Join(s.root, safeName(sessionID)+".json")
}

func safeName(id string) string {
	if len(id) <= 128 && id != "" {
		ok := true
		for _, r := range id {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
				continue
			}
			ok = false
			break
		}
		if ok && !strings.HasPrefix(id, ".") {
			return id
		}
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}
