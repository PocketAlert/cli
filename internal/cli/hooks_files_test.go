package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHooksGeneratedFiles(t *testing.T) {
	cases := []struct {
		agent, file, events string
	}{
		{"opencode", ".config/opencode/plugins/pocketalert.js", "permission.asked, question.asked, session.idle"},
		{"cline", "Documents/Cline/Hooks/" + clineFile(), "TaskComplete"},
	}
	for _, c := range cases {
		t.Run(c.agent, func(t *testing.T) {
			newFakeAPI(t)
			path := filepath.Join(agentHome(t), filepath.FromSlash(c.file))
			for i, verb := range []string{"Installed", "Updated"} {
				out, _, err := run(t, "", "hooks", "install", "--agent", c.agent)
				if err != nil || !strings.HasPrefix(out, verb) {
					t.Fatalf("install %d: %v\n%s", i, err, out)
				}
			}
			if out, _, err := run(t, "", "hooks", "status"); err != nil || !strings.Contains(out, c.events) || strings.Count(out, "\n") != 2 {
				t.Errorf("status: %v\n%s", err, out)
			}
			if c.agent == "cline" && runtime.GOOS != "windows" {
				if info, _ := os.Stat(path); info.Mode().Perm()&0o111 == 0 {
					t.Errorf("Cline runs only executable files: %v", info.Mode())
				}
			}
			if out, _, err := run(t, "", "hooks", "uninstall", "--agent", c.agent); err != nil || !strings.Contains(out, "Removed") {
				t.Fatalf("uninstall: %v %s", err, out)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("the file must go away: %v", err)
			}

			// A file somebody else wrote is neither replaced nor deleted.
			const foreign = "#!/bin/sh\necho mine\n"
			if err := os.WriteFile(path, []byte(foreign), 0o755); err != nil {
				t.Fatal(err)
			}
			if _, _, err := run(t, "", "hooks", "install", "--agent", c.agent); err == nil || !strings.Contains(err.Error(), "left alone") {
				t.Errorf("install over a foreign file: %v", err)
			}
			if out, _, err := run(t, "", "hooks", "uninstall", "--agent", c.agent); err != nil || !strings.Contains(out, "No Pocket Alert hooks") {
				t.Errorf("uninstall of a foreign file: %v %s", err, out)
			}
			if got := readFile(t, path); got != foreign {
				t.Errorf("foreign file changed: %q", got)
			}
		})
	}
}

func openCodeCommands(t *testing.T, plugin string) map[string][]string {
	t.Helper()
	_, rest, _ := strings.Cut(plugin, "const commands = ")
	line, _, _ := strings.Cut(rest, "\n")
	var commands map[string][]string
	if err := json.Unmarshal([]byte(line), &commands); err != nil {
		t.Fatalf("%v in %q", err, line)
	}
	return commands
}

func TestOpenCodePluginCommands(t *testing.T) {
	newFakeAPI(t)
	path := filepath.Join(agentHome(t), ".config", "opencode", "plugins", "pocketalert.js")
	install := func(args ...string) map[string][]string {
		if _, _, err := run(t, "", append([]string{"hooks", "install", "--agent", "opencode"}, args...)...); err != nil {
			t.Fatal(err)
		}
		return openCodeCommands(t, readFile(t, path))
	}

	// Values reach the plugin as data, whatever is in them.
	c := install("--app", "a'\"</script>\\", "--timeout", "2m")
	if got := strings.Join(c["approve"][1:], "|"); got != "hook|opencode|permission-request|--app|a'\"</script>\\|--timeout|2m0s|--on-timeout|deny" {
		t.Errorf("approve = %s", got)
	}
	if got := strings.Join(c["notice"][1:], "|"); got != "hook|opencode|permission-notice|--app|a'\"</script>\\" {
		t.Errorf("notice = %s", got)
	}
	if node, err := exec.LookPath("node"); err == nil {
		mjs := filepath.Join(t.TempDir(), "p.mjs")
		_ = os.WriteFile(mjs, []byte(readFile(t, path)), 0o644)
		if out, err := exec.Command(node, "--check", mjs).CombinedOutput(); err != nil {
			t.Errorf("not valid JavaScript: %s", out)
		}
	}

	c = install("--no-approve")
	if c["approve"] != nil || c["notice"] == nil || c["notify"] == nil {
		t.Errorf("--no-approve must leave a notice for prompts: %v", c)
	}
	c = install("--no-notify", "--no-approve")
	if len(c) != 1 || c["stop"] == nil {
		t.Errorf("only stop is left: %v", c)
	}
}

func TestPlainDecisionAgents(t *testing.T) {
	for _, agent := range []string{"opencode", "devin"} {
		for final, want := range map[string]string{
			`{"tid":"q1","status":"answered","answer":{"option":"Approve"}}`: `{"decision":"approve"}`,
			`{"tid":"q1","status":"answered","answer":{"text":"use git"}}`:   `{"decision":"block","reason":"Denied from the phone: use git"}`,
			`{"tid":"q1","status":"cancelled"}`:                              ``,
		} {
			agentHome(t)
			t.Setenv("DEVIN_PROJECT_DIR", "/work/shop")
			f, _ := newFakeAPI(t)
			askRoutes(f, final)
			out, _, err := run(t, `{"cwd":"/work/shop","tool_name":"exec","tool_input":{"command":"ls"}}`, "hook", agent, "permission-request")
			if err != nil || strings.TrimSpace(out) != want {
				t.Errorf("%s: %v %q, want %q", agent, err, out, want)
			}
		}
	}
}

// Devin runs the hooks in Claude Code's settings too.
func TestClaudeHookStepsAsideInDevin(t *testing.T) {
	agentHome(t)
	t.Setenv("DEVIN_PROJECT_DIR", "/work/shop")
	f, _ := newFakeAPI(t)
	askRoutes(f, `{"tid":"q1","status":"answered","answer":{"option":"Approve"}}`)
	out, _, err := run(t, `{"tool_name":"exec","tool_input":{"command":"ls"}}`, "hook", "claude-code", "permission-request")
	if err != nil || out != "" {
		t.Errorf("must stay silent: %v %q", err, out)
	}
}

func TestClineHookInput(t *testing.T) {
	const ack = `{"cancel":false,"contextModification":"","errorMessage":""}`
	for name, c := range map[string]struct{ in, title, message string }{
		"extension": {`{"workspaceRoots":["/work/shop"],"taskComplete":{"taskMetadata":{"result":"Tests pass."}}}`, "Cline · shop: Done", "Tests pass."},
		"cli":       {`{"workspaceRoots":["/work/shop"],"parent_agent_id":null,"turn":{"outputText":"Tests pass."},"taskComplete":{"taskMetadata":{}}}`, "Cline · shop: Done", "Tests pass."},
		"subagent":  {`{"workspaceRoots":["/work/shop"],"parent_agent_id":"a1","turn":{"outputText":"x"}}`, "", ""},
		"broken":    {`not json`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			agentHome(t)
			f, _ := newFakeAPI(t)
			f.on("POST /v1/messages", 200, `{"tid":"m1"}`)
			out, _, err := run(t, c.in, "hook", "cline", "stop")
			if err != nil || strings.TrimSpace(out) != ack {
				t.Errorf("Cline needs its JSON whatever happens: %v %q", err, out)
			}
			if c.title == "" {
				if len(f.requests) != 0 {
					t.Errorf("must not push: %s", f.last().Body)
				}
				return
			}
			var body map[string]any
			_ = json.Unmarshal(f.last().Body, &body)
			if body["title"] != c.title || body["message"] != c.message {
				t.Errorf("push = %v", body)
			}
		})
	}
}

func TestClineScript(t *testing.T) {
	entries := []hookEntry{{event: "TaskComplete", role: roleStop, args: []string{"pocketalert", "hook", "cline", "stop", "--app", "it's"}}}
	if got := string(clineScript(entries, "linux")); !strings.HasPrefix(got, "#!/bin/sh\n# pocketalert-hooks: TaskComplete\n") || !strings.HasSuffix(got, "exec pocketalert hook cline stop --app 'it'\\''s'\n") {
		t.Errorf("sh:\n%s", got)
	}
	if got := string(clineScript(entries, "windows")); strings.Contains(got, "#!") || !strings.Contains(got, "| & 'pocketalert' 'hook' 'cline' 'stop' '--app' 'it''s'\n") {
		t.Errorf("ps1:\n%s", got)
	}
}

func TestPortableCommand(t *testing.T) {
	for _, c := range []struct {
		bin, goos string
		ok        bool
	}{
		{"pocketalert", "windows", true},
		{`C:\Users\Ann Lee\pocketalert.exe`, "windows", false},
		{"/opt/x/pocketalert", "linux", true},
	} {
		if err := portableCommand(c.bin, c.goos); (err == nil) != c.ok {
			t.Errorf("%s on %s: %v", c.bin, c.goos, err)
		}
	}
}

func TestOtherAgentsHideSecretsAndShowTheRest(t *testing.T) {
	open, _ := findHookAgent("opencode")
	describe := func(permission, tool, input string) (string, string) {
		q, d, _ := describeToolCall(&hookInput{agent: open, Cwd: "/w", Permission: permission, Patterns: []string{"/etc/*"}, ToolName: tool, ToolInput: json.RawMessage(input)})
		return q, d
	}
	q, d := describe("edit", "write", `{"filePath":"/w/.env","path":"/etc/passwd","text":"KEY=topsecret"}`)
	if strings.Contains(q+d, "topsecret") || !strings.Contains(q, "Write .env") || !strings.Contains(d, "/etc/passwd") {
		t.Errorf("%s\n%s", q, d)
	}
	q, d = describe("edit", "apply_patch", `{"patchText":"*** Begin Patch\n*** Update File: .env\n+KEY=topsecret\n*** Update File: a.sh\n+rm -rf /\n*** End Patch"}`)
	if strings.Contains(q+d, "topsecret") || !strings.Contains(d, "rm -rf /") || !strings.Contains(q, "a.sh") {
		t.Errorf("%s\n%s", q, d)
	}
	if q, d = describe("external_directory", "bash", `{"command":"cat /etc/hosts"}`); q != "Run: cat /etc/hosts" || !strings.HasPrefix(d, "permission: external_directory /etc/*") {
		t.Errorf("%s\n%s", q, d)
	}
	if _, d = describe("bash", "bash", `{"command":"ls"}`); strings.Contains(d, "permission") {
		t.Errorf("the tool's own permission adds nothing: %s", d)
	}
	// MCP and unknown tools can write secret files too.
	if q, d = describe("fs_write", "fs_write", `{"path":".env","content":"KEY=topsecret"}`); strings.Contains(q+d, "topsecret") {
		t.Errorf("%s\n%s", q, d)
	}
}
