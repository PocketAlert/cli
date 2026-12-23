package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PocketAlert/cli/internal/api"
)

const approveDeny = `"options":[{"id":"approve","label":"Approve"},{"id":"deny","label":"Deny"}]`

func askExit(err error) int {
	if err == nil {
		return 0
	}
	var ee exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	return -1
}

func TestAskExitCodes(t *testing.T) {
	askPollGap = time.Millisecond
	cases := []struct {
		name, final string
		code        int
		stdout      string
	}{
		{"approve", `{"tid":"q1","status":"answered",` + approveDeny + `,"answer":{"option":"approve","label":"Approve","text":null}}`, 0, "approve\n"},
		{"deny", `{"tid":"q1","status":"answered",` + approveDeny + `,"answer":{"option":"deny","label":"Deny","text":null}}`, 1, "deny\n"},
		{"expired", `{"tid":"q1","status":"expired",` + approveDeny + `,"answer":null}`, 2, ""},
		{"expired with default", `{"tid":"q1","status":"expired",` + approveDeny + `,"answer":{"option":"deny","label":"Deny","text":null,"default":true}}`, 1, "deny\n"},
		{"cancelled", `{"tid":"q1","status":"cancelled",` + approveDeny + `,"answer":null}`, 2, ""},
		{"text only", `{"tid":"q1","status":"answered","options":[],"answer":{"option":null,"label":null,"text":"flaky test"}}`, 0, "flaky test\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, _ := newFakeAPI(t)
			askRoutes(f, c.final)
			out, _, err := run(t, "", "ask", "Deploy?")
			if got := askExit(err); got != c.code {
				t.Errorf("exit = %d (%v), want %d", got, err, c.code)
			}
			if out != c.stdout {
				t.Errorf("stdout = %q, want %q", out, c.stdout)
			}
		})
	}
}

func TestAskRequestBody(t *testing.T) {
	askPollGap = time.Millisecond
	f, _ := newFakeAPI(t)
	f.on("POST /v1/ask", 201, `{"tid":"q1","status":"answered","options":[{"id":"restart","label":"restart"},{"id":"skip","label":"skip"}],"answer":{"option":"restart","label":"restart","text":null}}`)
	out, _, err := run(t, "", "ask", "Restart DB?", "-o", "restart,skip", "--default", "skip", "--timeout", "5m", "-l", "critical", "-a", "app1", "-t", "Ops", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"tid":"q1"`) {
		t.Errorf("--json must print the API response: %s", out)
	}
	var body map[string]any
	_ = json.Unmarshal(f.requests[0].Body, &body)
	want := map[string]any{"question": "Restart DB?", "default_answer": "skip", "timeout": float64(300), "level": float64(2), "application_id": "app1", "title": "Ops", "wait": float64(0)}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
	if opts, _ := body["options"].([]any); len(opts) != 2 || opts[0].(map[string]any)["id"] != "restart" {
		t.Errorf("options = %v", body["options"])
	}
	if opts, _ := body["options"].([]any); len(opts) == 2 &&
		(opts[0].(map[string]any)["auth"] != true || opts[1].(map[string]any)["auth"] == true) {
		t.Errorf("every option but the default must need an unlocked phone: %v", opts)
	}
	if len(f.requests) != 1 {
		t.Errorf("answered on create must not poll: %d requests", len(f.requests))
	}
}

func TestAskValidation(t *testing.T) {
	newFakeAPI(t)
	for _, args := range [][]string{
		{"ask", "  "},
		{"ask", "Q?", "--timeout", "10s"},
		{"ask", "Q?", "-o", "a,b", "--default", "c"},
		{"ask", "Q?", "--placeholder", "why"},
	} {
		if _, _, err := run(t, "", args...); err == nil || askExit(err) != -1 {
			t.Errorf("%v: err = %v, want a usage error", args, err)
		}
	}
}

// Ctrl-C while the create request is in flight must still take the question
// back: otherwise it stays on the phone and nobody knows its id.
func TestAskInterruptDuringCreateCancelsQuestion(t *testing.T) {
	askPollGap = time.Millisecond
	f, srv := newFakeAPI(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.routes["POST /v1/ask"] = func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		time.Sleep(50 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		io.WriteString(w, `{"tid":"q1","status":"pending"}`)
	}
	f.on("POST /v1/ask/q1/cancel", 200, `{"tid":"q1","status":"cancelled"}`)

	a := &app{client: api.New(srv.URL, "test-key-1234567890", "test"), stdout: io.Discard, stderr: io.Discard}
	_, err := a.awaitAnswer(ctx, api.AskCreate{Question: "Deploy?", Wait: 25}, time.Minute, nil)
	if err == nil {
		t.Fatal("interrupted ask must fail")
	}
	var body map[string]any
	_ = json.Unmarshal(f.requests[0].Body, &body)
	if body["wait"] != float64(0) {
		t.Errorf("create must not hold the request open: wait = %v", body["wait"])
	}
	if got := f.last(); got.Method != "POST" || got.Path != "/v1/ask/q1/cancel" {
		t.Errorf("last request = %s %s, want the cancel", got.Method, got.Path)
	}
}
