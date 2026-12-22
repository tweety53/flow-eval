// Package harness invokes an agent CLI (claude or agy) and extracts text, tokens, cost, and what the agent did.
package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/tweety53/flow-eval/internal/trace"
)

// Request describes one headless agent invocation.
type Request struct {
	Prompt       string
	Model        string
	Effort       string
	WorkDir      string
	DisableTools bool
}

// Response is the normalized outcome of one agent invocation.
type Response struct {
	Text         string
	CostUSD      float64
	InputTokens  int64
	OutputTokens int64
	Trace        trace.Trace
}

// Harness executes a prompt against an agent CLI.
type Harness interface {
	Name() string
	// Run returns what is known of the response along with an error, too.
	Run(ctx context.Context, req Request) (Response, error)
}

// New returns the named harness adapter ("claude" or "agy"; "claude-code" is accepted as an alias for "claude").
func New(name string) (Harness, error) {
	switch name {
	case "claude", "claude-code":
		return Claude{}, nil
	case "agy":
		return Agy{}, nil
	default:
		return nil, fmt.Errorf("unknown harness %q: want claude or agy", name)
	}
}

// Claude runs the `claude` CLI in print mode, as a stream of JSON events.
type Claude struct{}

func (Claude) Name() string { return "claude" }

func (Claude) Run(ctx context.Context, req Request) (Response, error) {
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	if req.DisableTools {
		args = append(args, "--tools", "")
	} else {
		args = append(args, "--dangerously-skip-permissions")
	}
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir = req.WorkDir
	cmd.Stdin = strings.NewReader(req.Prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	return finish("claude", runErr, stderr.String(), stdout.Bytes(), func() (Response, error) {
		return parseClaude(req.Model, stdout.Bytes())
	})
}

// Agy runs the `agy` CLI in print mode, as a stream of JSON events.
type Agy struct{}

func (Agy) Name() string { return "agy" }

func (Agy) Run(ctx context.Context, req Request) (Response, error) {
	if len(req.Prompt) > 100<<10 {
		return Response{}, fmt.Errorf("agy: prompt length %d exceeds CLI arg limit", len(req.Prompt))
	}
	args := []string{"--output-format", "stream-json", "--disable-slash-commands"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	if req.DisableTools {
		args = append(args, "--mode", "plan", "--sandbox")
	} else {
		args = append(args, "--dangerously-skip-permissions")
	}
	args = append(args, "-p", req.Prompt)
	cmd := exec.CommandContext(ctx, "agy", args...)
	cmd.Dir = req.WorkDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	return finish("agy", runErr, stderr.String(), stdout.Bytes(), func() (Response, error) {
		return parseAgy(req.Model, stdout.Bytes())
	})
}

// finish reads what the CLI printed, which is worth keeping even when it failed with runErr.
func finish(name string, runErr error, stderr string, stdout []byte, parse func() (Response, error)) (Response, error) {
	resp, err := parse()
	if runErr == nil {
		if errors.Is(err, errNoResult) {
			return resp, fmt.Errorf("%s: %w: %s", name, err, cliErrDetail(stderr, stdout))
		}
		return resp, err
	}
	if detail := strings.TrimSpace(stderr); detail != "" || err == nil || errors.Is(err, errNoResult) {
		return resp, fmt.Errorf("%s: %w: %s", name, runErr, cliErrDetail(stderr, stdout))
	}
	return resp, fmt.Errorf("%s: %w: %w", name, runErr, err)
}

// cliErrDetail is stderr or, when that is empty, the end of stdout.
func cliErrDetail(stderr string, stdout []byte) string {
	if s := strings.TrimSpace(stderr); s != "" {
		return s
	}
	s := bytes.TrimSpace(stdout)
	if len(s) > 300 {
		return "…" + strings.ToValidUTF8(string(s[len(s)-300:]), "")
	}
	return string(s)
}
