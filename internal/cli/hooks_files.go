package cli

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"runtime"
	"strings"
)

// Some agents load hooks as a file of their own (an OpenCode plugin, a Cline
// hook script) instead of an entry in a settings file. We write the whole file
// and recognise it by a line in its header, so a file somebody else wrote is
// never replaced or deleted.

const generatedMark = "pocketalert-hooks:"

var generatedLine = regexp.MustCompile(`(?m)^(?://|#) ` + generatedMark + ` (.+)$`)

// generatedEvents returns the events of a file we wrote. exists is true for any
// file at path, ours or not.
func generatedEvents(path string) (events []string, exists bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	m := generatedLine.FindSubmatch(data)
	if m == nil {
		return []string{}, true, nil
	}
	return strings.Split(strings.TrimSpace(string(m[1])), ", "), true, nil
}

func eventNames(entries []hookEntry) string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.event
	}
	return strings.Join(names, ", ")
}

//go:embed opencode_plugin.js
var openCodePlugin string

// renderOpenCode fills the plugin with the commands to run. They are argument
// lists: the plugin starts them without a shell.
func renderOpenCode(entries []hookEntry) ([]byte, error) {
	commands := map[string][]string{}
	for _, e := range entries {
		commands[e.role] = e.args
	}
	if approve, ok := commands[roleApprove]; ok {
		// For requests that can't be shown in full.
		commands[roleNotice] = noticeArgs(approve)
	}
	list, err := json.Marshal(commands)
	if err != nil {
		return nil, err
	}
	return []byte("// " + generatedMark + " " + eventNames(entries) + "\n" +
		strings.Replace(openCodePlugin, "__COMMANDS__", string(list), 1)), nil
}

// Cline runs an executable named after the event; on Windows a .ps1 file.
func clineFile() string {
	if runtime.GOOS == "windows" {
		return "TaskComplete.ps1"
	}
	return "TaskComplete"
}

func renderCline(entries []hookEntry) ([]byte, error) {
	return clineScript(entries, runtime.GOOS), nil
}

func clineScript(entries []hookEntry, goos string) []byte {
	var b bytes.Buffer
	if goos != "windows" {
		b.WriteString("#!/bin/sh\n")
	}
	fmt.Fprintf(&b, "# %s %s\n", generatedMark, eventNames(entries))
	b.WriteString("# Created by \"pocketalert hooks install --agent cline\".\n")
	for _, e := range entries {
		if goos == "windows" {
			// Without this, Windows PowerShell passes non-ASCII text on as "?".
			b.WriteString("[Console]::InputEncoding = [Text.UTF8Encoding]::new($false)\n")
			b.WriteString("$OutputEncoding = [Text.UTF8Encoding]::new($false)\n")
			fmt.Fprintf(&b, "[Console]::In.ReadToEnd() | & %s\n", powerShellCommand(e.args))
		} else {
			fmt.Fprintf(&b, "exec %s\n", e.command())
		}
	}
	return b.Bytes()
}

func powerShellCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", "''") + "'"
	}
	return strings.Join(quoted, " ")
}

// install writes our hooks for the chosen scope and reports whether some were
// there before, and which events are registered now.
func (ag *hookAgent) install(path string, entries []hookEntry) (replaced bool, events []string, err error) {
	if ag.render != nil {
		old, exists, err := generatedEvents(path)
		if err != nil {
			return false, nil, err
		}
		if exists && len(old) == 0 {
			return false, nil, fmt.Errorf("%s already exists and Pocket Alert did not create it, so it was left alone. Move it away and run this again, or call `%s` from it", path, entries[0].command())
		}
		data, err := ag.render(entries)
		if err != nil {
			return false, nil, err
		}
		if err := writeFileAtomic(path, data, ag.fileMode); err != nil {
			return false, nil, err
		}
		events, _, err = generatedEvents(path)
		return exists, events, err
	}
	settings, err := readSettings(path)
	if err != nil {
		return false, nil, err
	}
	removed := ag.removeHooks(settings)
	ag.addHooks(settings, entries)
	if err := writeSettings(path, settings); err != nil {
		return false, nil, err
	}
	return removed > 0, ag.installedEvents(settings), nil
}

func (ag *hookAgent) uninstall(path string) (removed int, err error) {
	if ag.render != nil {
		events, _, err := generatedEvents(path)
		if err != nil || len(events) == 0 {
			return 0, err
		}
		return len(events), os.Remove(path)
	}
	settings, err := readSettings(path)
	if err != nil {
		return 0, err
	}
	if removed = ag.removeHooks(settings); removed == 0 {
		return 0, nil
	}
	if ag.emptyOwnFile(settings) {
		return removed, os.Remove(path)
	}
	return removed, writeSettings(path, settings)
}

func (ag *hookAgent) installed(path string) ([]string, error) {
	if ag.render != nil {
		events, _, err := generatedEvents(path)
		return events, err
	}
	settings, err := readSettings(path)
	if err != nil {
		return nil, err
	}
	return ag.installedEvents(settings), nil
}
