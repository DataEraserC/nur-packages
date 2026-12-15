package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// sharedEntries stay account-wide: the session database holds the history a
// chat resumes, login state must be one copy, and session artifacts are keyed
// by session ID so only one kernel writes each.
//
// permission/ and sandbox/ are the point of this package: they hold the bash
// mode, the permission rules, and the sandbox policy, and the kernel keeps
// them per data directory. Each proxy run gets its own copies.
var (
	privateStorageDirs = map[string]bool{"permission": true, "sandbox": true}
	// log is left out on purpose: the kernel creates it, and one file per run
	// keeps a crashed chat's log readable.
	symlinkSkipped = map[string]bool{"log": true}
	// sharedSeeds are the account files the kernel writes through. They are
	// created empty when the account has never run, so the links prepared
	// below have a target and the first chat's history and login state survive
	// the run directory being removed.
	sharedSeeds = map[string]string{
		"settings.json":             "{}\n",
		"auth.json":                 "{}\n",
		"opencode.db":               "",
		"opencode.db-wal":           "",
		"opencode.db-shm":           "",
		"cron/scheduled_tasks.json": "{\"tasks\":[]}\n",
	}
)

// runDir is one kernel's private view of the account data directory.
type runDir struct {
	dir    string // KERNEL_DATA_DIR
	config string // OPENCODE_CONFIG
	root   string // parent of dir, removed on cleanup unless kept
}

func (r *runDir) cleanup() {
	if r == nil || r.dir == "" {
		return
	}
	if os.Getenv("CODEARTS_ACP_KEEP_RUN") != "" {
		return
	}
	_ = os.RemoveAll(r.dir)
}

// baseDataDir is the account-wide directory the kernel would use without the
// proxy.
func baseDataDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("KERNEL_DATA_DIR")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".codeartsdoer", "cli-data"), nil
}

// stateRoot holds the per-session preference snapshots and the run
// directories. It sits beside the account's data directory, inside the tree
// the sandbox keeps for that account: a chat's snapshots must outlive the chat
// process, and $XDG_STATE_HOME is not part of an instance's preserved state.
func stateRoot(base string) string {
	if dir := strings.TrimSpace(os.Getenv("CODEARTS_ACP_PROXY_STATE")); dir != "" {
		return dir
	}
	if base == "" {
		base = filepath.Join(os.TempDir(), "codearts-acp-proxy", "cli-data")
	}
	return filepath.Join(filepath.Dir(base), "codearts-acp-proxy")
}

// prepareRunDir builds the private data directory for one kernel: copies of
// permission/ and sandbox/, links to everything else the account owns, and a
// config file so the kernel can resolve its config directory.
func prepareRunDir(base, root string, pid int) (*runDir, error) {
	if base == "" {
		return nil, errors.New("empty base data directory")
	}
	dir := filepath.Join(root, "runs", fmt.Sprintf("%d-%d", pid, nanos()))
	if err := os.MkdirAll(filepath.Join(dir, "storage"), 0o700); err != nil {
		return nil, err
	}

	if err := seedBase(base); err != nil {
		return nil, err
	}
	pruneRuns(root)
	entries, err := os.ReadDir(base)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if symlinkSkipped[name] {
			continue
		}
		src := filepath.Join(base, name)
		dst := filepath.Join(dir, name)
		if name != "storage" {
			if err := os.Symlink(src, dst); err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
			continue
		}
		children, err := os.ReadDir(src)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			childName := child.Name()
			childSrc := filepath.Join(src, childName)
			childDst := filepath.Join(dir, "storage", childName)
			if privateStorageDirs[childName] {
				if err := copyTree(childSrc, childDst); err != nil {
					return nil, err
				}
				continue
			}
			if err := os.Symlink(childSrc, childDst); err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		}
	}
	// The kernel creates these on demand, but the sandbox network-policy
	// setter fails when the sandbox config file is absent.
	for name := range privateStorageDirs {
		if err := os.MkdirAll(filepath.Join(dir, "storage", name), 0o700); err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "storage", "sandbox", "config.json")); err != nil {
		if err := os.WriteFile(filepath.Join(dir, "storage", "sandbox", "config.json"), []byte(`{"network_policy":"deny_all"}`), 0o600); err != nil {
			return nil, err
		}
	}

	run := &runDir{dir: dir, root: root}
	run.config = configPath(dir)
	return run, nil
}

// pruneRuns removes run directories left behind by killed processes. A live
// run's directory is younger than any process still holding it, so an age
// cutoff is enough and needs no PID check.
func pruneRuns(root string) {
	runs := filepath.Join(root, "runs")
	entries, err := os.ReadDir(runs)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour).UnixNano()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		stampText := entry.Name()
		if at := strings.LastIndexByte(stampText, '-'); at >= 0 {
			stampText = stampText[at+1:]
		}
		stamp, err := strconv.ParseInt(stampText, 10, 64)
		if err != nil || stamp > cutoff {
			continue
		}
		_ = os.RemoveAll(filepath.Join(runs, entry.Name()))
	}
}

// seedBase creates the account files the run directory links to. Without it
// the first run of a fresh account would write its session database, login
// state and scheduled tasks inside the run directory, and losing that
// directory at exit would lose them too.
func seedBase(base string) error {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	for name, content := range sharedSeeds {
		path := filepath.Join(base, name)
		if _, err := os.Lstat(path); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// configPath returns the file the kernel should treat as its config. The
// sandbox manager only uses the directory, but pointing at the kernel's own
// config file keeps plugin and MCP resolution unchanged. The vendor launcher
// sets OPENCODE_CONFIG itself, so this is the fallback for a caller that runs
// the kernel directly.
func configPath(dir string) string {
	if p := os.Getenv("OPENCODE_CONFIG"); p != "" {
		return p
	}
	configDir := kernelConfigDir()
	for _, name := range kernelConfigNames() {
		candidate := filepath.Join(configDir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	p := filepath.Join(dir, "opencode.json")
	_ = os.WriteFile(p, []byte("{}\n"), 0o600)
	return p
}

// kernelConfigNames lists the config file names to try, in the order the
// kernel tries them: an OPENCODE_CONFIG_FILE override, then the PLUGIN_ENV
// family, then every name the vendor releases have used.
func kernelConfigNames() []string {
	var names []string
	if value := os.Getenv("OPENCODE_CONFIG_FILE"); value != "" {
		for _, item := range strings.Split(value, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				names = append(names, trimmed)
			}
		}
	}
	if os.Getenv("PLUGIN_ENV") == "hc" {
		names = append(names, "codearts.jsonc", "codearts.json")
	}
	return append(names, "codearts_cli.jsonc", "codearts_cli.json", "codeagent.jsonc", "codeagent.json")
}

// kernelConfigDir mirrors the launcher's KERNEL_CONFIG_DIR default rather than
// landing on opencode's directory: opencode.json carries keys this kernel
// rejects, so picking it up breaks startup.
func kernelConfigDir() string {
	if dir := os.Getenv("KERNEL_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	if scenario := os.Getenv("SCENARIO"); scenario != "" && scenario != "opencode" {
		return filepath.Join(home, "."+scenario)
	}
	if _, err := os.Stat(filepath.Join(home, ".codeartsdoer")); err == nil {
		return filepath.Join(home, ".codeartsdoer")
	}
	return filepath.Join(home, ".config", "opencode")
}

// nanos is part of the run directory name, so two runs that reuse a PID still
// get separate directories.
func nanos() int64 {
	return time.Now().UnixNano()
}

// copyTree copies a directory recursively. Two levels are enough for the
// kernel's storage layout (storage/<area>/<file>), but the walk does not care.
func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.MkdirAll(dst, 0o700)
		}
		return err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, info.Mode().Perm())
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := copyTree(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}
