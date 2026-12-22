package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Claude Code reads hooks from settings.json files. Install merges ours into
// the chosen file and leaves everything else as it was; ours are recognised
// by their command, so install is idempotent and uninstall removes only them.

const hookCommandMarker = " hook claude-code "

type hookScope string

const (
	scopeUser    hookScope = "user"    // ~/.claude/settings.json
	scopeProject hookScope = "project" // .claude/settings.json, shared via git
	scopeLocal   hookScope = "local"   // .claude/settings.local.json, this checkout only
)

func claudeSettingsPath(scope hookScope) (string, error) {
	switch scope {
	case scopeUser:
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(home, ".claude")
		}
		return filepath.Join(dir, "settings.json"), nil
	case scopeProject:
		return filepath.Join(".claude", "settings.json"), nil
	case scopeLocal:
		return filepath.Join(".claude", "settings.local.json"), nil
	}
	return "", fmt.Errorf("--scope must be user, project or local")
}

// hookEntry is one event registration: {"matcher": ..., "hooks": [...]}.
type hookEntry struct {
	event   string
	matcher string
	command string
	timeout int // seconds
}

func readSettings(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON, fix it first: %w", path, err)
	}
	return settings, nil
}

// writeSettings replaces the file atomically. The temp file gets a random name
// with O_EXCL (a planted symlink can't redirect the write), and a settings
// file that is itself a symlink (dotfiles setups) is updated in place at its
// target instead of being replaced by a regular file.
func writeSettings(path string, settings map[string]any) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func isOurHook(h any) bool {
	m, ok := h.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := m["command"].(string)
	return strings.Contains(cmd, hookCommandMarker)
}

// removeOurHooks drops our commands from every event, then any registration
// or event left empty by that. Reports how many commands were removed.
func removeOurHooks(settings map[string]any) int {
	hooks, ok := settings["hooks"].(map[string]any)
	if !ok {
		return 0
	}
	removed := 0
	for event, raw := range hooks {
		entries, ok := raw.([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(entries))
		for _, e := range entries {
			entry, ok := e.(map[string]any)
			if !ok {
				kept = append(kept, e)
				continue
			}
			list, _ := entry["hooks"].([]any)
			others := make([]any, 0, len(list))
			for _, h := range list {
				if isOurHook(h) {
					removed++
					continue
				}
				others = append(others, h)
			}
			if len(others) == 0 && len(list) > 0 {
				continue
			}
			entry["hooks"] = others
			kept = append(kept, entry)
		}
		if len(kept) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = kept
		}
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	}
	return removed
}

func addHooks(settings map[string]any, entries []hookEntry) {
	hooks, ok := settings["hooks"].(map[string]any)
	if !ok {
		hooks = map[string]any{}
		settings["hooks"] = hooks
	}
	for _, e := range entries {
		list, _ := hooks[e.event].([]any)
		cmd := map[string]any{"type": "command", "command": e.command}
		if e.timeout > 0 {
			cmd["timeout"] = e.timeout
		}
		reg := map[string]any{"hooks": []any{cmd}}
		if e.matcher != "" {
			reg["matcher"] = e.matcher
		}
		hooks[e.event] = append(list, reg)
	}
}

// ourHooks lists the events and matchers of our installed hooks.
func ourHooks(settings map[string]any) []hookEntry {
	hooks, _ := settings["hooks"].(map[string]any)
	var out []hookEntry
	for event, raw := range hooks {
		entries, _ := raw.([]any)
		for _, e := range entries {
			entry, _ := e.(map[string]any)
			matcher, _ := entry["matcher"].(string)
			list, _ := entry["hooks"].([]any)
			for _, h := range list {
				if isOurHook(h) {
					m := h.(map[string]any)
					cmd, _ := m["command"].(string)
					timeout, _ := m["timeout"].(float64)
					out = append(out, hookEntry{event: event, matcher: matcher, command: cmd, timeout: int(timeout)})
				}
			}
		}
	}
	return out
}
