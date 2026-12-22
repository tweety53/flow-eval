package harness

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/tweety53/flow-eval/internal/trace"
)

// errNoResult is returned for an event stream that ends before its result, as a killed CLI's does.
var errNoResult = errors.New("no result event in the output")

// events decodes the JSON lines of stream in order. A line that does not decode as an E is skipped:
// a killed CLI leaves its last one half written, and both CLIs mix in events of other shapes.
func events[E any](stream []byte) []E {
	var out []E
	for line := range bytes.Lines(stream) {
		var e E
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &e, jsontext.AllowInvalidUTF8(true)) != nil {
			continue
		}
		out = append(out, e)
	}
	return out
}

// calls collects tool calls by id as their events arrive.
type calls struct {
	list []trace.Call
	at   map[string]int
}

// start adds a call unless id is known, and returns it.
func (c *calls) start(id, name string, input jsontext.Value) *trace.Call {
	i, ok := c.at[id]
	if !ok {
		if c.at == nil {
			c.at = map[string]int{}
		}
		i = len(c.list)
		c.at[id] = i
		c.list = append(c.list, trace.Call{Name: name, Input: trace.Bound(string(input))})
	}
	return &c.list[i]
}

// newTrace sums up what the events before the result tell. Tokens and model time come from the result.
func newTrace(turns int, made calls, models []string) trace.Trace {
	t := trace.Trace{ReportedModel: strings.Join(models, ", "), Calls: made.list}
	t.Turns, t.ToolCalls = new(int64(turns)), new(int64(len(made.list)))
	var durations []*int64
	for _, c := range made.list {
		durations = append(durations, c.MS)
	}
	t.ToolMS = totalMS(durations)
	return t
}

// totalMS adds up durations. It is nil when any of them is: a part of the time would pass for all of it.
func totalMS(durations []*int64) *int64 {
	var sum int64
	for _, ms := range durations {
		if ms == nil {
			return nil
		}
		sum += *ms
	}
	return &sum
}

type claudeEvent struct {
	Type            string    `json:"type"`
	ParentToolUseID string    `json:"parent_tool_use_id"`
	Timestamp       time.Time `json:"timestamp"`
	Message         struct {
		ID      string         `json:"id"`
		Model   string         `json:"model"`
		Content jsontext.Value `json:"content"`
	} `json:"message"`

	// The fields below are the result event's.
	Result        string  `json:"result"`
	IsError       bool    `json:"is_error"`
	TotalCostUSD  float64 `json:"total_cost_usd"`
	DurationAPIMS *int64  `json:"duration_api_ms"`
	Usage         struct {
		InputTokens              int64  `json:"input_tokens"`
		OutputTokens             int64  `json:"output_tokens"`
		CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64  `json:"cache_creation_input_tokens"`
		OutputTokensDetails      struct {
			ThinkingTokens *int64 `json:"thinking_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
}

type claudeBlock struct {
	Type      string         `json:"type"`
	Text      string         `json:"text"`
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Input     jsontext.Value `json:"input"`
	ToolUseID string         `json:"tool_use_id"`
	Content   jsontext.Value `json:"content"`
}

// parseClaude reads the output of `claude --output-format stream-json`. On an error the response still
// holds what the stream told. A subagent's replies and calls are left out: the call that started it
// stands for them.
func parseClaude(model string, stream []byte) (Response, error) {
	evs := events[claudeEvent](stream)
	if len(evs) == 0 {
		return Response{}, errNoResult
	}
	var result *claudeEvent
	var made calls
	var models []string
	replies := map[string]bool{} // by message id: a reply arrives as one event per content block
	started := map[string]time.Time{}
	for i, e := range evs {
		if e.Type == "result" {
			result = &evs[i]
		}
		if e.ParentToolUseID != "" || (e.Type != "assistant" && e.Type != "user") {
			continue
		}
		if e.Type == "assistant" && e.Message.Model != "<synthetic>" { // the CLI's own words, such as an API error
			replies[e.Message.ID] = true
			if !slices.Contains(models, e.Message.Model) {
				models = append(models, e.Message.Model)
			}
		}
		for _, b := range claudeBlocks(e.Message.Content) {
			switch b.Type {
			case "tool_use":
				made.start(b.ID, b.Name, b.Input)
				started[b.ID] = e.Timestamp
			case "tool_result":
				i, ok := made.at[b.ToolUseID]
				if !ok {
					continue
				}
				call := &made.list[i]
				call.Output = trace.Bound(claudeText(b.Content))
				if from := started[b.ToolUseID]; !from.IsZero() && !e.Timestamp.IsZero() {
					call.MS = new(max(0, e.Timestamp.Sub(from).Milliseconds()))
				}
			}
		}
	}
	resp := Response{Trace: newTrace(len(replies), made, models)}
	if result == nil {
		return resp, errNoResult
	}
	u := result.Usage
	var cached int64
	if u.CacheReadInputTokens != nil {
		cached = *u.CacheReadInputTokens
	}
	resp.Text = result.Result
	resp.InputTokens = u.InputTokens + cached + u.CacheCreationInputTokens
	resp.OutputTokens = u.OutputTokens
	resp.CostUSD = result.TotalCostUSD
	if resp.CostUSD == 0 {
		resp.CostUSD = EstimateCost(model, u.InputTokens+u.CacheCreationInputTokens, cached, u.OutputTokens)
	}
	resp.Trace.CachedTokens = u.CacheReadInputTokens
	resp.Trace.ThinkingTokens = u.OutputTokensDetails.ThinkingTokens
	resp.Trace.ModelMS = result.DurationAPIMS
	if result.IsError {
		return resp, fmt.Errorf("claude returned error: %s", strings.TrimSpace(result.Result))
	}
	return resp, nil
}

// claudeBlocks returns the blocks of a message's content, none when the content is plain text.
func claudeBlocks(content jsontext.Value) []claudeBlock {
	var blocks []claudeBlock
	if content.Kind() != '[' || json.Unmarshal(content, &blocks, jsontext.AllowInvalidUTF8(true)) != nil {
		return nil
	}
	return blocks
}

// claudeText is a tool result's content as text, with "[image]" and the like for what is not.
func claudeText(content jsontext.Value) string {
	if content.Kind() != '[' {
		return plainText(content)
	}
	var parts []string
	for _, b := range claudeBlocks(content) {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		} else {
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

// plainText is the string v holds, or v itself when it is another JSON value.
func plainText(v jsontext.Value) string {
	var s string
	if v.Kind() == '"' && json.Unmarshal(v, &s, jsontext.AllowInvalidUTF8(true)) == nil {
		return s
	}
	return string(v)
}

type agyEvent struct {
	Event string `json:"event"`
	Init  struct {
		Model string `json:"model"`
	} `json:"init"`
	Step struct {
		Index           int      `json:"step_index"`
		State           string   `json:"state"`
		Type            string   `json:"step_type"`
		ToolName        string   `json:"tool_name"`
		DurationSeconds *float64 `json:"duration_seconds"`
		Tool            struct {
			Parameters jsontext.Value `json:"parameters"`
			Output     jsontext.Value `json:"output"`
		} `json:"tool_info"`
	} `json:"step_update"`
	Result *agyResult `json:"result"`
}

type agyResult struct {
	Status   string  `json:"status"`
	Response string  `json:"response"`
	Error    string  `json:"error"`
	CostUSD  float64 `json:"cost_usd"`
	Usage    struct {
		InputTokens     int64  `json:"input_tokens"`  // without the cached ones
		OutputTokens    int64  `json:"output_tokens"` // with the thinking ones
		ThinkingTokens  *int64 `json:"thinking_tokens"`
		CacheReadTokens *int64 `json:"cache_read_tokens"`
	} `json:"usage"`
}

// parseAgy reads the output of `agy --output-format stream-json`. On an error the response still holds
// what the stream told.
func parseAgy(model string, stream []byte) (Response, error) {
	evs := events[agyEvent](stream)
	if len(evs) == 0 {
		return Response{}, errNoResult
	}
	var made calls
	var models []string
	replies := map[int]*int64{} // durations by step: a reply arrives as several updates
	var result *agyResult
	for _, e := range evs {
		if e.Result != nil {
			result = e.Result
		}
		if e.Event == "init" && e.Init.Model != "" {
			models = []string{e.Init.Model}
		}
		if e.Event != "step_update" {
			continue
		}
		var ms *int64
		if e.Step.DurationSeconds != nil {
			ms = new(int64(math.Round(*e.Step.DurationSeconds * 1000)))
		}
		switch e.Step.Type {
		case "agent_response":
			replies[e.Step.Index] = ms // the last update has it
		case "tool":
			call := made.start(fmt.Sprint(e.Step.Index), e.Step.ToolName, e.Step.Tool.Parameters)
			if e.Step.State != "ACTIVE" {
				call.Output, call.MS = trace.Bound(plainText(e.Step.Tool.Output)), ms
			}
		}
	}
	resp := Response{Trace: newTrace(len(replies), made, models)}
	if result == nil {
		return resp, errNoResult
	}
	u := result.Usage
	var cached int64
	if u.CacheReadTokens != nil {
		cached = *u.CacheReadTokens
	}
	resp.Text = result.Response
	resp.InputTokens = u.InputTokens + cached
	resp.OutputTokens = u.OutputTokens
	resp.CostUSD = result.CostUSD
	if resp.CostUSD == 0 {
		resp.CostUSD = EstimateCost(model, u.InputTokens, cached, u.OutputTokens)
	}
	resp.Trace.CachedTokens = u.CacheReadTokens
	resp.Trace.ThinkingTokens = u.ThinkingTokens
	resp.Trace.ModelMS = totalMS(slices.Collect(maps.Values(replies)))
	if result.Status != "" && !strings.EqualFold(result.Status, "SUCCESS") {
		detail := strings.TrimSpace(result.Error)
		if detail == "" {
			detail = strings.TrimSpace(result.Response)
		}
		return resp, fmt.Errorf("agy status %s: %s", result.Status, detail)
	}
	return resp, nil
}
