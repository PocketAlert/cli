package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/PocketAlert/cli/internal/api"
	"github.com/spf13/cobra"
)

// Exit codes of `ask`, so `if pocketalert ask ...; then deploy; fi` works.
const (
	askExitFirstOption = 0
	askExitOther       = 1
	askExitNoAnswer    = 2
)

const askDefaultTimeout = 10 * time.Minute

type askOpts struct {
	title, details string
	options        []string
	allowText      bool
	placeholder    string
	defaultAnswer  string
	timeout        time.Duration
	application    string
	device         string
	level          string
}

func (a *app) askCmd() *cobra.Command {
	var o askOpts
	cmd := &cobra.Command{
		Use:   "ask <question>",
		Short: "Ask a question on your phone and wait for the answer",
		Long: `Send a question as a push with answer buttons and wait for the answer.

The answer (the option id, or the text reply) is printed to stdout. The exit
code says what happened:
  0  the first option was chosen (Approve by default), or a text-only
     question was answered
  1  another option, a text reply, or an error
  2  no answer before --timeout, or the question was cancelled

Without --options the buttons are Approve and Deny. Ctrl-C cancels the
question and removes the push.`,
		Example: `  if pocketalert ask "Deploy v1.4.2 to production?"; then ./deploy.sh; fi
  pocketalert ask "Restart the database?" --options restart,skip --default skip --timeout 5m
  env=$(pocketalert ask "Which environment?" -o staging -o production)
  reason=$(pocketalert ask "Why roll back?" --text)`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req, err := o.request(args[0])
			if err != nil {
				return err
			}
			if isTerminal(a.stderr) {
				fmt.Fprintf(a.stderr, "Waiting for an answer on your phone (up to %s, Ctrl-C to cancel)…\n", o.timeout)
			}
			q, raw, err := a.ask(cmd, req, o.timeout)
			if err != nil {
				return err
			}
			return a.reportAnswer(q, raw)
		},
	}
	f := cmd.Flags()
	f.StringSliceVarP(&o.options, "options", "o", nil, "Answer buttons, comma-separated or repeated (up to 3 with --text)")
	f.BoolVar(&o.allowText, "text", false, "Add a text reply field")
	f.StringVar(&o.placeholder, "placeholder", "", "Hint in the text field")
	f.StringVar(&o.defaultAnswer, "default", "", "Option to report if nobody answers in time")
	f.DurationVar(&o.timeout, "timeout", askDefaultTimeout, "How long to wait, 30s to 24h")
	f.StringVarP(&o.title, "title", "t", "", "Notification title")
	f.StringVar(&o.details, "details", "", "Extra text under the question")
	f.StringVarP(&o.application, "app", "a", "", "Application TID")
	f.StringVarP(&o.device, "device", "d", "", "Device TID (default: every device)")
	f.StringVarP(&o.level, "level", "l", "", "Delivery level: "+levelHelp+" (default high)")
	return cmd
}

func (o *askOpts) request(question string) (api.AskCreate, error) {
	req := api.AskCreate{
		Question:        strings.TrimSpace(question),
		Title:           o.title,
		Details:         o.details,
		AllowText:       o.allowText,
		TextPlaceholder: o.placeholder,
		DefaultAnswer:   o.defaultAnswer,
		ApplicationID:   o.application,
		DeviceID:        o.device,
	}
	if req.Question == "" {
		return req, fmt.Errorf("question is required")
	}
	if o.timeout < 30*time.Second || o.timeout > 24*time.Hour {
		return req, fmt.Errorf("--timeout must be between 30s and 24h")
	}
	req.Timeout = int(o.timeout / time.Second)
	for _, opt := range o.options {
		if opt = strings.TrimSpace(opt); opt != "" {
			// We can't tell which option is risky, so all need an unlocked phone.
			// The default is exempt: it applies even if nobody answers.
			req.Options = append(req.Options, api.AskOption{ID: opt, Label: opt, Auth: opt != o.defaultAnswer})
		}
	}
	if o.placeholder != "" && !o.allowText {
		return req, fmt.Errorf("--placeholder needs --text")
	}
	if o.defaultAnswer != "" {
		known := len(req.Options) == 0 && !o.allowText && (o.defaultAnswer == "approve" || o.defaultAnswer == "deny")
		for _, option := range req.Options {
			opt := option.ID
			known = known || opt == o.defaultAnswer
		}
		if !known {
			return req, fmt.Errorf("--default must be one of the options")
		}
	}
	if o.level != "" {
		lvl, err := parseLevel(o.level)
		if err != nil {
			return req, err
		}
		req.Level = json.RawMessage(strconv.Itoa(lvl))
	}
	return req, nil
}

// askGrace lets the server expire the question itself before the CLI gives up.
const askGrace = 30 * time.Second

func (a *app) ask(cmd *cobra.Command, req api.AskCreate, timeout time.Duration) (*api.Question, []byte, error) {
	var raw []byte
	q, err := a.awaitAnswer(cmd.Context(), req, timeout+askGrace, &raw)
	return q, raw, err
}

func (a *app) reportAnswer(q *api.Question, raw []byte) error {
	code := askExitCode(q)
	if a.json {
		if len(raw) > 0 {
			fmt.Fprintln(a.stdout, strings.TrimSpace(string(raw)))
		} else if err := printJSONValue(a.stdout, q); err != nil {
			return err
		}
	} else if out := answerText(q); out != "" {
		fmt.Fprintln(a.stdout, out)
	} else if q.Status != "answered" {
		fmt.Fprintf(a.stderr, "No answer: question %s\n", q.Status)
	}
	if code == askExitFirstOption {
		return nil
	}
	return exitError{code}
}

func answerText(q *api.Question) string {
	if q.Answer == nil {
		return ""
	}
	if q.Answer.Option != nil {
		return *q.Answer.Option
	}
	if q.Answer.Text != nil {
		return *q.Answer.Text
	}
	return ""
}

func askExitCode(q *api.Question) int {
	if q.Answer == nil || (q.Status != "answered" && q.Status != "expired") {
		return askExitNoAnswer
	}
	if len(q.Options) == 0 {
		return askExitFirstOption
	}
	if q.Answer.Option != nil && *q.Answer.Option == q.Options[0].ID {
		return askExitFirstOption
	}
	return askExitOther
}
