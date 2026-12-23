package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// hookAgent describes how one agent stores its hooks and what they can do.
// Agents differ in file, nesting and units, but every hook runs the same
// `pocketalert hook <agent> <event>`.
type hookAgent struct {
	name    string
	label   string
	aliases []string
	files   map[hookScope]func() (string, error)

	// approveEvent is set only for agents whose hook fires when the agent is
	// about to ask and accepts an answer. Hooks that run before every tool
	// call (Copilot's permissionRequest, Cursor's beforeShellExecution) would
	// push for each command, so those agents only get notifications.
	approveEvent string
	notifyEvent  string
	stopEvent    string

	// notifyMatcher filters notifications while approvals are on;
	// promptMatcher also covers permission prompts. An empty notifyMatcher
	// means the agent has nothing left to notify about.
	notifyMatcher string
	promptMatcher string
	// ownNotify: the notify event is separate from permission prompts, so it
	// needs no matcher and the prompts need a push of their own.
	ownNotify bool

	flat       bool // an event lists commands directly, without matcher groups
	versioned  bool // the file needs "version": 1
	ownFile    bool // the file holds only our hooks
	timeoutKey string
	timeout    func(time.Duration) int

	// render writes the hooks as a file of their own instead of entries in a
	// JSON settings file.
	render   func([]hookEntry) ([]byte, error)
	fileMode fs.FileMode

	// plainDecision: answers are {"decision": "approve" | "block"}, not Claude
	// Code's nested object.
	plainDecision bool
	// ack is printed by hooks of agents that expect JSON even when there is
	// nothing to decide.
	ack string

	// tools maps the agent's tool names to the ones describeToolCall knows.
	tools map[string]string
	// after says what the user has to do for the hooks to load.
	after string
}

func timeoutSeconds(d time.Duration) int { return int(d / time.Second) }

func timeoutMillis(d time.Duration) int { return int(d / time.Millisecond) }

// Qwen Code reads values from 1000 up as milliseconds.
func timeoutQwen(d time.Duration) int {
	if s := timeoutSeconds(d); s < 1000 {
		return s
	}
	return timeoutMillis(d)
}

func inHome(envDir, dotDir string, file ...string) func() (string, error) {
	return func() (string, error) {
		dir := ""
		if envDir != "" {
			dir = os.Getenv(envDir)
		}
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(home, dotDir)
		}
		return filepath.Join(append([]string{dir}, file...)...), nil
	}
}

// openCodeUserFile: OpenCode follows XDG on every system, Windows included.
func openCodeUserFile() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "opencode", "plugins", "pocketalert.js"), nil
}

func devinUserFile() (string, error) {
	if dir := os.Getenv("APPDATA"); runtime.GOOS == "windows" && dir != "" {
		return filepath.Join(dir, "devin", "config.json"), nil
	}
	return inHome("", ".config", "devin", "config.json")()
}

func inProject(parts ...string) func() (string, error) {
	return func() (string, error) { return filepath.Join(parts...), nil }
}

var claudeAgent = &hookAgent{
	name:    hookAgentClaude,
	label:   "Claude Code",
	aliases: []string{"claude"},
	files: map[hookScope]func() (string, error){
		scopeUser:    inHome("CLAUDE_CONFIG_DIR", ".claude", "settings.json"),
		scopeProject: inProject(".claude", "settings.json"),
		scopeLocal:   inProject(".claude", "settings.local.json"),
	},
	approveEvent:  hookEventPermission,
	notifyEvent:   hookEventNotification,
	stopEvent:     hookEventStop,
	notifyMatcher: "elicitation_dialog",
	promptMatcher: "permission_prompt|elicitation_dialog",
	timeoutKey:    "timeout",
	timeout:       timeoutSeconds,
	after:         "Restart Claude Code (or open /hooks) to load them.",
}

var hookAgents = []*hookAgent{
	claudeAgent,
	{
		name:  "codex",
		label: "Codex",
		files: map[hookScope]func() (string, error){
			scopeUser:    inHome("CODEX_HOME", ".codex", "hooks.json"),
			scopeProject: inProject(".codex", "hooks.json"),
		},
		approveEvent: hookEventPermission,
		stopEvent:    hookEventStop,
		timeoutKey:   "timeout",
		timeout:      timeoutSeconds,
		after:        "Restart Codex, open /hooks and trust the Pocket Alert hooks. Codex skips them until you do, and asks again after every change.",
	},
	{
		name:    "qwen-code",
		label:   "Qwen Code",
		aliases: []string{"qwen"},
		files: map[hookScope]func() (string, error){
			scopeUser:    inHome("", ".qwen", "settings.json"),
			scopeProject: inProject(".qwen", "settings.json"),
		},
		approveEvent:  hookEventPermission,
		notifyEvent:   hookEventNotification,
		stopEvent:     hookEventStop,
		promptMatcher: "permission_prompt",
		timeoutKey:    "timeout",
		timeout:       timeoutQwen,
		tools: map[string]string{
			"run_shell_command": "Bash",
			"write_file":        "Write",
			"edit":              "Edit",
			"notebook_edit":     "NotebookEdit",
			"web_fetch":         "WebFetch",
		},
		after: "Restart Qwen Code to load them.",
	},
	{
		name:    "gemini-cli",
		label:   "Gemini CLI",
		aliases: []string{"gemini"},
		files: map[hookScope]func() (string, error){
			scopeUser:    inHome("", ".gemini", "settings.json"),
			scopeProject: inProject(".gemini", "settings.json"),
		},
		notifyEvent:   hookEventNotification,
		stopEvent:     "AfterAgent",
		promptMatcher: "ToolPermission",
		timeoutKey:    "timeout",
		timeout:       timeoutMillis,
		after:         "Restart Gemini CLI to load them.",
	},
	{
		name:    "copilot",
		label:   "Copilot CLI",
		aliases: []string{"copilot-cli"},
		files: map[hookScope]func() (string, error){
			scopeUser:    inHome("COPILOT_HOME", ".copilot", "hooks", "pocketalert.json"),
			scopeProject: inProject(".github", "hooks", "pocketalert.json"),
		},
		notifyEvent:   "notification",
		stopEvent:     "agentStop",
		promptMatcher: "permission_prompt|elicitation_dialog",
		flat:          true,
		versioned:     true,
		ownFile:       true,
		timeoutKey:    "timeoutSec",
		timeout:       timeoutSeconds,
		after:         "Restart Copilot CLI to load them.",
	},
	{
		name:    "droid",
		label:   "Factory Droid",
		aliases: []string{"factory"},
		// settings.local.json is the one file whose hooks are always added to
		// the others: an event in hooks.json replaces the same event in
		// settings.json, so writing either could switch off the user's hooks.
		files: map[hookScope]func() (string, error){
			scopeUser:  inHome("", ".factory", "settings.local.json"),
			scopeLocal: inProject(".factory", "settings.local.json"),
		},
		notifyEvent:   hookEventNotification,
		stopEvent:     hookEventStop,
		promptMatcher: "permission_prompt|elicitation_dialog",
		timeoutKey:    "timeout",
		timeout:       timeoutSeconds,
		after:         "Droid picks them up without a restart.",
	},
	{
		name:  "cursor",
		label: "Cursor",
		files: map[hookScope]func() (string, error){
			scopeUser:    inHome("", ".cursor", "hooks.json"),
			scopeProject: inProject(".cursor", "hooks.json"),
		},
		stopEvent:  "stop",
		flat:       true,
		versioned:  true,
		timeoutKey: "timeout",
		timeout:    timeoutSeconds,
		after:      "Restart Cursor if the hooks don't show up in its settings.",
	},
	{
		name:  "opencode",
		label: "OpenCode",
		files: map[hookScope]func() (string, error){
			scopeUser:    openCodeUserFile,
			scopeProject: inProject(".opencode", "plugins", "pocketalert.js"),
		},
		approveEvent:  "permission.asked",
		notifyEvent:   "question.asked",
		stopEvent:     "session.idle",
		ownNotify:     true,
		render:        renderOpenCode,
		fileMode:      0o644,
		plainDecision: true,
		tools: map[string]string{
			"bash":      "Bash",
			"shell":     "Bash",
			"write":     "Write",
			"edit":      "Edit",
			"patch":     "apply_patch",
			"webfetch":  "WebFetch",
			"websearch": "WebSearch",
		},
		after: "Restart OpenCode to load them.",
	},
	{
		// Windsurf is Devin Desktop now; it shares hooks with Devin CLI.
		name:    "devin",
		label:   "Devin",
		aliases: []string{"windsurf", "devin-desktop", "devin-cli"},
		files: map[hookScope]func() (string, error){
			scopeUser:    devinUserFile,
			scopeProject: inProject(".devin", "config.json"),
			scopeLocal:   inProject(".devin", "config.local.json"),
		},
		approveEvent:  hookEventPermission,
		stopEvent:     hookEventStop,
		timeoutKey:    "timeout",
		timeout:       timeoutSeconds,
		plainDecision: true,
		tools: map[string]string{
			"exec":          "Bash",
			"write":         "Write",
			"edit":          "Edit",
			"notebook_edit": "NotebookEdit",
			"webfetch":      "WebFetch",
		},
		after: "Start a new Devin session to load them; /hooks lists what is loaded.",
	},
	{
		name:  "cline",
		label: "Cline",
		files: map[hookScope]func() (string, error){
			scopeUser:    inHome("", "Documents", "Cline", "Hooks", clineFile()),
			scopeProject: inProject(".clinerules", "hooks", clineFile()),
		},
		stopEvent: "TaskComplete",
		render:    renderCline,
		fileMode:  0o755,
		ack:       `{"cancel":false,"contextModification":"","errorMessage":""}`,
		after:     "Cline runs it from the next task on. Hooks must be on in Cline's settings, which is the default.",
	},
}

func hookAgentNames() string {
	names := make([]string, len(hookAgents))
	for i, a := range hookAgents {
		names[i] = a.name
	}
	return strings.Join(names, ", ")
}

func findHookAgent(name string) (*hookAgent, error) {
	want := strings.ToLower(strings.TrimSpace(name))
	for _, a := range hookAgents {
		if a.name == want {
			return a, nil
		}
		for _, alias := range a.aliases {
			if alias == want {
				return a, nil
			}
		}
	}
	return nil, fmt.Errorf("--agent %q is not supported; supported: %s", name, hookAgentNames())
}

// scopes lists where this agent keeps hooks, in display order.
func (ag *hookAgent) scopes() []hookScope {
	var out []hookScope
	for _, s := range []hookScope{scopeUser, scopeProject, scopeLocal} {
		if ag.files[s] != nil {
			out = append(out, s)
		}
	}
	return out
}

func (ag *hookAgent) settingsPath(scope hookScope) (string, error) {
	if f := ag.files[scope]; f != nil {
		return f()
	}
	names := make([]string, 0, 3)
	for _, s := range ag.scopes() {
		names = append(names, string(s))
	}
	return "", fmt.Errorf("--scope for %s must be %s", ag.label, strings.Join(names, " or "))
}

func (ag *hookAgent) marker() string { return " hook " + ag.name + " " }

func (ag *hookAgent) canonicalTool(name string) string {
	if t := ag.tools[name]; t != "" {
		return t
	}
	return name
}
