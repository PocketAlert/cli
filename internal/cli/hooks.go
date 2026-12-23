package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PocketAlert/cli/internal/api"
	"github.com/spf13/cobra"
)

const (
	hookAgentClaude = "claude-code"

	hookEventPermission   = "PermissionRequest"
	hookEventNotification = "Notification"
	hookEventStop         = "Stop"

	approvalDefaultTimeout = 10 * time.Minute
	approvalMinTimeout     = 30 * time.Second
	approvalMaxTimeout     = time.Hour

	// Kept under common proxy read timeouts; the hook keeps asking until the
	// question closes.
	approvalPollSlice = 25
	// Claude Code kills a hook at its timeout, so it gets room beyond the
	// question to report the outcome.
	hookTimeoutMargin = 60
)

var askPollGap = time.Second

const askCreateTimeout = 20 * time.Second

type hooksOpts struct {
	agent       string
	scope       string
	application string
	device      string
	timeout     time.Duration
	onTimeout   string
	noApprove   bool
	noNotify    bool
	noStop      bool
}

func (a *app) hooksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hooks",
		Short: "Approve AI agent actions from your phone (Claude Code hooks)",
		Long: `Connect Claude Code to Pocket Alert.

Once installed, a permission prompt in Claude Code becomes a push with
Approve / Deny / Reply buttons, and you get a push when Claude needs input or
finishes a turn. Replying with text denies the action and passes your text
to Claude as the reason.

No answer before --timeout counts as Deny (or, with --on-timeout ask, falls
back to the prompt in the terminal). If the API can't be reached, the hook
steps aside and Claude Code asks in the terminal as usual.`,
	}
	cmd.AddCommand(a.hooksInstallCmd(), a.hooksUninstallCmd(), a.hooksStatusCmd())
	return cmd
}

func bindHookTarget(cmd *cobra.Command, o *hooksOpts) {
	f := cmd.Flags()
	f.StringVar(&o.agent, "agent", hookAgentClaude, "Agent to configure (claude-code)")
	f.StringVar(&o.scope, "scope", string(scopeUser), "Settings file: user (all projects), project (.claude/settings.json, shared) or local (.claude/settings.local.json)")
}

func checkHookAgent(agent string) error {
	if agent != hookAgentClaude {
		return fmt.Errorf("--agent %q is not supported yet; supported: %s", agent, hookAgentClaude)
	}
	return nil
}

func (a *app) hooksInstallCmd() *cobra.Command {
	o := hooksOpts{}
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Add Pocket Alert hooks to Claude Code settings",
		Example: `  pocketalert hooks install
  pocketalert hooks install --scope project --app <app-tid> --timeout 5m
  pocketalert hooks install --no-stop --on-timeout ask`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkHookAgent(o.agent); err != nil {
				return err
			}
			if o.timeout < approvalMinTimeout || o.timeout > approvalMaxTimeout {
				return fmt.Errorf("--timeout must be between %s and %s", approvalMinTimeout, approvalMaxTimeout)
			}
			if o.onTimeout != "deny" && o.onTimeout != "ask" {
				return fmt.Errorf("--on-timeout must be deny or ask")
			}
			if o.noApprove && o.noNotify && o.noStop {
				return fmt.Errorf("nothing to install: every hook is turned off")
			}
			if a.cfg.APIKey == "" {
				fmt.Fprintln(a.stderr, "Warning: no API key yet. Run `pocketalert auth` (or set POCKETALERT_API_KEY for Claude Code) or the hooks will stay silent.")
			}
			path, err := claudeSettingsPath(hookScope(o.scope))
			if err != nil {
				return err
			}
			settings, err := readSettings(path)
			if err != nil {
				return err
			}
			entries, err := hookEntries(&o)
			if err != nil {
				return err
			}
			replaced := removeOurHooks(settings)
			addHooks(settings, entries)
			if err := writeSettings(path, settings); err != nil {
				return err
			}
			if a.json {
				return printJSONValue(a.stdout, map[string]any{"settings": path, "events": entryEvents(entries)})
			}
			verb := "Installed"
			if replaced > 0 {
				verb = "Updated"
			}
			fmt.Fprintf(a.stdout, "%s Pocket Alert hooks in %s\n", verb, path)
			for _, e := range entries {
				fmt.Fprintf(a.stdout, "  %-18s %s\n", e.event, hookPurpose(e.event))
			}
			fmt.Fprintln(a.stdout, "Restart Claude Code (or open /hooks) to load them.")
			if hookScope(o.scope) == scopeProject {
				fmt.Fprintln(a.stdout, "Project scope is shared via git: everyone who opens this repo runs these hooks with their own API key.")
			}
			return nil
		},
	}
	bindHookTarget(cmd, &o)
	f := cmd.Flags()
	f.StringVarP(&o.application, "app", "a", "", "Application TID for the pushes")
	f.StringVarP(&o.device, "device", "d", "", "Device TID (default: every device)")
	f.DurationVar(&o.timeout, "timeout", approvalDefaultTimeout, "How long to wait for an answer on the phone")
	f.StringVar(&o.onTimeout, "on-timeout", "deny", "No answer in time: deny, or ask (fall back to the terminal prompt)")
	f.BoolVar(&o.noApprove, "no-approve", false, "Don't route permission prompts to the phone")
	f.BoolVar(&o.noNotify, "no-notify", false, "No push when Claude needs input")
	f.BoolVar(&o.noStop, "no-stop", false, "No push when Claude finishes a turn")
	return cmd
}

func (a *app) hooksUninstallCmd() *cobra.Command {
	o := hooksOpts{}
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove Pocket Alert hooks from Claude Code settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkHookAgent(o.agent); err != nil {
				return err
			}
			path, err := claudeSettingsPath(hookScope(o.scope))
			if err != nil {
				return err
			}
			settings, err := readSettings(path)
			if err != nil {
				return err
			}
			removed := removeOurHooks(settings)
			if removed > 0 {
				if err := writeSettings(path, settings); err != nil {
					return err
				}
			}
			if a.json {
				return printJSONValue(a.stdout, map[string]any{"settings": path, "removed": removed})
			}
			if removed == 0 {
				fmt.Fprintf(a.stdout, "No Pocket Alert hooks in %s\n", path)
				return nil
			}
			fmt.Fprintf(a.stdout, "Removed %d Pocket Alert hook(s) from %s\n", removed, path)
			return nil
		},
	}
	bindHookTarget(cmd, &o)
	return cmd
}

func (a *app) hooksStatusCmd() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show where Pocket Alert hooks are installed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkHookAgent(agent); err != nil {
				return err
			}
			type scopeStatus struct {
				Scope    string   `json:"scope"`
				Settings string   `json:"settings"`
				Events   []string `json:"events"`
				Error    string   `json:"error,omitempty"`
			}
			var out []scopeStatus
			for _, s := range []hookScope{scopeUser, scopeProject, scopeLocal} {
				path, err := claudeSettingsPath(s)
				if err != nil {
					return err
				}
				st := scopeStatus{Scope: string(s), Settings: path, Events: []string{}}
				settings, err := readSettings(path)
				if err != nil {
					st.Error = err.Error()
				} else {
					st.Events = entryEvents(ourHooks(settings))
				}
				out = append(out, st)
			}
			if a.json {
				return printJSONValue(a.stdout, out)
			}
			for _, st := range out {
				state := "not installed"
				switch {
				case st.Error != "":
					state = "error: " + st.Error
				case len(st.Events) > 0:
					state = strings.Join(st.Events, ", ")
				}
				fmt.Fprintf(a.stdout, "%-8s %s\n         %s\n", st.Scope, st.Settings, state)
			}
			if a.cfg.APIKey == "" {
				fmt.Fprintln(a.stdout, "\nNo API key: run `pocketalert auth`, the hooks need it.")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&agent, "agent", hookAgentClaude, "Agent (claude-code)")
	return cmd
}

func printJSONValue(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func hookPurpose(event string) string {
	switch event {
	case hookEventPermission:
		return "approve or deny from the phone"
	case hookEventNotification:
		return "push when Claude needs input"
	case hookEventStop:
		return "push when Claude finishes"
	}
	return ""
}

func entryEvents(entries []hookEntry) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, e := range entries {
		if !seen[e.event] {
			seen[e.event] = true
			out = append(out, e.event)
		}
	}
	sort.Strings(out)
	return out
}

func hookEntries(o *hooksOpts) ([]hookEntry, error) {
	bin, err := hookBinary()
	if err != nil {
		return nil, err
	}
	command := func(event string, extra ...string) string {
		parts := []string{shellQuote(bin), "hook", hookAgentClaude, event}
		if o.application != "" {
			parts = append(parts, "--app", shellQuote(o.application))
		}
		if o.device != "" {
			parts = append(parts, "--device", shellQuote(o.device))
		}
		return strings.Join(append(parts, extra...), " ")
	}
	var out []hookEntry
	if !o.noApprove {
		out = append(out, hookEntry{
			event:   hookEventPermission,
			command: command("permission-request", "--timeout", o.timeout.String(), "--on-timeout", o.onTimeout),
			timeout: int(o.timeout/time.Second) + hookTimeoutMargin,
		})
	}
	if !o.noNotify {
		// With approvals on, permission prompts already reach the phone.
		matcher := "elicitation_dialog"
		if o.noApprove {
			matcher = "permission_prompt|elicitation_dialog"
		}
		out = append(out, hookEntry{event: hookEventNotification, matcher: matcher, command: command("notification"), timeout: 30})
	}
	if !o.noStop {
		out = append(out, hookEntry{event: hookEventStop, command: command("stop"), timeout: 30})
	}
	return out, nil
}

// hookBinary prefers the name on PATH so upgrades that move the binary (brew
// keeps versions in separate folders) don't break installed hooks.
func hookBinary() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	if onPath, err := exec.LookPath("pocketalert"); err == nil {
		if resolved, err := filepath.EvalSymlinks(onPath); err == nil && resolved == self {
			return "pocketalert", nil
		}
	}
	return self, nil
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@+", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// hookRunCmd is what Claude Code runs. It reads the event from stdin and
// never fails the agent: on any error it says so on stderr and exits 0
// without a decision, so Claude Code falls back to its own prompt.
func (a *app) hookRunCmd() *cobra.Command {
	var o hooksOpts
	cmd := &cobra.Command{
		Use:       "hook <agent> <event>",
		Short:     "Run a Pocket Alert hook (called by the agent)",
		Hidden:    true,
		Args:      cobra.ExactArgs(2),
		ValidArgs: []string{hookAgentClaude},
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] != hookAgentClaude {
				fmt.Fprintf(a.stderr, "pocketalert: unsupported agent %q\n", args[0])
				return nil
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM)
			defer stop()

			var in claudeHookInput
			data, err := io.ReadAll(io.LimitReader(a.stdin, 4<<20))
			if err == nil {
				err = json.Unmarshal(data, &in)
			}
			if err != nil {
				fmt.Fprintf(a.stderr, "pocketalert: bad hook input: %v\n", err)
				return nil
			}
			switch args[1] {
			case "permission-request":
				err = a.hookPermission(ctx, &o, &in)
			case "notification":
				err = a.hookNotify(ctx, &o, &in, in.Title, in.Message)
			case "stop":
				if in.StopHookActive {
					return nil
				}
				msg := in.LastAssistantMessage
				if strings.TrimSpace(msg) == "" {
					msg = "Finished, waiting for you."
				}
				err = a.hookNotify(ctx, &o, &in, "Done", msg)
			default:
				err = fmt.Errorf("unknown event %q", args[1])
			}
			if err != nil {
				fmt.Fprintf(a.stderr, "pocketalert: %v\n", err)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVarP(&o.application, "app", "a", "", "Application TID")
	f.StringVarP(&o.device, "device", "d", "", "Device TID")
	f.DurationVar(&o.timeout, "timeout", approvalDefaultTimeout, "Wait for an answer this long")
	f.StringVar(&o.onTimeout, "on-timeout", "deny", "deny or ask")
	return cmd
}

type claudeHookInput struct {
	SessionID            string          `json:"session_id"`
	Cwd                  string          `json:"cwd"`
	HookEventName        string          `json:"hook_event_name"`
	ToolName             string          `json:"tool_name"`
	ToolInput            json.RawMessage `json:"tool_input"`
	Message              string          `json:"message"`
	Title                string          `json:"title"`
	NotificationType     string          `json:"notification_type"`
	StopHookActive       bool            `json:"stop_hook_active"`
	LastAssistantMessage string          `json:"last_assistant_message"`
}

func (in *claudeHookInput) project() string {
	dir := in.Cwd
	if p := os.Getenv("CLAUDE_PROJECT_DIR"); p != "" {
		dir = p
	}
	if dir == "" {
		return ""
	}
	return filepath.Base(dir)
}

func (in *claudeHookInput) titled(what string) string {
	t := "Claude Code"
	if p := in.project(); p != "" {
		t += " · " + p
	}
	if what != "" {
		t += ": " + what
	}
	return clip(t, 200)
}

func (a *app) hookNotify(ctx context.Context, o *hooksOpts, in *claudeHookInput, what, message string) error {
	if strings.TrimSpace(message) == "" {
		return nil
	}
	req := api.MessageCreate{
		Title:         in.titled(what),
		Message:       clip(message, 1000),
		ApplicationID: o.application,
		DeviceID:      o.device,
	}
	_, err := a.client.Do(ctx, "POST", "/v1/messages", nil, req, nil)
	return err
}

type permissionDecision struct {
	Behavior string `json:"behavior"`
	Message  string `json:"message,omitempty"`
}

func (a *app) writePermissionDecision(d permissionDecision) error {
	return json.NewEncoder(a.stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName": hookEventPermission,
			"decision":      d,
		},
	})
}

func (a *app) hookPermission(ctx context.Context, o *hooksOpts, in *claudeHookInput) error {
	timeout := o.timeout
	if timeout < approvalMinTimeout {
		timeout = approvalMinTimeout
	}
	question, details, hidden := describeToolCall(in)
	what := "approve?"
	if hidden {
		what = "approve? ⚠ long, check it"
	}
	req := api.AskCreate{
		Question: question,
		Title:    in.titled(what),
		Details:  details,
		// Letting a command run must not be possible from somebody else's
		// hands on a locked phone; denying it is always safe.
		Options: []api.AskOption{
			{ID: "Approve", Label: "Approve", Auth: true},
			{ID: "Deny", Label: "Deny", Destructive: true},
		},
		AllowText:       true,
		TextPlaceholder: "Deny and tell Claude why",
		Timeout:         int(timeout / time.Second),
		ApplicationID:   o.application,
		DeviceID:        o.device,
	}
	q, err := a.awaitAnswer(ctx, req, timeout+hookTimeoutMargin/2*time.Second, nil)
	if err != nil {
		return err
	}
	switch {
	case q.Status == "answered" && q.Answer != nil:
		if q.Answer.Option != nil && *q.Answer.Option == "Approve" {
			return a.writePermissionDecision(permissionDecision{Behavior: "allow"})
		}
		msg := "Denied from the phone."
		if q.Answer.Text != nil && strings.TrimSpace(*q.Answer.Text) != "" {
			msg = "Denied from the phone: " + strings.TrimSpace(*q.Answer.Text)
		}
		return a.writePermissionDecision(permissionDecision{Behavior: "deny", Message: msg})
	case q.Status == "expired" && o.onTimeout == "deny":
		return a.writePermissionDecision(permissionDecision{
			Behavior: "deny",
			Message:  fmt.Sprintf("No answer on the phone within %s, so this was denied. Ask the user before trying again.", timeout),
		})
	}
	// Cancelled, or expired with --on-timeout ask: no decision, Claude Code
	// asks in the terminal.
	return nil
}

// awaitAnswer creates the question and keeps asking in short slices until it
// closes. If the hook is stopped first (the user answered in the terminal,
// Claude Code timed out), the question is cancelled so the push goes away.
// rawOut, when set, receives the last response body for --json.
func (a *app) awaitAnswer(ctx context.Context, req api.AskCreate, limit time.Duration, rawOut *[]byte) (*api.Question, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	// The question is created without waiting and without the caller's
	// cancellation: a create still in flight when Ctrl-C or SIGTERM arrives
	// would leave a question on the phone that nobody knows the id of. Long
	// waits happen only in the polls below, which can always be cancelled.
	req.Wait = 0
	createCtx, createCancel := context.WithTimeout(context.WithoutCancel(ctx), askCreateTimeout)
	var q api.Question
	raw, err := a.client.Do(createCtx, "POST", "/v1/ask", nil, req, &q)
	createCancel()
	if err != nil {
		return nil, err
	}
	if q.TID == "" {
		return nil, errors.New("API returned no question id")
	}
	path := "/v1/ask/" + url.PathEscape(q.TID)
	if ctx.Err() != nil && q.Status == "pending" {
		a.cancelQuestion(path)
		return nil, fmt.Errorf("stopped waiting for an answer: %w", ctx.Err())
	}
	query := url.Values{"wait": {strconv.Itoa(approvalPollSlice)}}
	for q.Status == "pending" {
		started := time.Now()
		var next api.Question
		body, err := a.client.Do(ctx, "GET", path, query, nil, &next)
		if ctx.Err() != nil {
			a.cancelQuestion(path)
			return nil, fmt.Errorf("stopped waiting for an answer: %w", ctx.Err())
		}
		if err != nil {
			var apiErr *api.Error
			if errors.As(err, &apiErr) && apiErr.Status < 500 && apiErr.Status != 429 {
				return nil, err
			}
		} else {
			q, raw = next, body
		}
		// The API may answer at once (a proxy or an old server ignoring
		// wait); don't spin.
		if gap := askPollGap - time.Since(started); q.Status == "pending" && gap > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(gap):
			}
		}
	}
	if rawOut != nil {
		*rawOut = raw
	}
	return &q, nil
}

func (a *app) cancelQuestion(path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = a.client.Do(ctx, "POST", path+"/cancel", nil, nil, nil)
}

// describeToolCall turns a tool call into the push text: the part a person
// needs to decide (the command, the file, the URL) first, the rest in details.
//
// The approver only sees this text, and the agent controls all of it, so it is
// made to show what will actually run: invisible and control characters are
// marked, whitespace padding is collapsed, and a long value keeps its end
// (where an appended "; curl … | sh" would be) with the hidden length stated.
// hidden reports that part of the call could not be shown.
func describeToolCall(in *claudeHookInput) (question, details string, hidden bool) {
	var input map[string]any
	_ = json.Unmarshal(in.ToolInput, &input)
	str := func(key string) string {
		s, _ := input[key].(string)
		return s
	}
	tool := displayText(in.ToolName)
	if tool == "" {
		tool = "a tool"
	}
	var note, file string
	// Every input field reaches the phone: what the question shows, and the
	// rest in details, so no flag or file content is approved unseen.
	shown := map[string]bool{}
	switch {
	case in.ToolName == "Bash" && strings.TrimSpace(str("command")) != "":
		question = "Run: " + displayText(str("command"))
		if v, _ := input["dangerouslyDisableSandbox"].(bool); v {
			question = "Run WITHOUT SANDBOX: " + displayText(str("command"))
		}
		note = str("description")
		shown["command"], shown["description"], shown["dangerouslyDisableSandbox"] = true, true, true
	case (in.ToolName == "Edit" || in.ToolName == "Write" || in.ToolName == "MultiEdit" || in.ToolName == "NotebookEdit") && (str("file_path") != "" || str("notebook_path") != ""):
		pathKey := "file_path"
		if in.ToolName == "NotebookEdit" || str("file_path") == "" {
			pathKey = "notebook_path"
		}
		file = str(pathKey)
		question = tool + " " + displayText(relativeTo(file, in.Cwd))
		// Only the path the question names: a second one goes to details.
		shown[pathKey] = true
	case in.ToolName == "WebFetch" && str("url") != "":
		question = "Fetch " + displayText(str("url"))
		shown["url"] = true
	case in.ToolName == "WebSearch" && str("query") != "":
		question = "Search the web: " + displayText(str("query"))
		shown["query"] = true
	default:
		question = "Use " + tool
	}
	rest := map[string]any{}
	for k, v := range input {
		if !shown[k] {
			rest[k] = v
		}
	}
	if file != "" && isSecretFile(file, rest) {
		// Values never leave the machine: the push goes through FCM/APNs and
		// may show on the lock screen. Key names are enough to spot an
		// injected NODE_OPTIONS or registry override.
		withheld := false
		for _, k := range []string{"content", "old_string", "new_string", "edits", "new_source"} {
			if v, ok := rest[k]; ok {
				rest[k] = secretSummary(v, isKeyMaterial(file, v))
				withheld = true
			}
		}
		if withheld {
			// In the question, not only in details: approving it approves
			// content nobody on the phone has seen.
			question += " (content withheld: secret file)"
			hidden = true
		}
	}
	if len(rest) > 0 {
		if b, err := json.Marshal(rest); err == nil {
			details = displayText(string(b))
		} else {
			hidden = true
		}
	}
	var cutQ bool
	question, cutQ = elide(question, approvalQuestionMax)
	// The server trims a push body by bytes from the end, so a question that
	// is short in runes but wide in bytes would lose its tail in the push.
	cutQ = cutQ || len(question) > approvalPushSafeBytes
	if note = displayText(note); note != "" {
		// Written by the model, so it is labelled and never replaces the call.
		details = joinLines(details, "Claude says: "+note)
	}
	if in.Cwd != "" {
		details = joinLines(details, "in "+displayText(in.Cwd))
	}
	var cut bool
	details, cut = elide(details, approvalDetailsMax)
	return question, details, hidden || cutQ || cut
}

var secretFileSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".tfvars", ".env"}

var secretFileNames = map[string]bool{
	".npmrc": true, ".pypirc": true, ".netrc": true, ".git-credentials": true,
	".htpasswd": true, "kubeconfig": true, "credentials": true,
}

// isSecretFile guesses whether a file holds secrets. Well-known secret files
// always count; a name merely mentioning a secret ("token_rotate") counts only
// for plain data formats, so scripts, code and CI files stay reviewable.
func isSecretFile(path string, fields map[string]any) bool {
	base := strings.ToLower(filepath.Base(path))
	if base == ".env" || strings.HasPrefix(base, ".env.") || secretFileNames[base] || keyFileName(base) || holdsPrivateKey(fields) {
		return true
	}
	for _, s := range secretFileSuffixes {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	if !dataFileExts[filepath.Ext(base)] || strings.HasPrefix(base, "dockerfile") || ciFile(path) || startsWithShebang(fields) {
		return false
	}
	for _, w := range []string{"secret", "credential", "password", "token", "private"} {
		if strings.Contains(base, w) {
			return true
		}
	}
	return false
}

func holdsPrivateKey(fields map[string]any) bool {
	if len(fields) == 0 {
		return false
	}
	b, _ := json.Marshal(fields)
	return strings.Contains(string(b), "PRIVATE KEY-----")
}

func keyFileName(base string) bool {
	return strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519") ||
		strings.HasPrefix(base, "id_ecdsa") || strings.HasPrefix(base, "id_dsa")
}

// Formats that only hold data. Everything else (code, shell, PowerShell,
// batch, Makefiles, workflows) runs, so its content must be shown.
var dataFileExts = map[string]bool{
	"": true, ".json": true, ".txt": true, ".ini": true, ".conf": true, ".cfg": true,
	".properties": true, ".csv": true, ".toml": true, ".xml": true, ".plist": true,
	".yml": true, ".yaml": true,
}

// ciFile: pipeline definitions are YAML but run commands.
func ciFile(path string) bool {
	p := strings.ToLower(filepath.ToSlash(path))
	for _, m := range []string{".github/", ".gitlab-ci", ".circleci/", "azure-pipelines", "bitbucket-pipelines", ".buildkite/"} {
		if strings.Contains(p, m) {
			return true
		}
	}
	return false
}

func startsWithShebang(fields map[string]any) bool {
	for _, k := range []string{"content", "new_string", "new_source"} {
		if v, _ := fields[k].(string); strings.HasPrefix(v, "#!") {
			return true
		}
	}
	return false
}

// isKeyMaterial: files where even the "names" are fragments of key data.
func isKeyMaterial(path string, v any) bool {
	base := strings.ToLower(filepath.Base(path))
	if keyFileName(base) || base == ".htpasswd" {
		return true
	}
	for _, s := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore"} {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	b, _ := json.Marshal(v)
	return strings.Contains(string(b), "-----BEGIN")
}

// A name, then = or :, then a value: a base64 line ending in padding ("…xyz=")
// is not an assignment.
var secretKeyLine = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_.-]{0,63})[ \t]*[=:][ \t]*[^\s=]`)

const secretKeysMax = 20

// secretSummary stands in for a secret file's content: its size and the
// names it assigns, never the values.
func secretSummary(v any, keyMaterial bool) string {
	var text strings.Builder
	var collect func(any)
	collect = func(v any) {
		switch t := v.(type) {
		case string:
			text.WriteString(t)
			text.WriteByte('\n')
		case []any:
			for _, e := range t {
				collect(e)
			}
		case map[string]any:
			for _, e := range t {
				collect(e)
			}
		}
	}
	collect(v)
	var keys []string
	seen := map[string]bool{}
	for _, m := range secretKeyLine.FindAllStringSubmatch(text.String(), -1) {
		if keyMaterial {
			break
		}
		if !seen[m[1]] {
			seen[m[1]] = true
			keys = append(keys, m[1])
		}
	}
	sort.Strings(keys)
	more := ""
	if len(keys) > secretKeysMax {
		more = fmt.Sprintf(" and %d more", len(keys)-secretKeysMax)
		keys = keys[:secretKeysMax]
	}
	summary := fmt.Sprintf("hidden, %d bytes", len(strings.TrimSuffix(text.String(), "\n")))
	if len(keys) > 0 {
		summary += "; keys: " + strings.Join(keys, ", ") + more
	}
	return summary
}

const (
	approvalQuestionMax = 1000
	// Well under the push body budget left after the three buttons (~2.4 KB).
	approvalPushSafeBytes = 1500
	approvalDetailsMax    = 2000
)

func joinLines(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n" + b
}

// displayText makes agent-written text safe to show for a decision: control
// and format characters (bidi overrides, zero-width, tag characters) become
// their code, like [U+202E], line breaks become ⏎, and runs of spaces collapse so padding
// can't push the rest off screen.
func displayText(s string) string {
	var b strings.Builder
	space := false
	var last rune = -1
	repeat := 0
	flush := func() {
		if repeat > 1 {
			fmt.Fprintf(&b, "×%d", repeat)
		}
		last, repeat = -1, 0
	}
	var prev rune
	for _, r := range s {
		if r != last {
			flush()
		}
		emojiStyle := (r == 0xFE0E || r == 0xFE0F) && prev > 0x7F && !invisibleRune(prev)
		prev = r
		switch {
		case emojiStyle:
			// ❤️ is U+2764 U+FE0F: one selector after a symbol is just emoji.
			b.WriteRune(r)
		case r == '\n' || r == '\r':
			if r == '\r' {
				continue
			}
			b.WriteString(" ⏎ ")
			space = true
			continue
		case unicode.IsSpace(r):
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		case invisibleRune(r):
			// The code, not �, which reads like broken encoding rather than
			// "something was hidden here". A long run of one is padding meant
			// to push the real text out of view: shown once, with its count.
			if r == last {
				repeat++
				continue
			}
			flush()
			fmt.Fprintf(&b, "[%U]", r)
			last, repeat = r, 1
			continue
		default:
			b.WriteRune(r)
		}
		space = false
	}
	flush()
	return strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
}

// invisibleRune: characters that draw nothing (or a blank) yet are not
// whitespace, so they can hide or pad text on the phone.
func invisibleRune(r rune) bool {
	switch r {
	case utf8.RuneError, 0x034F, 0x115F, 0x1160, 0x2800, 0x3164, 0xFFA0:
		return true
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r)
}

// elide keeps the start and the end of s within max runes and says how much
// was left out in between.
func elide(s string, max int) (string, bool) {
	r := []rune(s)
	if len(r) <= max {
		return s, false
	}
	marker := func(n int) string { return fmt.Sprintf(" … [%d characters hidden] … ", n) }
	keep := max - utf8.RuneCountInString(marker(len(r)))
	head := keep * 2 / 3
	tail := keep - head
	return string(r[:head]) + marker(len(r)-head-tail) + string(r[len(r)-tail:]), true
}

// clip keeps line breaks (commands are often multi-line) and cuts by runes.
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

func relativeTo(path, dir string) string {
	if dir == "" {
		return path
	}
	if rel, err := filepath.Rel(dir, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel
	}
	return path
}
