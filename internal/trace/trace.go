// Package trace describes what an agent did during one trial: its turns, tool calls, and where its
// tokens and time went.
package trace

import (
	"fmt"
	"unicode/utf8"
)

// MaxText bounds the bytes kept of a tool call's input and of its output.
const MaxText = 4 << 10

// Totals counts an agent's work over one trial, or over several. A nil field was not recorded,
// which is not the same as zero.
type Totals struct {
	Turns          *int64 `json:"turns,omitzero"`           // replies of the model
	ToolCalls      *int64 `json:"tool_calls,omitzero"`      // calls the model made
	CachedTokens   *int64 `json:"cached_tokens,omitzero"`   // part of the input tokens
	ThinkingTokens *int64 `json:"thinking_tokens,omitzero"` // part of the output tokens
	ModelMS        *int64 `json:"model_ms,omitzero"`        // waiting on the model
	ToolMS         *int64 `json:"tool_ms,omitzero"`         // running tools; calls made at once each count in full

	// Incomplete is set on a sum when some of its trials lack a field that others have.
	Incomplete bool `json:"totals_incomplete,omitzero"`
}

// Trace is the record of one trial.
type Trace struct {
	Totals
	// ReportedModel is the model the CLI said it used: the exact id from claude, the requested alias from agy.
	ReportedModel string `json:"reported_model,omitempty"`
	Calls         []Call `json:"calls,omitempty"` // in the order they were made
}

// Call is one tool call. Input and Output hold at most MaxText bytes and a note of what was cut.
type Call struct {
	Name   string `json:"name"`
	Input  string `json:"input"` // JSON, unless cut
	Output string `json:"output"`
	MS     *int64 `json:"ms,omitzero"` // nil when the call did not finish
}

func (t *Totals) fields() [6]**int64 {
	return [...]**int64{&t.Turns, &t.ToolCalls, &t.CachedTokens, &t.ThinkingTokens, &t.ModelMS, &t.ToolMS}
}

// Recorded reports whether any field is known.
func (t Totals) Recorded() bool {
	for _, f := range t.fields() {
		if *f != nil {
			return true
		}
	}
	return false
}

// Sum adds up all. A field is nil when none of all has it, and covers only those that do.
func Sum(all []Totals) Totals {
	var sum Totals
	for i, into := range sum.fields() {
		known := 0
		var n int64
		for _, t := range all {
			sum.Incomplete = sum.Incomplete || t.Incomplete
			if v := *t.fields()[i]; v != nil {
				known++
				n += *v
			}
		}
		if known > 0 {
			*into = new(n)
			sum.Incomplete = sum.Incomplete || known < len(all)
		}
	}
	return sum
}

// Bound cuts s to MaxText bytes, between characters, and says how long it was.
func Bound(s string) string {
	if len(s) <= MaxText {
		return s
	}
	end := MaxText
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return fmt.Sprintf("%s\n… cut, %d bytes in all", s[:end], len(s))
}
