package report

import (
	"bytes"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	closeAtEnd(t, st)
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

func TestPages_GradeVisualDefects(t *testing.T) {
	root := t.TempDir()
	writeCase(t, root, "visual", "chip", map[string]string{
		"mockup.png": "m", "capture.png": "c", "labels.json": `{"verdict":"mismatch","defects":[{"summary":"no border"},{"summary":"shifted down"}]}`,
	})
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	for i, r := range []struct {
		id, judge string
		trial     store.Trial
	}{
		{"old", "", store.Trial{Passed: true, Score: 100, Summary: "correct verdict: mismatch", DetailsJSON: `{"verdict":"mismatch","defects":["x"]}`}},
		{"new", "opus", store.Trial{Passed: true, Score: 50, JudgeCostUSD: 0.25, Summary: "half of it",
			DetailsJSON: `{"verdict":"mismatch","defects":["border gone","odd icon"],"matched":["D1"],"missed":["D2"],"false_positives":["odd icon"],"summary":"half of it"}`}},
		{"newer", "opus", store.Trial{Summary: "false pass", DetailsJSON: `{"verdict":"match"}`}},
	} {
		run := store.Run{ID: r.id, Role: "visual", Harness: "claude", Model: "haiku", Effort: "low", K: 1, StartedAt: _day.AddDate(0, 0, i)}
		if r.judge != "" {
			run.JudgeHarness, run.JudgeModel, run.JudgeEffort = "claude", r.judge, "high"
		}
		createRun(t, st, run)
		r.trial.RunID, r.trial.CaseID, r.trial.TrialNum, r.trial.CostUSD = r.id, "chip", 1, 0.5
		if err := st.RecordTrial(t.Context(), r.trial); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(st, root)
	const path = "/cases/generic/visual/chip"
	for _, tc := range []struct {
		path         string
		want, unwant []string
	}{
		{"/runs/new", []string{
			"missed 1 of 2 defects, 1 false positive", "Judge verdict (opus high)", "judge $0.2500",
			"Found D1 no border Missed D2 shifted down False positives odd icon Summary half of it",
		}, []string{_verdictOnlyNote}},
		{"/runs/old", []string{"correct verdict: mismatch", _verdictOnlyNote}, []string{"Judge"}},
		{"/runs/newer", []string{"false pass"}, []string{"Judge verdict", _verdictOnlyNote}},
		{path, []string{"D1, no border", _verdictOnlyNote, _judgeNote}, nil},
		{path + "/runs/new", []string{"Said mismatch, expected mismatch, Found D1, Missed D2 , 1 false positive", "Judge: half of it", "Defects named, 2 border gone odd icon", "Judge price $0.250"}, nil},
		{path + "/runs/old", []string{"defects not graded", "Judge price not judged"}, nil},
		{"/history", []string{_verdictOnlyNote}, nil},
		{"/history?suite=visual", []string{_verdictOnlyNote}, nil},
		{"/diff?base=old&cand=new", []string{_verdictOnlyNote}, nil},
		{"/diff?base=new&cand=newer", nil, []string{_verdictOnlyNote}},
		{"/", nil, []string{_verdictOnlyNote}}, // the latest result is a graded one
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

	var diff strings.Builder
	d, err := st.DiffRuns(t.Context(), "old", "new", store.DefaultDiffMargin)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteRunDiff(&diff, d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff.String(), _verdictOnlyNote) {
		t.Errorf("diff does not say the runs were graded apart:\n%s", diff.String())
	}
}

func TestVerdictOnlyResults_AreMarkedAndNotComparedWithGradedOnes(t *testing.T) {
	old, graded := trial("a", 100), trial("a", 40)
	old.DetailsJSON = `{"verdict":"mismatch","defects":["x"]}`
	graded.DetailsJSON = `{"verdict":"mismatch","defects":["x"],"matched":["D1"],"missed":["D2"],"false_positives":[],"summary":"s"}`
	all := visualCases("a")
	launches := newHistory([]store.Launch{
		visualRun("1", "sonnet", 0, "", old), visualRun("2", "sonnet", 1, "", old),
		visualRun("3", "sonnet", 2, "", graded), visualRun("4", "sonnet", 3, "", trial("a", 100)),
	}, all)
	var got []cellStatus
	for _, l := range launches {
		got = append(got, l.cells[noFlow][caseKey{"visual", "a"}].status)
	}
	if want := []cellStatus{statusFirst, statusSame, statusFirstFail, statusBetter}; !slices.Equal(got, want) {
		t.Errorf("statuses = %v, want %v", got, want)
	}
	for n, want := range map[int]bool{2: true, 3: false} { // by whose result is the latest
		note := newSummaryPage("generic", all, launches[:n]).Roles[0].Verdict.Note
		if strings.Contains(note, _verdictOnlyNote) != want {
			t.Errorf("after %d launches the summary says %q", n, note)
		}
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
			if got := judgeCost(store.Run{Role: "review"}, tc.cost); got != tc.full {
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
	loadDefects(root, "generic", "review")
	if !strings.Contains(log.String(), "broken") {
		t.Errorf("log = %q, want the invalid case named", log.String())
	}
}

func TestTerminal_ShowsPrices(t *testing.T) {
	judge := store.Cost{JudgeCostUSD: 0.25}
	var list, show, diff strings.Builder
	if err := WriteRunList(&list, []store.RunSummary{{Role: "review", TotalCostUSD: 1, Cost: judge}, {Role: "impl", TotalCostUSD: 2}}); err != nil {
		t.Fatal(err)
	}
	if err := WriteRunDetail(&show, store.RunDetail{
		Summary: store.RunSummary{Role: "review", JudgeHarness: "agy", JudgeModel: "opus", JudgeEffort: "high", PromptName: "p.md", PromptHash: "0123456789", TotalCostUSD: 1, Cost: judge},
		Cases:   []store.CaseSummary{{CaseID: "c", TotalCostUSD: 3, Cost: judge}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := WriteRunDiff(&diff, store.RunDiff{CostDeltaUSD: 1, Cases: []store.CaseDiff{{CaseID: "c", CostDeltaUSD: -3}}}); err != nil {
		t.Fatal(err)
	}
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

func TestJudged_VisualRunNamingAHarnessWithoutAModel(t *testing.T) {
	r := store.Run{Role: "visual", JudgeHarness: "agy"}
	if got := judgeCost(r, store.Cost{JudgeCostUSD: 0.25}); got != "$0.2500" {
		t.Errorf("cost = %q, want the judge's", got)
	}
	var show strings.Builder
	if err := WriteRunDetail(&show, store.RunDetail{Summary: store.RunSummary{Role: "visual", JudgeHarness: "agy"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(show.String(), "Judge:    default model · agy") {
		t.Errorf("show misses the judge:\n%s", show.String())
	}
}

func TestJudgeName_FallsBackWhenTheModelIsEmpty(t *testing.T) {
	r := store.Run{Role: "visual", JudgeHarness: "agy", JudgeEffort: "low"}
	if got := judgeName(r); got != "default model low" {
		t.Errorf("name = %q", got)
	}
}

func TestJudgeFact_NamesTheJudgeAsElsewhere(t *testing.T) {
	d := store.RunDetail{
		Summary: store.RunSummary{Role: "visual", JudgeHarness: "agy", JudgeEffort: "low"},
		Trials:  []store.Trial{{Cost: store.Cost{JudgeCostUSD: 1}}},
	}
	if got := judgeFact(d).Note; got != "default model low" {
		t.Errorf("note = %q", got)
	}
}
