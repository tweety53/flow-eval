package report

import (
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

func fullTrace() trace.Trace {
	return trace.Trace{
		Totals: trace.Totals{
			Turns: new(int64(3)), ToolCalls: new(int64(2)), CachedTokens: new(int64(88001)), ThinkingTokens: new(int64(164)),
			ModelMS: new(int64(3402)), ToolMS: new(int64(102)),
		},
		ReportedModel: "claude-sonnet-5-6",
		Calls: []trace.Call{
			{Name: "Read", Input: `{"file_path":"<a>.txt"}`, Output: "the word is kiwi", MS: new(int64(41))},
			{Name: "Bash", Input: `{"command":"sleep 9"}`},
		},
	}
}

func TestActivity_SaysWhatIsNotRecorded(t *testing.T) {
	full := fullTrace().Totals
	partial := trace.Sum([]trace.Totals{full, {}})
	for _, tc := range []struct {
		name string
		in   trace.Totals
		want []string
	}{
		{"nothing", trace.Totals{}, []string{"turns and tool calls not recorded"}},
		{"all", full, []string{"3 turns · 2 tool calls", "88.0k cached · 164 thinking tokens", "model 3.4s · tools 0.1s"}},
		{"some trials", partial, []string{"3 turns · 2 tool calls", "88.0k cached · 164 thinking tokens", "model 3.4s · tools 0.1s", "some trials not fully recorded"}},
		{"a cut stream", trace.Totals{Turns: new(int64(1)), ToolCalls: new(int64(0)), ToolMS: new(int64(0))},
			[]string{"1 turn · 0 tool calls", "cached and thinking tokens not recorded", "model not recorded · tools 0.0s"}},
		{"cached tokens only", trace.Totals{CachedTokens: new(int64(5))},
			[]string{"turns not recorded · tool calls not recorded", "5 cached · thinking tokens not recorded", "model not recorded · tools not recorded"}},
		{"thinking tokens only", trace.Totals{ThinkingTokens: new(int64(5))},
			[]string{"turns not recorded · tool calls not recorded", "cached tokens not recorded · 5 thinking tokens", "model not recorded · tools not recorded"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := activity(tc.in); !slices.Equal(got, tc.want) {
				t.Errorf("activity = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPages_ShowWhatTheAgentDid(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	alias := trace.Trace{Totals: trace.Totals{Turns: new(int64(1)), ToolCalls: new(int64(0))}, ReportedModel: "gemini-4-neon-low"}
	for i, r := range []struct {
		id, harness string
		trace       trace.Trace
	}{{"new", "claude", fullTrace()}, {"old", "claude", trace.Trace{}}, {"agy", "agy", alias}} {
		createRun(t, st, store.Run{ID: r.id, Role: "impl", Harness: r.harness, Model: "m", K: 1, StartedAt: _day.AddDate(0, 0, i)})
		if err := st.RecordTrial(t.Context(), store.Trial{RunID: r.id, CaseID: "c", TrialNum: 1, Trace: r.trace}); err != nil {
			t.Fatal(err)
		}
	}
	// One run of two trials, the second without a trace.
	if err := st.RecordTrial(t.Context(), store.Trial{RunID: "agy", CaseID: "d", TrialNum: 1}); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(st, t.TempDir())
	for _, tc := range []struct {
		path   string
		want   []string
		unwant string
	}{
		{"/runs/new", []string{
			"exact model claude-sonnet-5-6", "Turns 3 2 tool calls", "Time of all trials model 3.4s · tools 0.1s Trials per case 1", "88.0k cached · 164 thinking tokens",
			"3 turns · 2 tool calls · 88.0k cached · 164 thinking tokens · model 3.4s · tools 0.1s", "Tool calls (2)",
			"c failed 0.0 0.0s · $0.0000",
			`1. Read 0.04s · {"file_path":"<a>.txt"} Input {"file_path":"<a>.txt"} Output the word is kiwi`,
			`2. Bash not finished · {"command":"sleep 9"} Input {"command":"sleep 9"} Output none`,
		}, "not recorded"},
		{"/runs/old", []string{"exact model not recorded", "Turns not recorded tool calls not recorded", "turns and tool calls not recorded"}, "Tool calls ("},
		{"/runs/agy", []string{"model alias gemini-4-neon-low, exact model not reported", "1 turn · 0 tool calls", "Turns 1 0 tool calls, some trials not fully recorded"}, "Tool calls ("},
		{"/history", []string{"3 turns · 2 tool calls 88.0k cached · 164 thinking tokens model 3.4s · tools 0.1s", "turns and tool calls not recorded"}, "kiwi"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			page := text(get(t, h, tc.path))
			for _, want := range tc.want {
				if !strings.Contains(page, want) {
					t.Errorf("page misses %q:\n%s", want, page)
				}
			}
			if strings.Contains(page, tc.unwant) {
				t.Errorf("page shows %q:\n%s", tc.unwant, page)
			}
		})
	}
}

func TestWriteRunDetail_ShowsWhatTheAgentDid(t *testing.T) {
	tr := fullTrace()
	var b strings.Builder
	if err := WriteRunDetail(&b, store.RunDetail{Totals: tr.Totals, Trials: []store.Trial{{Trace: tr}}}); err != nil {
		t.Fatal(err)
	}
	if want := "Activity: 3 turns · 2 tool calls  |  88.0k cached · 164 thinking tokens  |  model 3.4s · tools 0.1s  |  exact model claude-sonnet-5-6\n"; !strings.Contains(b.String(), want) {
		t.Errorf("detail misses %q:\n%s", want, b.String())
	}
}

func TestLane_SumsEveryTrialOfEveryCase(t *testing.T) {
	did := func(tr store.Trial, turns int64) store.Trial {
		tr.Turns = &turns
		return tr
	}
	infra := store.Trial{CaseID: "a", InfraError: true}
	page := pageOf("", visualRun("1", "m", 0, "",
		did(trial("a", 100), 1), did(infra, 2), did(trial("b", 100), 4), did(store.Trial{CaseID: "c", InfraError: true}, 8)))
	for name, lane := range map[string]laneView{"suite": page.Rows[0].Suites[0].Lanes[noFlow], "whole run": page.Rows[0].Lanes[noFlow]} {
		if got := lane.Activity[0]; got != "15 turns · tool calls not recorded" {
			t.Errorf("%s = %q, want 15 turns, unscored trials included", name, got)
		}
	}
}

func TestReportedModel_NamesEachOnce(t *testing.T) {
	var trials []store.Trial
	for _, m := range []string{"m1", "m2", "", "m1"} {
		trials = append(trials, store.Trial{Trace: trace.Trace{ReportedModel: m}})
	}
	if got := reportedModel("claude", trials); got != "exact model m1, m2" {
		t.Errorf("model = %q", got)
	}
}

// closeAtEnd closes c when the test ends and fails the test if that fails.
func closeAtEnd(t testing.TB, c io.Closer) {
	t.Helper()
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
}
