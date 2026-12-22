package report

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/store"
)

// result is one model's trial of a review case on one side.
type result struct {
	model, caseID string
	flow          bool
	score, usd    float64
	sec           int64
}

// summaryOf serves a summary of the review cases, with each result a launch of its own, in order.
func summaryOf(t *testing.T, caseIDs []string, results ...result) http.Handler {
	t.Helper()
	root := t.TempDir()
	for _, id := range caseIDs {
		writeCase(t, root, "review", id, map[string]string{"diff.patch": "+x\n", "labels.json": `{"defects":[]}`})
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for i, r := range results {
		run := store.Run{ID: fmt.Sprintf("r%d", i), Harness: "claude", Model: r.model, Effort: "low", Role: "review", K: 1,
			StartedAt: _day.Add(time.Duration(i) * time.Minute)}
		if r.flow {
			run.FlowRole = "review-primary"
		}
		createRun(t, st, run)
		tr := trial(r.caseID, r.score)
		tr.RunID, tr.TrialNum, tr.CostUSD, tr.WallMS = run.ID, 1, r.usd, r.sec*1000
		if err := st.RecordTrial(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	return NewHandler(st, root)
}

func TestSummary_Verdict(t *testing.T) {
	const signal = "One run per case: an early signal, not proof."
	for _, tc := range []struct {
		name    string
		cases   []string
		results []result
		want    []string
		unwant  []string
	}{
		{"an empty database", []string{"a"}, nil, []string{"No results yet"}, []string{"Use ", "NaN"}},
		{"quality ties", []string{"a"}, []result{
			{"sonnet", "a", false, 100, 0.1, 10}, {"sonnet", "a", true, 100, 0.1, 10},
			{"haiku", "a", false, 100, 0.01, 10}, {"haiku", "a", true, 100, 0.01, 20},
			{"opus", "a", false, 100, 0.2, 10}, {"opus", "a", true, 100, 0.2, 10},
		}, []string{"Use haiku: same result, 10–20× cheaper", "Every setup passes the only case, so quality cannot separate them.", signal,
			"haiku with flow is the slowest.", "20 s +100%", "Every result is perfect."}, nil},
		{"the cheapest of the best, not of all", []string{"a", "b"}, []result{
			{"haiku", "a", true, 100, 0.01, 10}, {"haiku", "b", true, 0, 0.01, 10},
			{"sonnet", "a", true, 100, 0.1, 10}, {"sonnet", "b", true, 100, 0.1, 10},
			{"opus", "a", true, 100, 0.15, 10}, {"opus", "b", true, 100, 0.15, 10},
		}, []string{"Use sonnet: same result as opus, 33% cheaper", "haiku passes 1 of 2.", signal}, []string{"cannot separate"}},
		{"one model passes more", []string{"a", "b"}, []result{
			{"haiku", "a", true, 100, 0.01, 10}, {"haiku", "b", true, 0, 0.01, 10},
			{"sonnet", "a", true, 100, 0.1, 10}, {"sonnet", "b", true, 100, 0.1, 10},
		}, []string{"Use sonnet: passes 2 of 2, the next best 1", "It costs $0.100 per case, haiku $0.010."}, []string{"cannot separate"}},
		{"a tie on different cases is not the same result", []string{"a", "b"}, []result{
			{"haiku", "a", true, 100, 0.01, 10}, {"haiku", "b", true, 0, 0.01, 10},
			{"sonnet", "a", true, 0, 0.1, 10}, {"sonnet", "b", true, 100, 0.1, 10},
		}, []string{"Use haiku: passes as many, 10× cheaper", "Every model passes 1 of 2 with flow, so quality cannot separate them."}, []string{"same result"}},
		{"a partly run model is not compared", []string{"a", "b"}, []result{
			{"haiku", "a", true, 100, 0.01, 10},
			{"sonnet", "a", true, 100, 0.1, 10}, {"sonnet", "b", true, 100, 0.1, 10},
			{"opus", "a", true, 100, 0.2, 10}, {"opus", "b", true, 100, 0.2, 10},
		}, []string{"Use sonnet: same result, 2× cheaper", "haiku has a flow result for only 1 of 2 cases, so it is not compared."}, []string{"Every setup", "Use haiku"}},
		{"only one model has run every case", []string{"a", "b"}, []result{
			{"haiku", "a", true, 100, 0.01, 10},
			{"sonnet", "a", true, 100, 0.1, 10}, {"sonnet", "b", true, 100, 0.1, 10},
		}, []string{"No verdict yet: only sonnet has run every case with flow"}, []string{"Use "}},
		{"only one model", []string{"a"}, []result{{"haiku", "a", true, 100, 0.01, 10}},
			[]string{"No verdict yet: only haiku has run with flow", "It passes 1 of 1.", "not run yet"}, []string{"Use "}},
		{"no flow result", []string{"a"}, []result{{"haiku", "a", false, 100, 0.01, 10}},
			[]string{"No verdict yet: nothing has run with flow"}, []string{"Use ", "NaN"}},
		{"nothing passes", []string{"a"}, []result{{"haiku", "a", true, 0, 0.01, 10}, {"sonnet", "a", true, 0, 0.1, 10}},
			[]string{"No model passes a case with flow"}, []string{"Use "}},
		{"a case nobody has run", []string{"a", "b"}, []result{{"haiku", "a", true, 100, 0.01, 10}, {"sonnet", "a", true, 100, 0.01, 10}},
			[]string{"same result, same price", "1 case has no flow result yet."}, []string{"passes all 2"}},
		{"the no-flow side failed a case flow did not run", []string{"a", "b"}, []result{
			{"haiku", "a", false, 100, 0.01, 10}, {"haiku", "b", false, 0, 0.01, 10}, {"haiku", "a", true, 100, 0.01, 10},
			{"sonnet", "a", false, 100, 0.1, 10}, {"sonnet", "b", false, 0, 0.1, 10}, {"sonnet", "a", true, 100, 0.1, 10},
		}, []string{"Every model passes 1 of 1 with flow, so quality cannot separate them.", "1 case has no flow result yet."}, []string{"Every setup", "the only case"}},
		{"perfect, but not over every case of the role", []string{"a", "b", "c"}, []result{
			{"haiku", "a", false, 100, 0.01, 10}, {"haiku", "b", false, 100, 0.01, 10}, {"haiku", "a", true, 100, 0.01, 10}, {"haiku", "b", true, 100, 0.01, 10},
			{"sonnet", "a", false, 100, 0.1, 10}, {"sonnet", "b", false, 100, 0.1, 10}, {"sonnet", "a", true, 100, 0.1, 10}, {"sonnet", "b", true, 100, 0.1, 10},
		}, []string{"Every model passes 2 of 2 with flow", "1 case has no flow result yet."}, []string{"all 2 cases"}},
		{"nobody has run every case of the role", []string{"a", "b", "c"}, []result{
			{"haiku", "a", true, 100, 0.01, 10}, {"haiku", "b", true, 100, 0.01, 10}, {"opus", "a", true, 100, 0.1, 10},
		}, []string{"No verdict yet: only haiku has run as many as 2 of 3 cases with flow", "opus has a flow result for only 1 of the 2 cases run with flow",
			"1 case has no flow result yet."}, []string{"every case"}},
		{"a price that was not recorded", []string{"a"}, []result{{"haiku", "a", true, 100, 0, 10}, {"sonnet", "a", true, 100, 0.01, 10}, {"opus", "a", true, 100, 0.02, 10}},
			[]string{"No verdict yet: 3 models pass as many, but not every price is recorded", "The price of haiku is not fully recorded."}, []string{"$0.000", "Use "}},
		{"a price recorded for some cases", []string{"a", "b"}, []result{
			{"haiku", "a", true, 100, 0.05, 10}, {"haiku", "b", true, 100, 0.05, 10}, {"opus", "a", true, 100, 0.08, 10}, {"opus", "b", true, 100, 0, 10},
		}, []string{"No verdict yet: 2 models pass as many", "The price of opus is not fully recorded.", "not recorded for 1 case"}, []string{"Use ", "$0.040"}},
		{"no prices at all", []string{"a"}, []result{{"haiku", "a", true, 100, 0, 10}, {"opus", "a", true, 100, 0, 10}},
			[]string{"No verdict yet: 2 models pass as many", "The prices of haiku and opus are not fully recorded."}, []string{"Use "}},
		{"the best one has no price", []string{"a"}, []result{{"haiku", "a", true, 0, 0.01, 10}, {"opus", "a", true, 100, 0, 10}},
			[]string{"Use opus: passes 1 of 1, the next best 0", "The price of opus is not fully recorded."}, []string{"It costs"}},
		{"slowest only among the compared", []string{"a", "b"}, []result{
			{"haiku", "a", true, 100, 0.01, 50}, {"haiku", "b", true, 100, 0.01, 50}, {"sonnet", "a", true, 100, 0.1, 10}, {"sonnet", "b", true, 100, 0.1, 10},
			{"opus", "a", true, 100, 0.2, 300},
		}, []string{"haiku is the slowest of the compared models with flow."}, []string{"haiku with flow is the slowest"}},
		{"slower without flow than any with it", []string{"a"}, []result{
			{"haiku", "a", true, 100, 0.01, 50}, {"sonnet", "a", false, 100, 0.1, 300}, {"sonnet", "a", true, 100, 0.1, 10},
		}, []string{"haiku is the slowest of the compared models with flow."}, []string{"haiku with flow is the slowest"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := text(get(t, summaryOf(t, tc.cases, tc.results...), "/"))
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

func TestSummary_ComparesFlowOverSharedCasesOnly(t *testing.T) {
	page := get(t, summaryOf(t, []string{"a", "b"},
		result{"haiku", "a", false, 0, 0.01, 10}, result{"haiku", "a", true, 100, 0.01, 11},
		result{"haiku", "b", true, 100, 0.09, 99}, // no baseline: must not make flow look slower or costlier
	), "/")
	if got := text(page); !strings.Contains(got, "2/2 +1 better over 1 shared case $0.050 55 s") {
		t.Errorf("flow row compares cases without a baseline:\n%s", got)
	}
}

func TestSummary_ColoursDifferencesFrom20Percent(t *testing.T) {
	for _, tc := range []struct {
		name string
		usd  float64
		sec  int64
		want string
	}{
		{"below", 0.119, 11, "$0.119</b></td><td><b>11 s</b>"},
		{"slower and costlier", 0.12, 12, `$0.120 <span class="worse">+20%</span></b></td><td><b>12 s <span class="worse">+20%</span></b>`},
		{"faster and cheaper", 0.05, 5, `$0.050 <span class="better">−50%</span></b></td><td><b>5 s <span class="better">−50%</span></b>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := html.UnescapeString(get(t, summaryOf(t, []string{"a"}, result{"haiku", "a", false, 100, 0.1, 10}, result{"haiku", "a", true, 100, tc.usd, tc.sec}), "/"))
			if !strings.Contains(page, tc.want) {
				t.Errorf("page misses %q:\n%s", tc.want, page)
			}
		})
	}
}

func TestSummary_ListsOnlyImperfectCases(t *testing.T) {
	page := get(t, summaryOf(t, []string{"good", "low", "bad"},
		result{"haiku", "bad", true, 100, 0.01, 10}, // replaced by the later result
		result{"haiku", "good", true, 100, 0.01, 10}, result{"haiku", "low", true, 67, 0.01, 10}, result{"haiku", "bad", true, 0, 0.01, 10},
	), "/")
	for _, want := range []string{
		"Cases worth opening (2 of 3)", `<a href="/cases/generic/review/low">low</a>`, `<a href="/cases/generic/review/bad">bad</a>`,
		"haiku flow, score 67: why low", "See all 3 review cases",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, ">good</a>") {
		t.Error("a perfect case is listed as worth opening")
	}
}

func TestPages_ReachSummaryAndHistory(t *testing.T) {
	h := caseServer(t)
	for _, path := range []string{"/", "/history", "/prod", "/cases", "/runs/old", "/diff"} {
		page := get(t, h, path)
		for _, want := range []string{`href="/"`, `href="/history"`, `href="/cases"`} {
			if !strings.Contains(page, want) {
				t.Errorf("%s misses %s", path, want)
			}
		}
	}
	// The chart tabs used to be on the front page.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?suite=review", nil))
	if got := rec.Header().Get("Location"); rec.Code != http.StatusFound || got != "/history?suite=review" {
		t.Errorf("/?suite=review answered %d to %q, want a redirect to the history", rec.Code, got)
	}
}
