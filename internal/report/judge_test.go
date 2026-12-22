package report

import (
	"bytes"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
)

func TestDrift_LeavesOutTheJudge(t *testing.T) {
	spent := func(model, judge float64) *cell {
		return &cell{scored: true, sec: 10, cost: model, judge: store.Cost{JudgeCostUSD: judge}, trials: 1}
	}
	twice := spent(2, 2)
	twice.trials = 2
	for _, tc := range []struct {
		name      string
		prev, now *cell
		want      string
	}{
		{"only the judge got costlier", spent(1, 0.1), spent(1, 5), ""},
		{"the model got costlier", spent(1, 5), spent(1.5, 0.1), "50% costlier"},
		{"the same price each, over more trials", spent(1, 1), twice, ""},
		{"the model got cheaper", spent(2, 0.1), spent(1, 5), "50% cheaper"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.now.prev = tc.prev
			if got := drift([]*cell{tc.now}); got != tc.want {
				t.Errorf("drift = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrice_NeverRoundsToNothing(t *testing.T) {
	for v, want := range map[float64]string{0: "$0.00", 0.0004: "<$0.01", 0.005: "$0.01", 1.234: "$1.23"} {
		if got := price(v); got != want {
			t.Errorf("price(%v) = %q, want %q", v, got, want)
		}
	}
}

// text strips the styles, scripts and tags from page and collapses its white space.
func text(page string) string {
	page = regexp.MustCompile(`(?s)<(style|script)>.*?</(?:style|script)>`).ReplaceAllString(page, " ")
	return strings.Join(strings.Fields(html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(page, " "))), " ")
}

func TestPages_ShowTheJudge(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root := t.TempDir()
	dir := filepath.Join(root, "generic", "review", "leak")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"case.json":  `{"id":"leak","role":"review","title":"L"}`,
		"diff.patch": "diff --git a/x.go b/x.go\n",
		"labels.json": `{"defects":[{"id":"D1","file":"x.go","line":7,"severity":"critical","summary":"rows never closed"},
			{"id":"D2","file":"y.go","severity":"important","summary":"error dropped"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	verdict := `{"matched":["D1"],"missed":["D2"],"false_positives":["claims a race"],"summary":"half of it"}`
	for i, r := range []struct {
		run   store.Run
		trial store.Trial
	}{
		{store.Run{ID: "first", Role: "review"}, store.Trial{CaseID: "leak", CostUSD: 0.25, JudgeCostUSD: 0.75, DetailsJSON: verdict, Summary: "half of it"}},
		{store.Run{ID: "new", Role: "review", JudgeHarness: "claude", JudgeModel: "opus", JudgeEffort: "high"},
			store.Trial{CaseID: "leak", CostUSD: 0.5, JudgeCostUSD: 0.25, DetailsJSON: verdict, Summary: "half of it", Trace: fullTrace()}},
		{store.Run{ID: "gone", Role: "review"}, store.Trial{CaseID: "deleted", JudgeCostUSD: 0.25, DetailsJSON: `{"matched":[],"missed":["D9"],"false_positives":[],"summary":"s"}`, Summary: "s"}},
		{store.Run{ID: "clean", Role: "review"}, store.Trial{CaseID: "c", JudgeCostUSD: 0.25, DetailsJSON: `{"matched":[],"missed":[],"false_positives":[],"summary":"s"}`, Summary: "s"}},
		{store.Run{ID: "failed", Role: "review", JudgeModel: "opus", JudgeEffort: "high"},
			store.Trial{CaseID: "f", CostUSD: 0.5, JudgeCostUnknown: true, InfraError: true, Error: "why it failed"}},
		{store.Run{ID: "unreadable", Role: "review"}, store.Trial{CaseID: "u", JudgeCostUSD: 0.25, DetailsJSON: "{", Summary: "kept summary"}},
		{store.Run{ID: "impl", Role: "impl"}, store.Trial{CaseID: "i", CostUSD: 0.5, Summary: "all green"}},
	} {
		r.run.Harness, r.run.Model, r.run.Effort, r.run.K, r.run.StartedAt = "claude", "haiku", "low", 1, _day.AddDate(0, 0, i)
		r.run.PromptHash, r.run.PromptText = "0123456789", "Review the diff"
		r.trial.RunID, r.trial.TrialNum = r.run.ID, 1
		createRun(t, st, r.run)
		if err := st.RecordTrial(t.Context(), r.trial); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(st, root)
	if n := strings.Count(text(get(t, h, "/diff?base=first&cand=new")), "haiku low, no flow · 0/1 passed · 1 Dec 09:00"); n != 2 {
		t.Errorf("%d pickers offer the first run, want 2", n)
	}
	for _, tc := range []struct {
		path         string
		want, unwant []string
	}{
		{"/runs/new", []string{
			"Model price $0.5000 in total", "Judge price $0.2500 opus high · claude", "The model price leaves out the judge.", "· $0.5000 · judge $0.2500 ·", "Judge verdict (opus high)", "missed 1 of 2 defects, 1 false positive",
			"Prompt prompts/review.md (01234567) Review the diff",
			"Found D1 rows never closed x.go:7 · critical Missed D2 error dropped y.go · important False positives claims a race Summary half of it",
		}, []string{"not recorded"}},
		{"/runs/gone", []string{"Found none Missed D9 False positives none"}, nil},
		{"/runs/clean", []string{"Found no defects to find Missed none"}, nil},
		{"/runs/impl", []string{"Model price $0.5000 in total", "all green"}, []string{"udge"}},
		{"/history", []string{"$0.50 total judge $0.25", "$0.50 total judge not recorded"}, nil},
		{"/runs/failed", []string{"Judge price not recorded opus high", "· $0.5000 · judge not recorded ·", "why it failed"}, []string{"$0.0000", "Judge verdict"}},
		{"/runs/unreadable", []string{"kept summary"}, []string{"Judge verdict"}},
		{"/diff?base=first&cand=new", []string{
			"Model price $0.2500 $0.5000 +$0.2500", "Prompt prompts/review.md (01234567) prompts/review.md (01234567)",
			"leak same ✗ 0 0.0s · $0.2500 ✗ 0 0.0s · $0.5000",
		}, []string{"$0.7500"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			page := text(get(t, h, tc.path))
			for _, want := range tc.want {
				if !strings.Contains(page, want) {
					t.Errorf("page misses %q:\n%s", want, page)
				}
			}
			for _, unwant := range tc.unwant {
				if strings.Contains(page, unwant) {
					t.Errorf("page shows %q:\n%s", unwant, page)
				}
			}
		})
	}
}

func TestJudgeCost_SaysWhatIsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cost       store.Cost
		line, full string
	}{
		{"known", store.Cost{JudgeCostUSD: 0.25}, "judge $0.25", "$0.2500"},
		{"failed", store.Cost{JudgeCostUnknown: true}, "judge not recorded", "not recorded"},
		{"one of several failed", store.Cost{JudgeCostUSD: 0.25, JudgeCostUnknown: true}, "judge $0.25, some not recorded", "$0.2500, some not recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := judgeLine(tc.cost); got != tc.line {
				t.Errorf("line = %q, want %q", got, tc.line)
			}
			if got := judgeCost("review", tc.cost); got != tc.full {
				t.Errorf("cost = %q, want %q", got, tc.full)
			}
		})
	}
}

func TestNewCell_CountsTheJudgeOfAnUnscoredTrial(t *testing.T) {
	c := newCell(store.Run{}, []store.Trial{{JudgeCostUSD: 0.25}, {JudgeCostUSD: 0.5, InfraError: true}})
	if c.judge.JudgeCostUSD != 0.75 {
		t.Errorf("judge = %v, want 0.75", c.judge.JudgeCostUSD)
	}
}

func TestReadDefects_SkipsOnlyTheUnreadableCase(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "labels.json"), []byte(`{"defects":[{"id":"D1","summary":"bug"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := readDefects([]cases.Case{{ID: "broken", Dir: t.TempDir()}, {ID: "good", Dir: dir}})
	if len(got) != 1 || got[caseKey{"good", "D1"}].Summary != "bug" {
		t.Errorf("defects = %+v, want the good case's", got)
	}
}

func TestLoadDefects_LogsAnInvalidCase(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "generic", "review", "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	loadDefects(root, "generic")
	if !strings.Contains(log.String(), "broken") {
		t.Errorf("log = %q, want the invalid case named", log.String())
	}
}

func TestTerminal_ShowsPrices(t *testing.T) {
	judge := store.Cost{JudgeCostUSD: 0.25}
	var list, show, diff strings.Builder
	WriteRunList(&list, []store.RunSummary{{Role: "review", TotalCostUSD: 1, Cost: judge}, {Role: "impl", TotalCostUSD: 2}})
	WriteRunDetail(&show, store.RunDetail{
		Summary: store.RunSummary{Role: "review", JudgeHarness: "agy", JudgeModel: "opus", JudgeEffort: "high", PromptName: "p.md", PromptHash: "0123456789", TotalCostUSD: 1, Cost: judge},
		Cases:   []store.CaseSummary{{CaseID: "c", TotalCostUSD: 3, Cost: judge}},
	})
	WriteRunDiff(&diff, store.RunDiff{CostDeltaUSD: 1, Cases: []store.CaseDiff{{CaseID: "c", CostDeltaUSD: -3}}})
	for _, tc := range []struct{ name, out, want string }{
		{"list", list.String(), `\$1\.0000 +\$0\.2500 `},
		{"list without a judge", list.String(), `\$2\.0000 +- `},
		{"show judge", show.String(), `Judge:    opus high · agy  \|  cost \$0\.2500\n`},
		{"show total", show.String(), `cost \$1\.0000  \|`},
		{"show prompt", show.String(), `Prompt:   p\.md \(01234567\)\n`},
		{"diff total", diff.String(), `cost \+\$1\.0000  \|`},
		{"diff case", diff.String(), `-\$3\.0000\n`},
		{"show case", show.String(), `\$3\.0000 +\$0\.2500 `},
	} {
		if !regexp.MustCompile(tc.want).MatchString(tc.out) {
			t.Errorf("%s misses %s:\n%s", tc.name, tc.want, tc.out)
		}
	}
}
