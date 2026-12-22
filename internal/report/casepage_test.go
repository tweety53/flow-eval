package report

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

// writeCase writes a case directory of a role under root.
func writeCase(t *testing.T, root, role, id string, files map[string]string) {
	t.Helper()
	files["case.json"] = `{"id":"` + id + `","role":"` + role + `","title":"Title of ` + id + `","verify":["go test ./..."]}`
	for name, body := range files {
		path := filepath.Join(root, "generic", role, id, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// caseServer serves one case of each suite, with runs of the review case "leak".
func caseServer(t *testing.T) http.Handler {
	t.Helper()
	root := t.TempDir()
	writeCase(t, root, "review", "leak", map[string]string{
		"diff.patch":  "diff --git a/x.go b/x.go\n+rows <- q\n",
		"labels.json": `{"defects":[{"id":"D1","file":"x.go","line":7,"severity":"critical","summary":"rows never closed"}]}`,
	})
	writeCase(t, root, "impl", "lru", map[string]string{
		"task.md": "Write the cache", "fixture/go.mod": "module x", "testdata/heldout/lru_test.go": "package x",
	})
	writeCase(t, root, "impl", "plain", map[string]string{"task.md": "No held-out tests", "fixture/go.mod": "module x"})
	writeCase(t, root, "visual", "chip", map[string]string{
		"mockup.png": "mock", "capture.png": "shot", "labels.json": `{"verdict":"mismatch","defects":[{"summary":"no border"}]}`,
	})
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for i, r := range []struct {
		id, launch, harness, model, effort, reported, flowRole, caseID, role string
		passed                                                               bool
	}{
		{"old", "old", "claude", "sonnet", "low", "", "", "leak", "review", true},
		{"alias", "alias", "claude", "sonnet", "low", "claude-sonnet-5-6", "", "leak", "review", true},
		{"pin", "pin", "claude", "claude-sonnet-5-6", "low", "claude-sonnet-5-6", "", "leak", "review", false},
		{"pinf", "pin", "claude", "claude-sonnet-5-6", "low", "claude-sonnet-5-6", "review-primary", "leak", "review", true},
		{"neon", "neon", "agy", "gemini-4-neon-low", "low", "gemini-4-neon-low", "", "leak", "review", true},
		{"other", "other", "claude", "haiku", "low", "claude-haiku-5-5", "", "lru", "impl", true},
		{"gone", "other", "claude", "haiku", "low", "claude-haiku-5-5", "", "removed", "visual", true},
		{"high", "high", "claude", "sonnet", "high", "claude-sonnet-5-6", "", "leak", "review", true},
	} {
		run := store.Run{ID: r.id, LaunchID: r.launch, Harness: r.harness, Model: r.model, Effort: r.effort, Role: r.role, FlowRole: r.flowRole,
			K: 1, StartedAt: _day.AddDate(0, 0, i), JudgeModel: "sonnet", JudgeEffort: "low"}
		createRun(t, st, run)
		tr := store.Trial{RunID: r.id, CaseID: r.caseID, TrialNum: 1, Passed: r.passed, CostUSD: 0.2, WallMS: 9000, InputTokens: 10, OutputTokens: 5,
			JudgeCostUSD: 0.014, Summary: "judge says", DetailsJSON: `{"matched":[],"missed":["D1"],"false_positives":["<i>wrong</i>"]}`,
			Output: `{"defects":[{"file":"x.go","line":3,"severity":"minor","summary":"naming"}]}`}
		if r.passed {
			tr.Score, tr.DetailsJSON = 100, `{"matched":["D1"],"missed":[],"false_positives":[]}`
		}
		if r.reported != "" {
			tr.Trace = fullTrace()
			tr.ReportedModel = r.reported
		}
		if err := st.RecordTrial(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
		if r.id == "pin" {
			tr.CaseID, tr.Summary = "another", "of another case"
			if err := st.RecordTrial(t.Context(), tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	return NewHandler(st, root)
}

// rowIDs lists the launches a page shows, in order.
func rowIDs(page string) string {
	var out []string
	for _, m := range regexp.MustCompile(`class="run" id="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, " ")
}

func TestCasePage_NarrowsToAModelHoweverItWasPassed(t *testing.T) {
	h := caseServer(t)
	const path = "/cases/generic/review/leak"
	for _, tc := range []struct {
		name, query, want string
	}{
		{"all models", "", "high neon pin alias old"},
		{"the family holds every run of it", "?model=sonnet&effort=low", "pin alias old"},
		{"a version holds the runs that reported it", "?model=sonnet-5.6&effort=low", "pin alias"},
		{"another effort", "?model=sonnet&effort=high", "high"},
		{"agy", "?model=gemini-4-neon&effort=low", "neon"},
		{"a model without a run of the case", "?model=haiku&effort=low", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rowIDs(get(t, h, path+tc.query)); got != tc.want {
				t.Errorf("rows = %q, want %q", got, tc.want)
			}
		})
	}
	var got []string
	for _, m := range regexp.MustCompile(`<option value="(?:\?[^"]*)?"(?: selected)?>([^<]*)<`).FindAllStringSubmatch(get(t, h, path), -1) {
		got = append(got, m[1])
	}
	want := []string{"All models", "sonnet · low", "sonnet-5.6 · low", "gemini-4-neon · low", "haiku · low (not run yet)", "haiku-5.5 · low (not run yet)",
		"sonnet · high", "sonnet-5.6 · high"}
	if !slices.Equal(got, want) {
		t.Errorf("models = %q, want %q", got, want)
	}
	if page := get(t, h, path+"?model=haiku&effort=low"); !strings.Contains(page, "Not run with haiku · low yet") {
		t.Error("a model without a run does not say so")
	}
	if page := text(get(t, h, path)); !strings.Contains(page, "sonnet low, ran 5.6") || !strings.Contains(page, "sonnet-5.6 low 100 → 0 ▼") {
		t.Errorf("rows do not name the models or compare a pinned run with the alias: %s", page)
	}
}

func TestCasePage_DashesAVersionOnlyWhenItsModelIsPicked(t *testing.T) {
	h := caseServer(t)
	for query, want := range map[string]struct{ solid, dashed, note bool }{
		"":                             {solid: true},
		"?model=sonnet&effort=low":     {solid: true, dashed: true, note: true},
		"?model=sonnet-5.6&effort=low": {dashed: true},
	} {
		page := get(t, h, "/cases/generic/review/leak"+query)
		if got := strings.Contains(page, `stroke-width="2"`); got != want.solid {
			t.Errorf("%q draws a model's line = %t, want %t", query, got, want.solid)
		}
		if got := strings.Contains(page, "stroke-dasharray"); got != want.dashed {
			t.Errorf("%q draws a dashed line = %t, want %t", query, got, want.dashed)
		}
		if got := strings.Contains(page, "A dashed line is"); got != want.note {
			t.Errorf("%q explains dashed lines = %t, want %t", query, got, want.note)
		}
	}
}

func TestCasePage_ShowsTheCase(t *testing.T) {
	h := caseServer(t)
	for path, want := range map[string][]string{
		"/cases/generic/review/leak": {"Title of leak", "D1, critical, x.go:7 rows never closed", "+rows <- q"},
		"/cases/generic/impl/lru":    {"go test ./...", "Held-out tests: lru_test.go", "Write the cache"},
		"/cases/generic/impl/plain":  {"No held-out tests"},
		"/cases/generic/visual/chip": {"Expected verdict: mismatch", "no border", "Not run yet"},
	} {
		page := text(get(t, h, path))
		for _, s := range want {
			if !strings.Contains(page, s) {
				t.Errorf("%s misses %q", path, s)
			}
		}
	}
	for name, want := range map[string]string{"mockup.png": "mock", "capture.png": "shot"} {
		if got := get(t, h, "/cases/generic/visual/chip/"+name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if page := get(t, h, "/"); !strings.Contains(page, `<a href="/cases/generic/review/leak">leak</a>`) ||
		!strings.Contains(page, ">removed<") || strings.Contains(page, "/visual/removed") {
		t.Error("the history does not link exactly the cases that still exist")
	}
	for _, path := range []string{
		"/cases/nope/review/leak", "/cases/generic/impl/leak", "/cases/generic/review/..%2Fleak", "/cases/generic/visual/chip/labels.json",
		"/cases/generic/review/leak?model=nope&effort=low", "/cases/generic/review/leak/runs/other",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s answered %d, want 404", path, rec.Code)
		}
	}
}

func TestCaseRun_ShowsBothSides(t *testing.T) {
	h := caseServer(t)
	page := get(t, h, "/cases/generic/review/leak/runs/pin")
	got := text(page)
	for _, want := range []string{
		"Time 9 s model 3 s, tools 0.1 s 9 s model 3 s, tools 0.1 s", "Price $0.200 $0.200", "Judge price $0.014 sonnet · low",
		"Turns 3 3", "Tool calls 2 Read 1, Bash 1", "Tokens in 10 88.0k cached", "Reported model claude-sonnet-5-6",
		"No flow Open run Missed D1 , 1 false positive Judge: judge says False positives <i>wrong</i>",
		"Flow Open run Found D1, no false positives", "Review, 1 finding x.go:3 minor naming",
		"2 tool calls in 3 turns 1 Read <a>.txt", "Output the word is kiwi", "2 Bash sleep 9",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the expanded run misses %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "of another case") || strings.Contains(got, "Average of") {
		t.Errorf("the expanded run holds another case's trial:\n%s", got)
	}
	if !strings.Contains(page, `href="/runs/pinf#case-leak"`) {
		t.Error("a side does not link to its run")
	}
	old := text(get(t, h, "/cases/generic/review/leak/runs/old"))
	for _, want := range []string{"Time 9 s split not recorded –", "Turns not recorded", "Reported model not recorded", "Tool calls not recorded"} {
		if !strings.Contains(old, want) {
			t.Errorf("a run without a trace misses %q:\n%s", want, old)
		}
	}
}

func TestCasePage_PassingCoversTheLastFiveTrials(t *testing.T) {
	c := cases.Case{ID: "a", Role: "visual", Kind: "generic"}
	timeout := store.Trial{CaseID: "a", InfraError: true}
	stored := []store.Launch{
		visualRun("1", "sonnet", 0, "", trial("a", 0), trial("a", 0)),
		visualRun("2", "sonnet", 1, "", trial("a", 100), timeout, trial("a", 100), trial("a", 100)),
		withPrompt(visualRun("3", "sonnet", 2, "", trial("a", 0)), "/tmp/x.md"),
		visualRun("4", "sonnet", 3, "", trial("a", 100)),
	}
	page := newCasePage(c, []cases.Case{c}, optionsOf(stored), nil, stored)
	want := []string{
		"1 Dec 09:00, sonnet low | 0 of last 2 trials passed",
		"2 Dec 09:00, sonnet low | 3 of last 5 trials passed",
		"4 Dec 09:00, sonnet low | 4 of last 5 trials passed",
	}
	if got := tips(page.Charts[noFlow].Panels[passing]); !slices.Equal(got, want) {
		t.Errorf("tooltips = %q, want %q", got, want)
	}
	if want := (headView{Share: "80%", Change: 20, Previous: true}); *page.Head != want {
		t.Errorf("head = %+v, want %+v", *page.Head, want)
	}
	if got := []string{page.Rows[1].Model, page.Rows[2].Model}; !slices.Equal(got, []string{"sonnet low, prompt /tmp/x.md", "sonnet low, 4 trials"}) {
		t.Errorf("row titles = %q", got)
	}
}

func TestPassedModel(t *testing.T) {
	for _, tc := range []struct{ harness, model, name, row string }{
		{"claude", "sonnet", "sonnet", "sonnet low"},
		{"claude", "claude-sonnet-5-6", "sonnet-5.6", "sonnet-5.6 low"},
		{"claude", "claude-haiku-5-5-20261001", "haiku-5.5", "haiku-5.5 low"},
		{"claude", "sonnet-5.6", "sonnet-5.6", "sonnet-5.6 low"},
		{"claude", "my_model", "my_model", "my_model low"},
		{"agy", "gemini-4-neon-low", "gemini-4-neon", "gemini-4-neon-low"},
		{"agy", "claude-sonnet-5-6", "claude-sonnet-5-6", "claude-sonnet-5-6 low"},
	} {
		if o := passedModel(tc.harness, tc.model, "low"); o.name() != tc.name || o.row() != tc.row {
			t.Errorf("%s %s = %q shown %q, want %q shown %q", tc.harness, tc.model, o.name(), o.row(), tc.name, tc.row)
		}
	}
}

func TestReportedVersion(t *testing.T) {
	for _, tc := range []struct{ name, harness, reported, want string }{
		{"exact id", "claude", "claude-sonnet-5-6", "5.6"},
		{"a helper of another family", "claude", "claude-haiku-5-5, claude-sonnet-5-6", "5.6"},
		{"two versions", "claude", "claude-sonnet-5-5, claude-sonnet-5-6", ""},
		{"not recorded", "claude", "", ""},
		{"agy repeats the name", "agy", "sonnet-5.6", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := reportedVersion(tc.harness, "sonnet", tc.reported); got != tc.want {
				t.Errorf("version = %q, want %q", got, tc.want)
			}
		})
	}
}

func detailOf(trials ...store.Trial) store.RunDetail { return store.RunDetail{Trials: trials} }

func TestFacts_KeepUnknownApartFromZero(t *testing.T) {
	cut := store.Trial{InfraError: true, Trace: trace.Trace{Totals: trace.Totals{Turns: new(int64(1)), ToolCalls: new(int64(0)), ToolMS: new(int64(2000))}}}
	known := store.Trial{InputTokens: 2000, OutputTokens: 10, WallMS: 4000}
	known.JudgeCostUSD = 0.02
	unknown := known
	unknown.JudgeCostUnknown = true
	paidJudge := store.Trial{InfraError: true}
	paidJudge.JudgeCostUSD = 0.04
	partly := known
	partly.CachedTokens = new(int64(1500))
	agy := detailOf(reporting(known, "neon"), reporting(known, "neon"), reporting(known, "helium"))
	agy.Summary.Harness = "agy"
	input := func(t store.Trial) int64 { return t.InputTokens }
	cached := func(t trace.Totals) *int64 { return t.CachedTokens }
	detail := detailOf
	for _, tc := range []struct {
		name string
		got  fact
		want fact
	}{
		{"a cut trial's time", timeFact(detail(cut)), fact{Value: "0 s", Note: "model not recorded, tools 2 s"}},
		{"a cut trial's judge", judgeFact(detail(cut)), fact{Note: "not judged"}},
		{"the judge of the graded trials", judgeFact(detail(cut, known)), fact{Value: "$0.020"}},
		{"a failed judge", judgeFact(detail(unknown)), fact{Note: "not recorded"}},
		{"a grading that failed but cost", judgeFact(detail(paidJudge)), fact{Value: "$0.040"}},
		{"a price", priceFact(detail(known)), fact{Value: "$0.000"}},
		{"tokens with a part", tokensFact([]store.Trial{partly}, input, cached, "cached"), fact{Value: "2.0k", Note: "1.5k cached"}},
		{"tokens with a part of some", tokensFact([]store.Trial{partly, known}, input, cached, "cached"), fact{Value: "2.0k", Note: "cached not recorded"}},
		{"agy repeats the name", modelFact(agy), fact{Note: "neon, helium, name as passed"}},
		{"an exact id once", modelFact(detail(reporting(known, "id"), reporting(known, "id"))), fact{Value: "id"}},
		{"no tool calls", callsFact(detail(cut)), fact{Value: "0"}},
		{"tokens of a cut trial", tokensFact([]store.Trial{cut, known}, func(t store.Trial) int64 { return t.InputTokens },
			func(t trace.Totals) *int64 { return t.CachedTokens }, "cached"), fact{Note: "not recorded"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("fact = %+v, want %+v", tc.got, tc.want)
			}
		})
	}
}

func TestCaseTrial_ShowsTheOutputOnlyWhenNothingElseTellsIt(t *testing.T) {
	for _, tc := range []struct{ name, role, output, details, outcome, message string }{
		{"a verdict", "visual", `{"verdict":"match"}`, `{"verdict":"match"}`, "Said match, expected mismatch", ""},
		{"no verdict", "visual", "looks fine", "", "Graded", "looks fine"},
		{"readable findings", "review", `{"defects":[]}`, "", "Graded", ""},
		{"unreadable findings", "review", "looks fine", "", "Graded", "looks fine"},
		{"a final message", "impl", "done\n", "", "Graded", "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newCaseTrial(tc.role, store.Trial{Output: tc.output, DetailsJSON: tc.details, Summary: "graded"}, "mismatch")
			if v.Outcome[0].Text != tc.outcome || v.Message != tc.message {
				t.Errorf("outcome %q, message %q, want %q and %q", v.Outcome[0].Text, v.Message, tc.outcome, tc.message)
			}
		})
	}
}

func TestPatch_ColoursAndCounts(t *testing.T) {
	const patch = "diff --git a/x b/x\n--- a/x\n+++ b/x\n-old\n+<new>\n+more\n"
	if got, want := statDiff(patch), (diffStat{Files: 1, Added: 2, Removed: 1}); got != want {
		t.Errorf("stat = %+v, want %+v", got, want)
	}
	if got := string(patchHTML(patch)); !strings.Contains(got, `<span class="a">+&lt;new&gt;</span>`) || strings.Contains(got, `<span class="a">+++`) {
		t.Errorf("patch = %s", got)
	}
}

// casePageOf builds the page of the case "a" of a role over launches, narrowed to a model unless it is "".
func casePageOf(t *testing.T, role, model string, launches ...store.Launch) casePage {
	t.Helper()
	for _, l := range launches {
		for i := range l.Runs {
			l.Runs[i].Role, l.Runs[i].PromptName = role, "prompts/"+role+".md"
		}
	}
	options := optionsOf(launches)
	var picked *modelOption
	if model != "" {
		i := slices.IndexFunc(options, func(o modelOption) bool { return o.name() == model })
		if i < 0 {
			t.Fatalf("%s is not offered", model)
		}
		picked = &options[i]
	}
	c := cases.Case{ID: "a", Role: role, Kind: "generic"}
	return newCasePage(c, []cases.Case{c}, options, picked, launches)
}

func reporting(t store.Trial, model string) store.Trial {
	t.ReportedModel = model
	return t
}

func TestCaseCharts_AverageEachRunsTrialsPerSide(t *testing.T) {
	dear, cheap := spending(trial("a", 100), 3, 30), spending(trial("a", 0), 1, 10)
	page := casePageOf(t, "visual", "", both(
		visualRun("1", "sonnet", 0, "", dear, cheap), visualRun("1f", "sonnet", 0, "visual-verify", spending(trial("a", 100), 5, 50))))
	for side, want := range [sides][metrics]string{
		{passing: "50% sonnet low", pricing: "$2.00", timing: "20 s"}, {passing: "100% sonnet low", pricing: "$5.00", timing: "50 s"},
	} {
		for m, p := range page.Charts[side].Panels {
			if got := ends(p); !slices.Equal(got, []string{want[m]}) {
				t.Errorf("%s, %s ends in %q, want %q", _sideNames[side], p.Name, got, want[m])
			}
		}
	}
	if got := tips(page.Charts[noFlow].Panels[pricing]); !slices.Equal(got, []string{"1 Dec 09:00, sonnet low | $2.00 per trial"}) {
		t.Errorf("price tooltip = %q", got)
	}
	if page.Head.Share != "67%" || page.Head.Flow != "100%" || page.Head.NoFlow != "50%" {
		t.Errorf("head = %+v, want 67%% in all, 100%% with flow and 50%% without", *page.Head)
	}
}

func TestCaseCharts_DrawThePickedModelWithItsVersions(t *testing.T) {
	launches := []store.Launch{
		visualRun("1", "sonnet", 0, "", reporting(trial("a", 100), "claude-sonnet-5-5")),
		visualRun("2", "haiku", 1, "", reporting(trial("a", 100), "claude-haiku-5-5")),
		visualRun("3", "claude-sonnet-5-6", 2, "", trial("a", 0)), // reported nothing
	}
	for model, want := range map[string][]string{
		"":           {"100% haiku low", "50% sonnet low"},
		"sonnet":     {"100% sonnet-5.5 low", "50% sonnet low", "0% sonnet-5.6 low"},
		"sonnet-5.6": {"0% sonnet-5.6 low"},
	} {
		page := casePageOf(t, "visual", model, launches...)
		if got := ends(page.Charts[noFlow].Panels[passing]); !slices.Equal(got, want) {
			t.Errorf("%q draws %q, want %q", model, got, want)
		}
		if model == "sonnet-5.6" && (len(page.Rows) != 1 || page.Rows[0].Model != "sonnet-5.6 low") {
			t.Errorf("a pinned run that reported no model is not under its version: %+v", page.Rows)
		}
	}
	svg := string(casePageOf(t, "visual", "sonnet-5.6", launches...).Charts[noFlow].Panels[passing].SVG)
	if !strings.Contains(svg, `r="4" fill="var(--bg)" stroke="var(--m0)"`) {
		t.Errorf("an exact version's mark is not hollow: %s", svg)
	}
}

func TestCaseRows_CompareOneSideOverScoredRuns(t *testing.T) {
	timeout := store.Trial{CaseID: "a", InfraError: true, Error: "timed out"}
	page := casePageOf(t, "visual", "",
		both(visualRun("1", "sonnet", 0, "", trial("a", 0)), visualRun("1f", "sonnet", 0, "visual-verify", trial("a", 100))),
		both(visualRun("2", "sonnet", 1, "", timeout), visualRun("2f", "sonnet", 1, "visual-verify", trial("a", 100))),
		both(visualRun("3", "claude-sonnet-5-6", 2, "", trial("a", 0)), visualRun("3f", "claude-sonnet-5-6", 2, "visual-verify", trial("a", 0))),
	)
	var got []string
	for _, r := range slices.Backward(page.Rows) {
		got = append(got, r.Results[noFlow].Status+" "+r.Results[withFlow].Status)
	}
	if want := []string{"firstfail first", "unscored same", "fail worse"}; !slices.Equal(got, want) {
		t.Errorf("statuses = %q, want %q", got, want)
	}
}

func TestCasePage_SaysWhosePriceItShows(t *testing.T) {
	judged := trial("a", 0)
	judged.JudgeCostUSD = 0.5
	for _, tc := range []struct {
		name, role string
		trial      store.Trial
		note       string
	}{
		{"judged", "review", judged, "Price leaves out the judge."},
		{"no judge", "visual", trial("a", 0), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := casePageOf(t, tc.role, "", visualRun("1", "sonnet", 0, "", tc.trial))
			if row := page.Rows[0].Results[noFlow]; page.Judge != tc.note || row.Judge != "" || row.Explainable {
				t.Errorf("note %q, row %+v, want %q and neither the judge's price nor the explanation", page.Judge, row, tc.note)
			}
			want := []string{"1 Dec 09:00, sonnet low | $1.00 per trial"}
			if got := tips(page.Charts[noFlow].Panels[pricing]); !slices.Equal(got, want) {
				t.Errorf("tooltip = %q, want %q", got, want)
			}
		})
	}
}

func TestCasePage_NeverRunIsNotBlamedOnTheModel(t *testing.T) {
	c := cases.Case{ID: "a", Role: "visual", Kind: "generic"}
	picked := passedModel("claude", "sonnet", "low")
	if page := newCasePage(c, []cases.Case{c}, []modelOption{picked}, &picked, nil); page.NotRun != "" {
		t.Errorf("a case never run is not run with %q", page.NotRun)
	}
}

func TestModelOptions_PlaceAndVersions(t *testing.T) {
	var got []string
	for _, o := range modelOptions([]store.ReportedModel{
		{Harness: "claude", Model: "sonnet", Effort: "low", Reported: "claude-sonnet-5-6"},
		{Harness: "claude", Model: "claude-sonnet-5-6", Effort: "low", Reported: "claude-sonnet-5-6, claude-sonnet-5-6"},
		{Harness: "claude", Model: "claude-sonnet-5-5", Effort: "low"},
		{Harness: "agy", Model: "gemini-4-neon-low", Effort: "low", Reported: "gemini-4-neon-low"},
	}) {
		got = append(got, fmt.Sprintf("%d %s", o.place, o.label()))
	}
	if want := []string{"0 sonnet · low", "0 sonnet-5.6 · low", "0 sonnet-5.5 · low", "1 gemini-4-neon · low"}; !slices.Equal(got, want) {
		t.Errorf("options = %q, want %q", got, want)
	}
	if v := reportedVersion("claude", "sonnet", "claude-sonnet-5-6, claude-sonnet-5-6"); v != "5.6" {
		t.Errorf("a version reported twice = %q, want 5.6", v)
	}
	for model, want := range map[string]string{"gemini-4-neon-low": "neon-low", "claude-x low": "x low"} {
		if got := lineName(model); got != want {
			t.Errorf("lineName(%q) = %q, want %q", model, got, want)
		}
	}
}

func TestCaseRun_AveragesSeveralTrials(t *testing.T) {
	first, second := trial("a", 100), trial("a", 0)
	first.TrialNum, second.TrialNum = 1, 2
	first.Trace, second.Trace = fullTrace(), fullTrace()
	second.Calls, second.ToolCalls = second.Calls[:1], new(int64(1))
	second.CostUSD, second.WallMS = 2, 20_000
	d := &store.RunDetail{Summary: store.RunSummary{Run: store.Run{ID: "r"}}, Trials: []store.Trial{first, second}}
	var b strings.Builder
	if err := caseRunTmpl.Execute(&b, newCaseRunView(cases.Case{ID: "a", Role: "impl"}, [sides]*store.RunDetail{noFlow: d}, "")); err != nil {
		t.Fatal(err)
	}
	got := text(b.String())
	for _, want := range []string{
		"Average of 2 trials Time 15 s", "Price $1.500 –", "Tool calls 1.5 Read 1, Bash 0.5",
		"Trial 1 passed 10 s · $1.00 Why a", "Trial 2 failed 20 s · $2.00 Why a",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the expanded run misses %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Judge price") {
		t.Error("a case without a judge shows a judge price")
	}
	if n := strings.Count(b.String(), `<details class="fold" open><summary><span class="n">Trial `); n != 1 {
		t.Errorf("%d trials are open, want only the failed one", n)
	}
}

func TestCaseTrial_Outcome(t *testing.T) {
	out := newCaseTrial("impl", store.Trial{InfraError: true, Error: "timed out", Output: "partial"}, "")
	if len(out.Outcome) != 0 || out.Message != "" {
		t.Errorf("an unscored trial has outcome %+v and message %q", out.Outcome, out.Message)
	}
	failed := newCaseTrial("impl", store.Trial{Error: "no diff"}, "")
	if want := []outcomePart{{Text: "No diff", Bad: true}}; !slices.Equal(failed.Outcome, want) {
		t.Errorf("a failure without a summary = %+v, want %+v", failed.Outcome, want)
	}
	if passed := newCaseTrial("impl", trial("a", 100), ""); passed.Outcome[0].Bad {
		t.Error("a pass is marked bad")
	}
	// A finding that cannot be read must not cut the list short.
	const report = `{"defects":[{"file":"a.go","line":"12-14","severity":"critical","summary":"S1"},{"file":"b.go","line":3,"severity":"minor","summary":"S2"}]}`
	if v := newCaseTrial("review", store.Trial{Output: report}, ""); v.Reviewed || len(v.Findings) != 0 || v.Message != report {
		t.Errorf("an unreadable report gives findings %+v and message %q, want it raw", v.Findings, v.Message)
	}
}

func TestCallAbout(t *testing.T) {
	long := strings.Repeat("x", 300)
	for input, want := range map[string]string{
		`{"command":"go test","file_path":"a.go"}`: "a.go",
		`{"depth":2}`:                `{"depth":2}`,
		`{"command":"` + long + `"}`: strings.Repeat("x", 199) + "…",
		long:                         strings.Repeat("x", 199) + "…",
	} {
		if got := callAbout(input); got != want {
			t.Errorf("callAbout(%.40q) = %q, want %q", input, got, want)
		}
	}
}

func TestCasesPage_ShowsTheFirstCaseAndReachesEveryCase(t *testing.T) {
	root := t.TempDir()
	writeCase(t, root, "impl", "lru", map[string]string{"task.md": "Write the cache", "fixture/go.mod": "module x"})
	writeCase(t, root, "review", "leak", map[string]string{"diff.patch": "+x\n", "labels.json": `{"defects":[]}`})
	prod := filepath.Join(root, "prod", "visual", "p1")
	if err := os.MkdirAll(prod, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"case.json":  `{"id":"p1","role":"visual","title":"P","source":{"repo":"gymie"}}`,
		"mockup.png": "png", "capture.png": "png", "labels.json": `{"verdict":"match"}`,
	} {
		if err := os.WriteFile(filepath.Join(prod, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := NewHandler(st, root)

	for _, path := range []string{"/cases", "/cases/prod/visual/p1"} {
		page := get(t, h, path)
		for _, want := range []string{
			`<optgroup label="review"><option value="/cases/generic/review/leak"`,
			`<optgroup label="impl"><option value="/cases/generic/impl/lru"`,
			`<optgroup label="prod visual"><option value="/cases/prod/visual/p1"`,
			`aria-label="Model and effort"`,
		} {
			if !strings.Contains(page, want) {
				t.Errorf("%s misses %q", path, want)
			}
		}
	}
	if want := `<option value="/cases/generic/review/leak" selected>`; !strings.Contains(get(t, h, "/cases"), want) {
		t.Errorf("/cases does not open on the first case: misses %q", want)
	}
}

func TestCasesPage_RespectsThePickedModel(t *testing.T) {
	h := caseServer(t)
	if got, want := rowIDs(get(t, h, "/cases?model=sonnet&effort=high")), "high"; got != want {
		t.Errorf("rows = %q, want %q", got, want)
	}
	for _, path := range []string{"/cases?model=nope&effort=low", "/cases/"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s answered %d, want 404", path, rec.Code)
		}
	}
}

func TestPages_LinkToCases(t *testing.T) {
	h := caseServer(t)
	for _, path := range []string{"/", "/prod", "/cases", "/cases/generic/impl/lru"} {
		if page := get(t, h, path); !strings.Contains(page, `<a href="/cases" class="small">Cases</a>`) {
			t.Errorf("%s has no link to the cases page", path)
		}
	}
}
