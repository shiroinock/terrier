package summarize

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// waitDelay is how long claude's pipes are read after it exited (a child it left behind may hold them).
var waitDelay = 5 * time.Second

// Kind of a failure of the model call.
type Kind string

// The kinds of failure. Unavailable and Login say the tool itself is not usable now.
const (
	KindUnavailable Kind = "unavailable" // claude is not there or does not start
	KindLogin       Kind = "login"       // not logged in, or the credentials are refused
	KindTimeout     Kind = "timeout"
	KindBadOutput   Kind = "bad_output" // not JSON, not the schema, empty
	KindFailed      Kind = "failed"     // claude reported an error of its own
	KindLimit       Kind = "limit"      // a usage limit, a rate limit, an overloaded service: wait, for every item
)

// Error is a failure of the model call.
type Error struct {
	Kind Kind
	Err  error
}

func (e *Error) Error() string { return string(e.Kind) + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// Unusable says retrying the other items of this run is pointless.
func (e *Error) Unusable() bool {
	return e.Kind == KindUnavailable || e.Kind == KindLogin || e.Kind == KindLimit
}

// Answer is a validated answer of the model.
type Answer struct {
	Points []string
	Model  string
}

// Runner asks the model for the points of one prompt.
type Runner interface {
	Run(ctx context.Context, prompt string) (*Answer, error)
}

// Claude runs the `claude` CLI: a new call each time (not a branch or a continuation), with no tools,
// no MCP servers, no project or local settings and hooks (the user's own settings still apply), and
// nothing saved. The prompt goes in through standard input, so the text of a post never shows up in the process list.
type Claude struct {
	Bin     string        // path of claude; "" looks at $TERRIER_CLAUDE and then PATH
	Dir     string        // the working directory: an empty folder outside the library
	Model   string        // "sonnet"
	Timeout time.Duration // 90 s
}

// Args are the flags of the call.
func Args(model string) []string {
	return []string{"-p", "--no-session-persistence", "--output-format", "json", "--json-schema", Schema,
		"--tools", "", "--strict-mcp-config", "--permission-mode", "dontAsk", "--setting-sources", "user",
		"--max-turns", "2", "--model", model}
}

func (c *Claude) bin() (string, error) {
	if c.Bin != "" {
		return c.Bin, nil
	}
	if p := os.Getenv("TERRIER_CLAUDE"); p != "" {
		return p, nil
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		return "", &Error{KindUnavailable, errors.New("claude が見つからない(PATH か TERRIER_CLAUDE)")}
	}
	return p, nil
}

// Run implements Runner.
func (c *Claude) Run(ctx context.Context, prompt string) (*Answer, error) {
	bin, err := c.bin()
	if err != nil {
		return nil, err
	}
	model := c.Model
	if model == "" {
		model = "sonnet"
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	dir := c.Dir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, &Error{KindUnavailable, err}
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, Args(model)...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	var out, errb bytes.Buffer
	cmd.Stdout = &limited{b: &out, max: 4 << 20}
	cmd.Stderr = &limited{b: &errb, max: 64 << 10}
	cmd.WaitDelay = waitDelay
	runErr := cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		return nil, &Error{KindTimeout, fmt.Errorf("%v たっても終わらない", timeout)}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var ee *exec.ExitError
	var xe *exec.Error
	var pe *fs.PathError
	switch {
	case runErr == nil, errors.Is(runErr, exec.ErrWaitDelay):
		// ErrWaitDelay: claude exited, but a child it left behind holds the pipe. What it printed is read.
		runErr = nil
	case errors.As(runErr, &ee):
	case errors.As(runErr, &xe), errors.As(runErr, &pe): // not found, not executable: it never started
		return nil, &Error{KindUnavailable, runErr}
	default:
		return nil, &Error{KindFailed, runErr}
	}
	if runErr != nil {
		// claude reports its own errors as JSON on standard output when it can
		if _, perr := parseOutput(out.Bytes()); perr != nil {
			if e, ok := perr.(*Error); ok && (e.Kind == KindLogin || e.Kind == KindLimit || e.Kind == KindFailed) {
				return nil, e
			}
		}
		return nil, &Error{classify(errb.String()), fmt.Errorf("claude が %d で終わった", ee.ExitCode())}
	}
	return parseOutput(out.Bytes())
}

type limited struct {
	b   *bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		if len(p) > room {
			l.b.Write(p[:room])
		} else {
			l.b.Write(p)
		}
	}
	return len(p), nil
}

func classify(msg string) Kind {
	m := strings.ToLower(msg)
	for _, w := range []string{"log in", "login", "not logged", "authenticat", "unauthorized", "credential", "/login"} {
		if strings.Contains(m, w) {
			return KindLogin
		}
	}
	for _, w := range []string{"usage limit", "rate limit", "limit reached", "overloaded", "too many requests", "quota"} {
		if strings.Contains(m, w) {
			return KindLimit
		}
	}
	return KindFailed
}

type output struct {
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	APIErrorStatus   *int            `json:"api_error_status"`
	ModelUsage       map[string]struct {
		OutputTokens int `json:"outputTokens"`
	} `json:"modelUsage"`
}

// points is the schema's shape: nothing else is let through.
type points struct {
	Points []string `json:"points"`
	Lang   *string  `json:"lang"`
}

// parseOutput reads the JSON of `claude -p --output-format json` and checks the answer against the
// schema: 1 to 5 points, each not empty and at most 200 characters.
func parseOutput(b []byte) (*Answer, error) {
	var o output
	if err := json.Unmarshal(bytes.TrimSpace(b), &o); err != nil {
		return nil, &Error{KindBadOutput, errors.New("claude の出力が JSON でない")}
	}
	if o.IsError {
		kind := classify(o.Result)
		if o.APIErrorStatus != nil && (*o.APIErrorStatus == 401 || *o.APIErrorStatus == 403) {
			kind = KindLogin
		}
		if st := o.APIErrorStatus; st != nil && (*st == 429 || *st == 529 || *st >= 500) {
			kind = KindLimit
		}
		return nil, &Error{kind, errors.New("claude がエラーを返した")}
	}
	raw := []byte(o.StructuredOutput)
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = []byte(o.Result)
	}
	var p points
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	err := dec.Decode(&p)
	if err == nil {
		_, err = dec.Token() // nothing may follow the answer
		if err == io.EOF {
			err = nil
		} else if err == nil {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		return nil, &Error{KindBadOutput, errors.New("答えが JSON Schema の形でない")}
	}
	if n := len(p.Points); n < 1 || n > 5 {
		return nil, &Error{KindBadOutput, fmt.Errorf("点の数が 1〜5 でない: %d", n)}
	}
	for i, s := range p.Points {
		if utf8.RuneCountInString(s) > 200 { // the schema's length, before the spaces are squeezed
			return nil, &Error{KindBadOutput, fmt.Errorf("%d 点目が長すぎる", i+1)}
		}
		s = strings.Join(strings.Fields(s), " ") // one line each
		if s == "" {
			return nil, &Error{KindBadOutput, fmt.Errorf("%d 点目が空", i+1)}
		}
		p.Points[i] = s
	}
	a := &Answer{Points: p.Points, Model: "sonnet"}
	// the model that wrote the most is the one that answered (a small helper model may show up too)
	names := make([]string, 0, len(o.ModelUsage))
	for name := range o.ModelUsage {
		names = append(names, name)
	}
	sort.Strings(names)
	best := -1
	for _, name := range names {
		if u := o.ModelUsage[name]; u.OutputTokens > best {
			best, a.Model = u.OutputTokens, name
		}
	}
	return a, nil
}
