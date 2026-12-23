// Package report formats structured terminal output, JSON exports, and a local HTML viewer
// backed by SQLite for easy reading and run-to-run diffing.
package report

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/tweety53/flow-eval/internal/store"
)

// WriteJSON encodes v as indented JSON.
func WriteJSON(w io.Writer, v any) error {
	data, err := json.Marshal(v, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

// WriteRunList prints a clean aligned table of runs.
func WriteRunList(w io.Writer, runs []store.RunSummary) error {
	var out, table strings.Builder
	if len(runs) == 0 {
		_, err := io.WriteString(w, "No runs recorded yet.\n")
		return err
	}
	fmt.Fprintln(&table, "ID\tKIND\tROLE\tFLOW ROLE\tMODEL\tEFFORT\tPASS\tSCORE\tCOST\tJUDGE COST\tTOKENS\tAVG WALL")
	for _, r := range runs {
		fr := r.FlowRole
		if fr == "" {
			fr = "basic"
		}
		fmt.Fprintf(&table, "%s\t%s\t%s\t%s\t%s\t%s\t%d/%d (%.0f%%)\t%.1f\t%s\t%s\t%s\t%.1fs\n",
			r.ID, r.CaseKind, r.Role, fr, r.Model, r.Effort,
			r.Passes, r.ValidTrials, r.PassRate*100,
			r.MeanScore, money(r.TotalCostUSD), cmp.Or(judgeCost(r.Run, r.Cost), "-"), formatTokens(r.TotalTokens), float64(r.AvgWallMS)/1000)
	}
	if err := writeTable(&out, table.String()); err != nil {
		return err
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// WriteRunDetail prints a structured single-run report.
func WriteRunDetail(w io.Writer, d store.RunDetail) error {
	var out, table strings.Builder
	s := d.Summary
	fmt.Fprintf(&out, "Run:      %s", s.ID)
	if s.Interrupted {
		fmt.Fprint(&out, "  [INTERRUPTED]")
	}
	fmt.Fprintln(&out)
	fmt.Fprintf(&out, "Cases:    %s %s  |  Harness: %s  |  Model: %s (%s)  |  k=%d\n",
		s.CaseKind, s.Role, s.Harness, s.Model, s.Effort, s.K)
	if s.FlowRole != "" {
		fmt.Fprintf(&out, "Flow:     %s\n", s.FlowRole)
	}
	fmt.Fprintf(&out, "Prompt:   %s (%s)\n", s.PromptName, shortHash(s.PromptHash))
	if judged(s.Run) {
		fmt.Fprintf(&out, "Judge:    %s · %s  |  cost %s\n", judgeName(s.Run), s.JudgeHarness, judgeCost(s.Run, s.Cost))
	}
	fmt.Fprintf(&out, "Summary:  pass %d/%d (%.0f%%)  |  score %.1f  |  cost %s  |  avg wall %.1fs  |  tokens %s (%s in / %s out)\n",
		s.Passes, s.ValidTrials, s.PassRate*100, s.MeanScore, money(s.TotalCostUSD), float64(s.AvgWallMS)/1000,
		formatTokens(s.TotalTokens), formatTokens(s.TotalInputTokens), formatTokens(s.TotalOutputTokens))
	fmt.Fprintf(&out, "Activity: %s  |  %s\n\n", strings.Join(activity(d.Totals), "  |  "), reportedModel(s.Harness, d.Trials))

	fmt.Fprintln(&table, "STATUS\tCASE\tPASS\tSCORE\tCOST\tJUDGE COST\tTOKENS\tAVG WALL\tNOTE")
	for _, c := range d.Cases {
		icon := "✅"
		if c.ValidTrials == 0 {
			icon = "⚠️"
		} else if c.Passes == 0 {
			icon = "❌"
		} else if c.Passes < c.ValidTrials {
			icon = "🟡"
		}
		fmt.Fprintf(&table, "%s\t%s\t%d/%d\t%.1f\t%s\t%s\t%s\t%.1fs\t%s\n",
			icon, c.CaseID, c.Passes, c.ValidTrials, c.MeanScore,
			money(c.TotalCostUSD), cmp.Or(judgeCost(s.Run, c.Cost), "-"), formatTokens(c.TotalTokens), float64(c.AvgWallMS)/1000, truncate(c.Summary, 72))
	}
	if err := writeTable(&out, table.String()); err != nil {
		return err
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// WriteRunDiff prints a structured side-by-side comparison of two runs.
func WriteRunDiff(w io.Writer, d store.RunDiff) error {
	var out, table strings.Builder
	badge := "➖ SAME"
	switch d.Verdict {
	case store.VerdictNoSharedCases, store.VerdictNotScored:
		badge = "⚠️ " + strings.ToUpper(d.Verdict)
	case "improved":
		badge = "📈 IMPROVED"
	case "regressed":
		badge = "📉 REGRESSED"
	}

	fmt.Fprintf(&out, "Diff (%s %s):  %s\n", d.Base.CaseKind, d.Base.Role, badge)
	fmt.Fprintf(&out, "  Base: %s  (%s %s/%s%s)\n", d.Base.ID, d.Base.Harness, d.Base.Model, d.Base.Effort, flowRoleTag(d.Base.FlowRole))
	fmt.Fprintf(&out, "  Cand: %s  (%s %s/%s%s)\n", d.Cand.ID, d.Cand.Harness, d.Cand.Model, d.Cand.Effort, flowRoleTag(d.Cand.FlowRole))
	if d.Base.PromptHash != d.Cand.PromptHash {
		fmt.Fprintf(&out, "  Prompt: %s (%s) -> %s (%s)\n", d.Base.PromptName, shortHash(d.Base.PromptHash), d.Cand.PromptName, shortHash(d.Cand.PromptHash))
	}
	fmt.Fprintf(&out, "  Delta: score %+.1f  |  pass %+.0f%%  |  cost %s  |  tokens %s  |  avg wall %+.1fs  (across %d shared cases)\n",
		d.ScoreDelta, d.PassRateDelta*100, signedMoney(d.CostDeltaUSD), signedTokens(d.TokensDelta), float64(d.WallMSDelta)/1000, len(d.Cases))
	if gradedApart(d) {
		fmt.Fprintf(&out, "  Note: %s\n", _verdictOnlyNote)
	}
	if len(d.OnlyInBase) > 0 {
		fmt.Fprintf(&out, "  Only in base: %s\n", strings.Join(d.OnlyInBase, ", "))
	}
	if len(d.OnlyInCand) > 0 {
		fmt.Fprintf(&out, "  Only in cand: %s\n", strings.Join(d.OnlyInCand, ", "))
	}
	fmt.Fprintln(&out)

	fmt.Fprintln(&table, "CHANGE\tCASE\tBASE\tCAND\tΔ SCORE\tΔ TOKENS\tΔ COST")
	for _, c := range d.Cases {
		icon := "·"
		switch c.Status {
		case "improved":
			icon = "▲"
		case "regressed":
			icon = "▼"
		}
		fmt.Fprintf(&table, "%s %s\t%s\t%.1f (%d/%d)\t%.1f (%d/%d)\t%+.1f\t%s\t%s\n",
			icon, c.Status, c.CaseID,
			c.BaseScore, c.BasePasses, c.BaseValid,
			c.CandScore, c.CandPasses, c.CandValid,
			c.ScoreDelta, signedTokens(c.TokensDelta), signedMoney(c.CostDeltaUSD))
	}
	if err := writeTable(&out, table.String()); err != nil {
		return err
	}

	// Print concise drill-down for changed or failing cases.
	var notes []store.CaseDiff
	for _, c := range d.Cases {
		if c.Status != "same" || c.CandPasses < c.CandValid {
			notes = append(notes, c)
		}
	}
	if len(notes) > 0 {
		fmt.Fprintln(&out, "\nCase differences & failures:")
		for _, c := range notes {
			fmt.Fprintf(&out, "  • %s [%s]:\n", c.CaseID, c.Status)
			if c.BaseSummary != "" {
				fmt.Fprintf(&out, "      base: %s\n", truncate(c.BaseSummary, 100))
			}
			if c.CandSummary != "" {
				fmt.Fprintf(&out, "      cand: %s\n", truncate(c.CandSummary, 100))
			}
		}
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// writeTable appends the tab-separated rows to b, aligned.
func writeTable(b *strings.Builder, rows string) error {
	tw := tabwriter.NewWriter(b, 0, 2, 2, ' ', 0)
	if _, err := io.WriteString(tw, rows); err != nil {
		return err
	}
	return tw.Flush()
}

func formatTokens(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	var s string
	switch {
	case n >= 1_000_000:
		s = fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 1_000:
		s = fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		s = fmt.Sprintf("%d", n)
	}
	if neg {
		return "-" + s
	}
	return s
}

func signedTokens(n int64) string {
	if n > 0 {
		return "+" + formatTokens(n)
	}
	return formatTokens(n)
}

func flowRoleTag(fr string) string {
	if fr == "" {
		return ""
	}
	return " · flow:" + fr
}

func signedMoney(v float64) string {
	if v < 0 {
		return fmt.Sprintf("-$%.4f", -v)
	}
	return fmt.Sprintf("+$%.4f", v)
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

func truncate(s string, max int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-1]) + "…"
}
