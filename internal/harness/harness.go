// Package harness invokes an agent CLI (claude or agy) and extracts text, tokens, and cost.
package harness

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"os/exec"
	"strings"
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
}

// Harness executes a prompt against an agent CLI.
type Harness interface {
	Name() string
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

// Claude runs the `claude` CLI in print JSON mode.
type Claude struct{}

func (Claude) Name() string { return "claude" }

func (Claude) Run(ctx context.Context, req Request) (Response, error) {
	args := []string{"-p", "--output-format", "json"}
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
	if err := cmd.Run(); err != nil {
		return Response{}, fmt.Errorf("claude: %w: %s", err, cliErrDetail(stderr.String(), stdout.String()))
	}
	return parseClaudeJSON(req.Model, stdout.Bytes())
}

func parseClaudeJSON(model string, data []byte) (Response, error) {
	var msg struct {
		Result       string  `json:"result"`
		IsError      bool    `json:"is_error"`
		TotalCostUSD float64 `json:"total_cost_usd"`
		Usage        struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return Response{}, fmt.Errorf("parse claude output: %w", err)
	}
	if msg.IsError {
		return Response{}, fmt.Errorf("claude returned error: %s", strings.TrimSpace(msg.Result))
	}
	cost := msg.TotalCostUSD
	if cost == 0 {
		cost = EstimateCost(model, msg.Usage.InputTokens+msg.Usage.CacheCreationInputTokens, msg.Usage.CacheReadInputTokens, msg.Usage.OutputTokens)
	}
	return Response{
		Text:         msg.Result,
		CostUSD:      cost,
		InputTokens:  msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens,
		OutputTokens: msg.Usage.OutputTokens,
	}, nil
}

// Agy runs the `agy` CLI in print JSON mode.
type Agy struct{}

func (Agy) Name() string { return "agy" }

func (Agy) Run(ctx context.Context, req Request) (Response, error) {
	if len(req.Prompt) > 100<<10 {
		return Response{}, fmt.Errorf("agy: prompt length %d exceeds CLI arg limit", len(req.Prompt))
	}
	args := []string{"--output-format", "json", "--disable-slash-commands"}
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
	if err := cmd.Run(); err != nil {
		return Response{}, fmt.Errorf("agy: %w: %s", err, cliErrDetail(stderr.String(), stdout.String()))
	}
	return parseAgyJSON(req.Model, stdout.Bytes())
}

func cliErrDetail(stderr, stdout string) string {
	if s := strings.TrimSpace(stderr); s != "" {
		return s
	}
	s := strings.TrimSpace(stdout)
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

func parseAgyJSON(model string, data []byte) (Response, error) {
	var msg struct {
		Status   string  `json:"status"`
		Response string  `json:"response"`
		Error    string  `json:"error"`
		CostUSD  float64 `json:"cost_usd"`
		Usage    struct {
			InputTokens     int64 `json:"input_tokens"`
			OutputTokens    int64 `json:"output_tokens"`
			ThinkingTokens  int64 `json:"thinking_tokens"`
			CacheReadTokens int64 `json:"cache_read_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return Response{}, fmt.Errorf("parse agy output: %w", err)
	}
	if msg.Status != "" && !strings.EqualFold(msg.Status, "SUCCESS") {
		detail := strings.TrimSpace(msg.Error)
		if detail == "" {
			detail = strings.TrimSpace(msg.Response)
		}
		return Response{}, fmt.Errorf("agy status %s: %s", msg.Status, detail)
	}
	outTok := msg.Usage.OutputTokens + msg.Usage.ThinkingTokens
	cost := msg.CostUSD
	if cost == 0 {
		cost = EstimateCost(model, msg.Usage.InputTokens, msg.Usage.CacheReadTokens, outTok)
	}
	return Response{
		Text:         msg.Response,
		CostUSD:      cost,
		InputTokens:  msg.Usage.InputTokens + msg.Usage.CacheReadTokens,
		OutputTokens: outTok,
	}, nil
}
