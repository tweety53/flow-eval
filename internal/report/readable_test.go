package report

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/store"
)

func TestPages_ShareOneHeaderAndSayWhatTheyAnswer(t *testing.T) {
	h := caseServer(t)
	nav := regexp.MustCompile(`(?s)<header>.*?</header>`)
	// The links differ only in the page they mark and the kind of cases they keep to.
	kept := strings.NewReplacer(` aria-current="page"`, "", "?kind=generic", "", "?kind=prod", "", `"/prod"`, `"/history"`, `"/prod/summary"`, `"/"`)
	plain := func(page string) string { return kept.Replace(nav.FindString(page)) }
	want := plain(get(t, h, "/"))
	for path, title := range map[string]string{
		"/":                          "Which model to use for each role, on generic cases",
		"/prod/summary":              "No prod cases yet",
		"/history":                   "80% of generic cases pass",
		"/prod":                      "No prod cases yet",
		"/cases/generic/review/leak": "Title of leak",
		"/runs/old":                  "sonnet low passed 1 of 1 case",
		"/diff":                      "Runs A and B did about the same",
		"/diff?base=alias&cand=pin":  "Run B did worse on 1 of 1 case",
		"/diff?base=pin&cand=alias":  "Run B did better on 1 of 1 case",
		"/diff?cand=pin":             "Compare two runs",
	} {
		t.Run(path, func(t *testing.T) {
			page := get(t, h, path)
			if got := plain(page); got != want {
				t.Errorf("header = %s, want the summary's %s", got, want)
			}
			if !strings.Contains(page, `name="viewport"`) {
				t.Error("a phone would shrink the page")
			}
			titles := regexp.MustCompile(`(?s)<h1>(.*?)</h1>`).FindAllStringSubmatch(page, -1)
			if len(titles) != 1 || text(titles[0][1]) != title {
				t.Errorf("titles = %q, want only %q", titles, title)
			}
		})
	}
}

func TestCharts_AppearOnlyWithATrendToShow(t *testing.T) {
	sonnet := visualRun("1", "sonnet", 0, "", trial("a", 100))
	for _, tc := range []struct {
		name, suite string
		second      store.Launch
		want        bool
	}{
		{"a model run on two days", "visual", visualRun("2", "sonnet", 1, "", trial("a", 0)), true},
		{"a model run twice on one day", "visual", visualRun("2", "sonnet", 0, "", trial("a", 0)), false},
		{"two models, each run on one day", "visual", visualRun("2", "haiku", 1, "", trial("a", 0)), false},
		{"the total over two days", "", visualRun("2", "haiku", 1, "", trial("a", 0)), true},
		{"the total over one day", "", visualRun("2", "haiku", 0, "", trial("a", 0)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			if err := historyTmpl.Execute(&b, pageOf(tc.suite, sonnet, tc.second)); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(b.String(), "<svg"); got != tc.want {
				t.Errorf("shows a chart = %t, want %t", got, tc.want)
			}
			if got := strings.Contains(b.String(), "different days"); got == tc.want {
				t.Errorf("says when charts appear = %t, want %t", got, !tc.want)
			}
		})
	}
}

func TestLatest_ShowsWhatTheChartsWould(t *testing.T) {
	var b strings.Builder
	page := pageOf("visual", both(
		visualRun("1", "sonnet", 0, "", spending(trial("a", 100), 0.012, 10)),
		visualRun("1f", "sonnet", 0, "visual-verify", spending(trial("a", 0), 0.02, 20))),
		visualRun("2", "haiku", 0, "", spending(trial("a", 100), 0.003, 5)))
	if err := historyTmpl.Execute(&b, page); err != nil {
		t.Fatal(err)
	}
	want := "sonnet low 100% passing 10 s · $0.012 per case 0% passing 20 s · $0.020 per case haiku low 100% passing 5 s · $0.003 per case not run"
	if got := text(b.String()); !strings.Contains(got, want) {
		t.Errorf("page misses %q:\n%s", want, got)
	}
}

func TestReason_NamesWhatCostTheScore(t *testing.T) {
	long := strings.Repeat("word ", 40)
	review := func(details string) store.Trial { return store.Trial{Summary: long, DetailsJSON: details} }
	clipped := strings.TrimSpace(strings.Repeat("word ", 20)) + "…"
	for _, tc := range []struct {
		name, role string
		trial      store.Trial
		want       string
	}{
		{"missed and invented", "review", review(`{"matched":["D1"],"missed":["D2"],"false_positives":["x","y"]}`), "missed 1 of 2 defects, 2 false positives"},
		{"only invented", "review", review(`{"matched":["D1"],"false_positives":["x"]}`), "1 false positive"},
		{"the verdict names no fault", "review", review(`{"matched":["D1"]}`), clipped},
		{"no verdict", "impl", store.Trial{Summary: long}, clipped},
		{"short enough", "impl", store.Trial{Summary: "go vet\n failed"}, "go vet failed"},
		{"no summary", "impl", store.Trial{Error: "timed out"}, "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := reason(tc.role, tc.trial); got != tc.want {
				t.Errorf("reason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHistory_FoldsTheJudgesWordsUnderTheReason(t *testing.T) {
	want := "<summary>missed 1 of 1 defect, 1 false positive</summary><p>judge says</p>"
	if page := get(t, caseServer(t), "/history"); !strings.Contains(page, want) {
		t.Errorf("page misses %q", want)
	}
}

func TestSummary_LabelsEachMarkForAPhone(t *testing.T) {
	page := get(t, summaryOf(t, []string{"a"}, result{"haiku", "a", false, 100, 0.01, 10}, result{"haiku", "a", true, 67, 0.01, 10}), "/")
	for _, want := range []string{`data-label="haiku no flow"`, `data-label="haiku flow"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %s", want)
		}
	}
}

func TestComparePage_CountsOnlyCasesScoredInBothRuns(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	infra := spending(trial("lost", 0), 7, 700)
	infra.InfraError = true
	for i, r := range []struct {
		id, flowRole string
		trials       []store.Trial
	}{
		{"a", "", []store.Trial{spending(trial("shared", 100), 0.5, 10), spending(trial("lost", 100), 7, 700), spending(trial("only a", 0), 7, 700)}},
		{"b", "implementer", []store.Trial{spending(trial("shared", 90), 0.75, 11), infra}},
	} {
		createRun(t, st, store.Run{ID: r.id, Role: "impl", FlowRole: r.flowRole, Harness: "claude", Model: "haiku", Effort: "low", K: 1, StartedAt: _day.Add(time.Duration(i) * time.Minute)})
		for _, tr := range r.trials {
			tr.RunID, tr.TrialNum = r.id, 1
			if err := st.RecordTrial(t.Context(), tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	page := text(get(t, NewHandler(st, t.TempDir()), "/diff?base=a&cand=b"))
	for _, want := range []string{
		"Run B did worse on 1 of 2 cases", "Run A haiku low, no flow", "Run B haiku low, flow",
		"Passed 1/1 1/1", "Average score 100.0 90.0 −10.0", "Time per case 10.0s 11.0s +1.0s", "Model price $0.5000 $0.7500 +$0.2500",
		"Only in run A: only a", "lost not scored", "1 worse, 1 not scored in both",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %q:\n%s", want, page)
		}
	}
}

// scores is one run's score of each case, by case id; a missing one had an infra error after 700 s.
type scores map[string]float64

// comparePageOf returns the text of the page comparing a one-trial run of each of a and b, which try the same cases.
func comparePageOf(t *testing.T, a, b scores) (compare, runB string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for id, run := range map[string]scores{"a": a, "b": b} {
		createRun(t, st, store.Run{ID: id, Role: "impl", Harness: "claude", Model: "haiku", Effort: "low", K: 1, StartedAt: _day})
		for caseID := range a {
			tr := spending(trial(caseID, run[caseID]), 0.25, 10)
			if _, scored := run[caseID]; !scored {
				tr = spending(store.Trial{CaseID: caseID, InfraError: true, Error: "timed out"}, 0.25, 700)
			}
			tr.RunID, tr.TrialNum, tr.InputTokens = id, 1, int64(1000+10*run[caseID])
			if err := st.RecordTrial(t.Context(), tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	h := NewHandler(st, t.TempDir())
	return text(get(t, h, "/diff?base=a&cand=b")), text(get(t, h, "/runs/b"))
}

func TestComparePage_TitleWeighsBetterAgainstWorse(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b scores
		want string
	}{
		{"better overall with one worse", scores{"1": 100, "2": 0, "3": 0}, scores{"1": 90, "2": 100, "3": 100},
			"Mixed: run B did better on 2 and worse on 1 of 3 cases B is haiku low, no flow; A is haiku low, no flow. Cases: 1 worse, 2 better. On average B scores 63.3 points higher."},
		{"worse overall with one better", scores{"1": 100, "2": 80}, scores{"1": 0, "2": 90}, "Mixed: run B did better on 1 and worse on 1 of 2 cases"},
		{"a mix that evens out", scores{"1": 100, "2": 90}, scores{"1": 90, "2": 100}, "On average both score about the same."},
		{"one much better among many the same", scores{"1": 70, "2": 100, "3": 100, "4": 100, "5": 100, "6": 100},
			scores{"1": 80, "2": 100, "3": 100, "4": 100, "5": 100, "6": 100}, "Run B did better on 1 of 6 cases"},
		{"only worse", scores{"1": 100, "2": 100}, scores{"1": 0, "2": 100}, "Run B did worse on 1 of 2 cases"},
		{"nothing changed", scores{"1": 100}, scores{"1": 99}, "Runs A and B did about the same"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if page, _ := comparePageOf(t, tc.a, tc.b); !strings.Contains(page, tc.want) {
				t.Errorf("page misses %q:\n%s", tc.want, page)
			}
		})
	}
}

func TestPages_ShowTheTimeOfAnUnscoredTrial(t *testing.T) {
	compare, run := comparePageOf(t, scores{"ok": 100, "slow": 100}, scores{"ok": 100})
	if want := "not scored 700.0s · $0.2500"; !strings.Contains(compare, want) {
		t.Errorf("compare page misses %q:\n%s", want, compare)
	}
	if want := "– 700.0s · $0.2500"; !strings.Contains(run, want) {
		t.Errorf("run page misses %q:\n%s", want, run)
	}
	_, run = comparePageOf(t, scores{"slow": 100}, scores{})
	if want := "Average score – Time per trial 700.0s"; !strings.Contains(run, want) {
		t.Errorf("page of a run with nothing scored misses %q:\n%s", want, run)
	}
}

func TestRunPage_TitleCountsUnscoredCases(t *testing.T) {
	_, run := comparePageOf(t, scores{"1": 100, "2": 100, "3": 100}, scores{"1": 100, "2": 0})
	if want := "haiku low passed 1 of 3 cases, 1 not scored"; !strings.Contains(run, want) {
		t.Errorf("page misses %q:\n%s", want, run)
	}
}

func TestHistory_SaysWhenItsOwnChartsAppear(t *testing.T) {
	for suite, want := range map[string]string{
		"":       "The chart appears once there are scored runs on two different days.",
		"visual": "Charts appear once a model has scored runs on two different days.",
	} {
		var b strings.Builder
		if err := historyTmpl.Execute(&b, pageOf(suite, visualRun("1", "m", 0, "", trial("a", 100)))); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), want) {
			t.Errorf("suite %q misses %q", suite, want)
		}
	}
}

func TestComparePage_KeepsEveryNumberWithinReach(t *testing.T) {
	page, _ := comparePageOf(t, scores{"1": 100}, scores{"1": 80})
	for _, want := range []string{
		"haiku low, no flow · 1/1 passed · 1 Dec 09:00 · score 80.0 · $0.2500 · 10.0s", // in a picker
		"Score 100.0 80.0 −20.0 Time 10.0s 10.0s Model price $0.2500 $0.2500 Tokens 2.0k 1.8k -200",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %q:\n%s", want, page)
		}
	}
}
