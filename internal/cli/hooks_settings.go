package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Agents read hooks from JSON files. Install merges ours into the chosen file
// and leaves everything else as it was; ours are recognised by their command,
// so install is idempotent and uninstall removes only them.

type hookScope string

const (
	scopeUser    hookScope = "user"    // every project on this machine
	scopeProject hookScope = "project" // this repo, shared via git
	scopeLocal   hookScope = "local"   // this checkout only
)

// hookEntry is one event registration: {"matcher": ..., "hooks": [...]}, or a
// bare command for agents without matcher groups.
type hookEntry struct {
	event   string
	matcher string
	role    string
	args    []string
	timeout time.Duration
	purpose string
}

// What an entry is for, whatever the agent calls the event.
const (
	roleApprove = "approve"
	roleNotice  = "notice"
	roleNotify  = "notify"
	roleStop    = "stop"
)

// command is the entry as a shell command line.
func (e hookEntry) command() string {
	quoted := make([]string, len(e.args))
	for i, a := range e.args {
		quoted[i] = shellQuote(a)
	}
	return strings.Join(quoted, " ")
}

func readSettings(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	// Windows PowerShell and Notepad save UTF-8 with a byte order mark.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON (comments are not supported, a rewrite would lose them), fix it first: %w", path, err)
	}
	return settings, nil
}

func writeSettings(path string, settings map[string]any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes(), 0o644)
}

// writeFileAtomic replaces the file atomically. The temp file gets a random name
// with O_EXCL (a planted symlink can't redirect the write), and a settings
// file that is itself a symlink (dotfiles setups) is updated in place at its
// target instead of being replaced by a regular file.
func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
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

func (ag *hookAgent) isOurs(h any) bool {
	m, ok := h.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := m["command"].(string)
	return strings.Contains(cmd, ag.marker())
}

// removeOurHooks drops our commands from every event, then any registration
// or event left empty by that. Reports how many commands were removed.
func (ag *hookAgent) removeHooks(settings map[string]any) int {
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
			if ag.isOurs(entry) {
				removed++
				continue
			}
			list, nested := entry["hooks"].([]any)
			if !nested {
				kept = append(kept, entry)
				continue
			}
			others := make([]any, 0, len(list))
			for _, h := range list {
				if ag.isOurs(h) {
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

func (ag *hookAgent) addHooks(settings map[string]any, entries []hookEntry) {
	if _, ok := settings["version"]; ag.versioned && !ok {
		settings["version"] = 1
	}
	hooks, ok := settings["hooks"].(map[string]any)
	if !ok {
		hooks = map[string]any{}
		settings["hooks"] = hooks
	}
	for _, e := range entries {
		list, _ := hooks[e.event].([]any)
		cmd := map[string]any{"type": "command", "command": e.command()}
		if e.timeout > 0 {
			cmd[ag.timeoutKey] = ag.timeout(e.timeout)
		}
		reg := cmd
		if !ag.flat {
			reg = map[string]any{"hooks": []any{cmd}}
		}
		if e.matcher != "" {
			reg["matcher"] = e.matcher
		}
		hooks[e.event] = append(list, reg)
	}
}

// installedEvents lists the events our hooks are registered for.
func (ag *hookAgent) installedEvents(settings map[string]any) []string {
	hooks, _ := settings["hooks"].(map[string]any)
	out := []string{}
	for event, raw := range hooks {
		entries, _ := raw.([]any)
		if slices.ContainsFunc(entries, func(e any) bool {
			entry, _ := e.(map[string]any)
			list, _ := entry["hooks"].([]any)
			return ag.isOurs(e) || slices.ContainsFunc(list, ag.isOurs)
		}) {
			out = append(out, event)
		}
	}
	sort.Strings(out)
	return out
}

// emptyOwnFile: nothing but the version is left in a file only we write.
func (ag *hookAgent) emptyOwnFile(settings map[string]any) bool {
	if !ag.ownFile {
		return false
	}
	for k := range settings {
		if k != "version" {
			return false
		}
	}
	return true
}
