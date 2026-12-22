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

func TestDrift_ComparesPricesOnTheSameFooting(t *testing.T) {
	apart := func(model, judge float64) *cell {
		return &cell{scored: true, sec: 10, cost: model, judge: store.Cost{JudgeCostUSD: judge}, trials: 1}
	}
	twice := apart(2, 2)
	twice.trials = 2
	together := func(sum float64, trials int) *cell {
		return &cell{scored: true, sec: 10, cost: sum, judge: store.Cost{CostIncludesJudge: true}, trials: trials}
	}
	for _, tc := range []struct {
		name      string
		prev, now *cell
		want      string
	}{
		{"only the judge got costlier", apart(1, 0.1), apart(1, 5), ""},
		{"the model got costlier", apart(1, 5), apart(1.5, 0.1), "50% costlier"},
		{"the same total after the split", together(1.5, 1), apart(1, 0.5), ""},
		{"a higher total after the split", together(1, 1), apart(1, 0.5), "50% costlier incl. judge"},
		{"the same total each, over more trials", together(2, 1), twice, ""},
		{"both sums", together(2, 2), together(0.5, 1), "50% cheaper incl. judge"},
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

// text strips the tags from page and collapses its white space.
func text(page string) string {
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
		{store.Run{ID: "old", Role: "review"}, store.Trial{CaseID: "leak", CostUSD: 0.5, CostIncludesJudge: true, DetailsJSON: verdict, Summary: "half of it"}},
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
		r.trial.RunID, r.trial.TrialNum = r.run.ID, 1
		if err := st.CreateRun(t.Context(), r.run); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordTrial(t.Context(), r.trial); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(st, root)
	for _, tc := range []struct {
		path         string
		want, unwant []string
	}{
		{"/runs/old", []string{"0/1 0.0 $0.5000 incl. judge not recorded", "$0.5000 incl. judge · judge not recorded ·", "$0.5000 approx PAYG, incl. judge", "Judge Cost not recorded model not recorded", "· judge not recorded ·"}, []string{"$0.0000"}},
		{"/runs/new", []string{
			"$0.5000 approx PAYG, model only", "Judge Cost $0.2500 opus high · claude", "· $0.5000 · judge $0.2500 ·", "Judge verdict (opus high)",
			"Found D1 rows never closed x.go:7 · critical Missed D2 error dropped y.go · important False positives claims a race Summary half of it",
		}, []string{"not recorded"}},
		{"/runs/gone", []string{"Found none Missed D9 False positives none"}, nil},
		{"/runs/clean", []string{"Found no defects to find Missed none"}, nil},
		{"/runs/impl", []string{"$0.5000 approx PAYG Tokens", "all green"}, []string{"udge"}},
		{"/", []string{"$0.50 total judge $0.25", "$0.50 total incl. judge, price not recorded", "$0.50 incl. judge"}, nil},
		{"/runs/failed", []string{"Judge Cost not recorded opus high", "· $0.5000 · judge not recorded ·", "why it failed"}, []string{"$0.0000", "Judge verdict"}},
		{"/runs/unreadable", []string{"kept summary"}, []string{"Judge verdict"}},
		{"/diff?base=old&cand=new", []string{
			"Est. Cost Δ incl. judge +$0.2500 $0.5000 → $0.7500 incl. judge",
			"$0.5000 incl. judge) 0.0 (0/1 · 0 · 0.0s · $0.7500 incl. judge)",
			"+$0.2500 incl. judge Side-by-Side", "+$0.2500 incl. judge Base:",
			"Base: haiku (low) #1 FAIL · 0.0 · 0.0s · $0.5000 incl. judge ·",
		}, nil},
		{"/diff?base=new&cand=old", []string{"Candidate: haiku (low) #1 FAIL · 0.0 · 0.0s · $0.5000 incl. judge ·"}, nil},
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

func TestComparePage_MarksOldRunsInBothPickers(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, id := range []string{"a", "b"} {
		if err := st.CreateRun(t.Context(), store.Run{ID: id, Role: "review", Model: "m", K: 1, StartedAt: _day}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RecordTrial(t.Context(), store.Trial{RunID: "a", CaseID: "c", TrialNum: 1, CostUSD: 0.5, CostIncludesJudge: true}); err != nil {
		t.Fatal(err)
	}
	page := text(get(t, NewHandler(st, t.TempDir()), "/diff?base=a&cand=b"))
	if n := strings.Count(page, "$0.5000 incl. judge · 0.0s ["); n != 2 {
		t.Errorf("%d pickers mark the old run, want 2:\n%s", n, page)
	}
}

func TestJudgeCost_SaysWhatIsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cost       store.Cost
		line, full string
	}{
		{"known", store.Cost{JudgeCostUSD: 0.25}, "judge $0.25", "$0.2500"},
		{"held by the model's", store.Cost{CostIncludesJudge: true}, "incl.", "not recorded"},
		{"failed", store.Cost{JudgeCostUnknown: true}, "judge not recorded", "not recorded"},
		{"one of several failed", store.Cost{JudgeCostUSD: 0.25, JudgeCostUnknown: true}, "judge $0.25, some not recorded", "$0.2500, some not recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := judgeLine(tc.cost, "incl."); got != tc.line {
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

func TestTerminal_MarksCostsHoldingTheJudges(t *testing.T) {
	old := store.Cost{CostIncludesJudge: true}
	var list, show, diff strings.Builder
	WriteRunList(&list, []store.RunSummary{{Role: "review", TotalCostUSD: 1, Cost: old}, {Role: "impl", TotalCostUSD: 2}})
	WriteRunDetail(&show, store.RunDetail{
		Summary: store.RunSummary{Role: "review", TotalCostUSD: 1, Cost: old},
		Cases:   []store.CaseSummary{{CaseID: "c", TotalCostUSD: 3, Cost: old}},
	})
	WriteRunDiff(&diff, store.RunDiff{CostDeltaUSD: 1, CostIncludesJudge: true, Cases: []store.CaseDiff{{CaseID: "c", CostDeltaUSD: 3, CostIncludesJudge: true}}})
	for _, tc := range []struct{ name, out, want string }{
		{"list", list.String(), `\$1\.0000 incl\. judge +not recorded `},
		{"list without a judge", list.String(), `\$2\.0000 +- `},
		{"show total", show.String(), `cost \$1\.0000 incl\. judge  \|`},
		{"show case", show.String(), `\$3\.0000 incl\. judge +not recorded `},
		{"diff total", diff.String(), `cost \+\$1\.0000 incl\. judge  \|`},
		{"diff case", diff.String(), `\+\$3\.0000 incl\. judge\n`},
	} {
		if !regexp.MustCompile(tc.want).MatchString(tc.out) {
			t.Errorf("%s misses %s:\n%s", tc.name, tc.want, tc.out)
		}
	}
}

func TestWriteRunDetail_ShowsTheJudge(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  store.RunSummary
		want string
	}{
		{"apart", store.RunSummary{Role: "review", JudgeHarness: "agy", JudgeModel: "opus", JudgeEffort: "high", TotalCostUSD: 1, JudgeCostUSD: 0.25}, "Judge:    opus high · agy  |  cost $0.2500"},
		{"together", store.RunSummary{Role: "review", TotalCostUSD: 1, CostIncludesJudge: true}, "Judge:    model not recorded  |  cost not recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			WriteRunDetail(&b, store.RunDetail{Summary: tc.run})
			if !strings.Contains(b.String(), tc.want) {
				t.Errorf("detail misses %q:\n%s", tc.want, b.String())
			}
		})
	}
}
