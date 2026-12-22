package report

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

const _notRecorded = "not recorded"

// activity says what an agent did, one line each for its turns, its tokens, and its time.
func activity(t trace.Totals) []string {
	if !t.Recorded() {
		return []string{"turns and tool calls " + _notRecorded}
	}
	lines := []string{turnsLine(t), tokensLine(t), timeLine(t)}
	if t.Incomplete {
		lines = append(lines, "some trials not fully recorded")
	}
	return lines
}

func turnsLine(t trace.Totals) string {
	return counted(t.Turns, "turn") + " · " + counted(t.ToolCalls, "tool call")
}

func tokensLine(t trace.Totals) string {
	if t.CachedTokens == nil && t.ThinkingTokens == nil {
		return "cached and thinking tokens " + _notRecorded
	}
	if t.CachedTokens == nil {
		return "cached tokens " + _notRecorded + " · " + formatTokens(*t.ThinkingTokens) + " thinking tokens"
	}
	if t.ThinkingTokens == nil {
		return formatTokens(*t.CachedTokens) + " cached · thinking tokens " + _notRecorded
	}
	return formatTokens(*t.CachedTokens) + " cached · " + formatTokens(*t.ThinkingTokens) + " thinking tokens"
}

func timeLine(t trace.Totals) string {
	return "model " + known(t.ModelMS, wallSeconds) + " · tools " + known(t.ToolMS, wallSeconds)
}

// known formats n, or says that it was not recorded.
func known(n *int64, format func(int64) string) string {
	if n == nil {
		return _notRecorded
	}
	return format(*n)
}

func counted(n *int64, word string) string {
	if n == nil {
		return word + "s " + _notRecorded
	}
	return plural(int(*n), word)
}

func wallSeconds(ms int64) string { return fmt.Sprintf("%.1fs", float64(ms)/1000) }

// callSeconds is how long a tool call took. Most take less than wallSeconds can show.
func callSeconds(ms *int64) string {
	if ms == nil {
		return "not finished"
	}
	return fmt.Sprintf("%.2fs", float64(*ms)/1000)
}

// reportedModel names the models a run's CLI said it used. Agy only repeats the name it was given.
func reportedModel(harness string, trials []store.Trial) string {
	var models []string
	for _, t := range trials {
		if t.ReportedModel != "" && !slices.Contains(models, t.ReportedModel) {
			models = append(models, t.ReportedModel)
		}
	}
	switch {
	case len(models) == 0:
		return "exact model " + _notRecorded
	case harness == "agy":
		return "model alias " + strings.Join(models, ", ") + ", exact model not reported"
	default:
		return "exact model " + strings.Join(models, ", ")
	}
}
