package report

import (
	"cmp"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
)

var _day = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// visualRun is a stored launch with one visual run of model, days after _day.
func visualRun(id, model string, days int, flowRole string, trials ...store.Trial) store.Launch {
	at := _day.AddDate(0, 0, days)
	return store.Launch{ID: id, Runs: []store.LaunchRun{{
		Run:    store.Run{ID: id, Role: "visual", FlowRole: flowRole, PromptName: "prompts/visual.md", Model: model, Effort: "low", StartedAt: at, FinishedAt: at},
		Trials: trials,
	}}}
}

// createRun stores r as a stock run of a generic case and a launch of its own, unless r says otherwise.
func createRun(t *testing.T, st *store.Store, r store.Run) {
	t.Helper()
	r.CaseKind = cmp.Or(r.CaseKind, "generic")
	r.LaunchID = cmp.Or(r.LaunchID, r.ID)
	r.PromptName = cmp.Or(r.PromptName, "prompts/"+r.Role+".md")
	if err := st.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
}

func trial(id string, score float64) store.Trial {
	return store.Trial{CaseID: id, Passed: score >= 60, Score: score, WallMS: 10_000, CostUSD: 1, Summary: "why " + id}
}

func withPrompt(l store.Launch, name string) store.Launch {
	l.Runs[0].PromptName = name
	return l
}

func visualCases(ids ...string) []cases.Case {
	var out []cases.Case
	for _, id := range ids {
		out = append(out, cases.Case{ID: id, Role: "visual"})
	}
	return out
}

func anyResult(resultKey) bool { return true }

func TestHealth_CountsTheLatestScoredResultPerModelAndSide(t *testing.T) {
	all := visualCases("a", "b")
	timeout := store.Trial{CaseID: "a", InfraError: true, Error: "timeout"}
	for _, tc := range []struct {
		name     string
		launches []store.Launch
		want     float64
	}{
		{"a partial run updates only what it ran", []store.Launch{
			visualRun("1", "m", 0, "", trial("a", 0), trial("b", 0)), visualRun("2", "m", 1, "", trial("a", 100))}, 50},
		{"an unscored result keeps the earlier one", []store.Launch{
			visualRun("1", "m", 0, "", trial("a", 100)), visualRun("2", "m", 1, "", timeout)}, 100},
		{"models and sides count separately", []store.Launch{
			visualRun("1", "m", 0, "", trial("a", 0)), visualRun("2", "n", 1, "", trial("a", 100)),
			visualRun("3", "m", 2, "visual-verify", trial("a", 100)), visualRun("4", "n", 3, "visual-verify", trial("a", 100))}, 75},
		{"a model not run for 30 days drops out", []store.Launch{
			visualRun("1", "old", 0, "", trial("a", 0)), visualRun("2", "m", 31, "", trial("a", 100))}, 100},
		{"a model run 30 days ago still counts", []store.Launch{
			visualRun("1", "old", 0, "", trial("a", 0)), visualRun("2", "m", 30, "", trial("a", 100))}, 50},
		{"a deleted case does not count", []store.Launch{visualRun("1", "m", 0, "", trial("a", 100), trial("gone", 0))}, 100},
		{"half of the trials is not a pass", []store.Launch{visualRun("1", "m", 0, "", trial("a", 100), trial("a", 0))}, 0},
		{"most of the scored trials is a pass", []store.Launch{
			visualRun("1", "m", 0, "", trial("a", 100), trial("a", 100), trial("a", 0), timeout)}, 100},
		{"a custom prompt does not count", []store.Launch{
			visualRun("1", "m", 0, "", trial("a", 100)), withPrompt(visualRun("2", "m", 1, "", trial("a", 0)), "/tmp/x.md")}, 100},
		{"another flow role does not count", []store.Launch{
			visualRun("1", "m", 0, "", trial("a", 100)), visualRun("2", "m", 1, "review-test-proof", trial("a", 0))}, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHealth(all)
			for _, l := range newHistory(tc.launches, all) {
				h.add(l)
			}
			if got, ok := h.share(anyResult); !ok || got != tc.want {
				t.Errorf("health = %v, %v, want %v", got, ok, tc.want)
			}
		})
	}
}

func TestHistory_ComparesWithThePreviousScoredResult(t *testing.T) {
	timeout := store.Trial{CaseID: "a", InfraError: true}
	for _, tc := range []struct {
		name string
		prev []store.Trial
		now  store.Trial
		want cellStatus
	}{
		{"first pass", nil, trial("a", 100), statusFirst},
		{"first failure", nil, trial("a", 0), statusFirstFail},
		{"unchanged", []store.Trial{trial("a", 100)}, trial("a", 99), statusSame},
		{"now failing", []store.Trial{trial("a", 100)}, trial("a", 0), statusWorse},
		{"passing with a lower score", []store.Trial{trial("a", 100)}, trial("a", 90), statusWorse},
		{"passing with a higher score", []store.Trial{trial("a", 80)}, trial("a", 90), statusBetter},
		{"failing with a higher score", []store.Trial{trial("a", 0)}, trial("a", 30), statusBetter},
		{"now passing", []store.Trial{trial("a", 0)}, trial("a", 100), statusBetter},
		{"still failing", []store.Trial{trial("a", 0)}, trial("a", 0), statusStillFailing},
		{"not scored", []store.Trial{trial("a", 100)}, timeout, statusUnscored},
		{"across an unscored run", []store.Trial{trial("a", 100), timeout}, trial("a", 0), statusWorse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Another model and the other side must not be taken for the previous result.
			launches := []store.Launch{
				visualRun("other model", "n", 0, "", trial("a", 40)), visualRun("other side", "m", 0, "visual-verify", trial("a", 40)),
			}
			for i, p := range tc.prev {
				launches = append(launches, visualRun("prev", "m", i+1, "", p))
			}
			launches = append(launches, visualRun("now", "m", 9, "", tc.now))
			h := newHistory(launches, visualCases("a"))
			if got := h[len(h)-1].cells[noFlow][caseKey{"visual", "a"}].status; got != tc.want {
				t.Errorf("status = %s, want %s", _statusNames[got], _statusNames[tc.want])
			}
		})
	}
}

func TestDrift_NamesChangesFrom20PercentUp(t *testing.T) {
	for _, tc := range []struct {
		name string
		sec  float64
		cost float64
		n    int
		want string
	}{
		{"below the threshold", 11.9, 0.81, 1, ""},
		{"slower and costlier", 12, 1.41, 1, "20% slower, 41% costlier"},
		{"faster and cheaper", 8, 0.5, 1, "20% faster, 50% cheaper"},
		{"more trials at the same price each", 10, 3, 3, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := &cell{scored: true, sec: 10, cost: 1, trials: 1}
			if got := drift([]*cell{{scored: true, sec: tc.sec, cost: tc.cost, trials: tc.n, prev: prev}}); got != tc.want {
				t.Errorf("drift = %q, want %q", got, tc.want)
			}
		})
	}
	if got := drift([]*cell{{scored: true, sec: 50, cost: 9, trials: 1}}); got != "" {
		t.Errorf("a first result drifted: %q", got)
	}
}

func TestLaunchNote_SaysWhatDidNotRun(t *testing.T) {
	all := append(visualCases("a", "b"), cases.Case{ID: "r", Role: "review"})
	for _, tc := range []struct {
		name string
		edit func(*store.LaunchRun)
		all  []cases.Case
		want string
	}{
		{"the only suite there is", func(*store.LaunchRun) {}, visualCases("a", "b"), ""},
		{"one suite of two", func(*store.LaunchRun) {}, all, "visual only"},
		{"some cases", func(r *store.LaunchRun) { r.RequestedCases, r.SuiteCases = []string{"a"}, 2 }, all, "1 case"},
		{"a custom prompt", func(r *store.LaunchRun) { r.PromptName = "/tmp/x.md" }, visualCases("a"), "prompt /tmp/x.md"},
		{"another flow role", func(r *store.LaunchRun) { r.FlowRole = "review-test-proof" }, visualCases("a"), "review-test-proof"},
		{"interrupted", func(r *store.LaunchRun) { r.Interrupted = true }, visualCases("a"), "interrupted"},
		{"never finished", func(r *store.LaunchRun) { r.FinishedAt = time.Time{} }, visualCases("a"), "not finished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := visualRun("1", "m", 0, "", trial("a", 100))
			tc.edit(&s.Runs[0])
			if got := newHistory([]store.Launch{s}, tc.all)[0].note; got != tc.want {
				t.Errorf("note = %q, want %q", got, tc.want)
			}
		})
	}
}

// get serves path and returns the page.
func get(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestHistoryPages_KeepKindsApart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root := t.TempDir()
	h := NewHandler(st, root)

	page := get(t, h, "/prod")
	if !strings.HasPrefix(page, "<!doctype html>") || !strings.Contains(page, "No prod cases yet") {
		t.Errorf("prod page without cases:\n%s", page)
	}

	dir := filepath.Join(root, "prod", "visual", "p1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"case.json":  `{"id":"p1","role":"visual","title":"P","source":{"repo":"gymie"}}`,
		"mockup.png": "png", "capture.png": "png", "labels.json": `{"verdict":"match"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	page = get(t, h, "/prod")
	for _, want := range []string{"1 prod case, not run yet", "p1", "from gymie", "cases/prod/visual/"} {
		if !strings.Contains(page, want) {
			t.Errorf("prod page before a run misses %q", want)
		}
	}

	for _, r := range []store.Run{
		{ID: "base", LaunchID: "L", CaseKind: "prod", Role: "visual"},
		{ID: "flow", LaunchID: "L", CaseKind: "prod", Role: "visual", FlowRole: "visual-verify"},
		{ID: "g", LaunchID: "G", CaseKind: "generic", Role: "visual"},
	} {
		r.Model, r.Effort, r.K, r.StartedAt = "sonnet", "low", 1, _day
		createRun(t, st, r)
		tr := store.Trial{RunID: r.ID, CaseID: "p1", TrialNum: 1, Summary: "<b>missed</b> it"}
		if err := st.RecordTrial(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	page = get(t, h, "/prod?suite=visual")
	for _, want := range []string{`id="L"`, "prod visual cases", "&lt;b&gt;missed", `href="/runs/base#case-p1"`, "launch=L"} {
		if !strings.Contains(page, want) {
			t.Errorf("prod page misses %q", want)
		}
	}
	// Every suite links to each side's run, and a run page leads back to its own history.
	for _, id := range []string{"base", "flow"} {
		if want := `href="/runs/` + id + `">Open run</a>`; !strings.Contains(page, want) {
			t.Errorf("prod page misses the suite link %q", want)
		}
		if detail := get(t, h, "/runs/"+id); !strings.Contains(detail, `href="/prod"`) {
			t.Errorf("run %s has no way back to the prod history", id)
		}
	}
	if strings.Contains(page, `id="G"`) {
		t.Error("prod page shows a generic launch")
	}
	if base, cand := picked(get(t, h, "/diff?kind=prod&launch=L")); base != "base" || cand != "flow" {
		t.Errorf("the launch link compares %q with %q, want no flow with flow", base, cand)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/prod?suite=nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("an unknown suite answered %d, want 404", rec.Code)
	}
	if page := get(t, h, "/diff?base=g&cand=flow"); !strings.Contains(page, "case kinds differ") {
		t.Error("a generic run was compared with a prod run")
	}
}

var _selected = regexp.MustCompile(`value="([^"]*)" selected`)

// picked returns the base and candidate selected on a compare page.
func picked(page string) (base, cand string) {
	m := _selected.FindAllStringSubmatch(page, -1)
	if len(m) != 2 {
		return "", ""
	}
	return m[0][1], m[1][1]
}

func TestHistory_ComparesAVariantOnlyWithItself(t *testing.T) {
	const role = "review-test-proof"
	h := newHistory([]store.Launch{
		visualRun("role first", "m", 0, role, trial("a", 100)),
		visualRun("stock", "m", 1, "visual-verify", trial("a", 0)),
		visualRun("role again", "m", 2, role, trial("a", 100)),
		withPrompt(visualRun("prompt", "m", 3, "visual-verify", trial("a", 100)), "/tmp/x.md"),
		visualRun("stock again", "m", 4, "visual-verify", trial("a", 0)),
	}, visualCases("a"))
	var got []string
	for _, l := range h {
		got = append(got, _statusNames[l.cells[withFlow][caseKey{"visual", "a"}].status])
	}
	if want := []string{"first", "firstfail", "same", "first", "fail"}; !slices.Equal(got, want) {
		t.Errorf("statuses = %q, want %q", got, want)
	}
}

func TestNewCell_ExplainsAndSumsUp(t *testing.T) {
	mild, bad := trial("a", 50), trial("a", 10)
	mild.Summary, bad.Summary = "mild", "bad"
	bad.WallMS = 20_000
	c := newCell(store.Run{}, []store.Trial{mild, bad})
	if c.why != "bad" || c.score != 30 || c.sec != 15 || c.cost != 2 {
		t.Errorf("cell = %+v, want the worst trial's reason, averages, and the whole price", c)
	}
	if c := newCell(store.Run{}, []store.Trial{{InfraError: true, Error: "timed out", WallMS: 5000}}); c.scored || c.why != "timed out" || c.sec != 5 {
		t.Errorf("unscored cell = %+v", c)
	}
}

func TestCompare_KeepsTheLastFiveScores(t *testing.T) {
	var launches []store.Launch
	for i := range 8 {
		launches = append(launches, visualRun("r", "m", i, "", trial("a", float64(90+i))))
	}
	h := newHistory(launches, visualCases("a"))
	got := h[7].cells[noFlow][caseKey{"visual", "a"}].pastScores
	if len(got) != 5 || got[0] != "3 Dec 09:00: 92" || got[4] != "7 Dec 09:00: 96" {
		t.Errorf("past scores = %q", got)
	}
}

func TestModelLabel(t *testing.T) {
	for _, tc := range [][3]string{{"sonnet", "low", "sonnet low"}, {"neon-low", "low", "neon-low"}, {"neon-low", "high", "neon-low high"}, {"sonnet", "", "sonnet"}} {
		if got := modelLabel(tc[0], tc[1]); got != tc[2] {
			t.Errorf("modelLabel(%q, %q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

// both joins launches into one, as a launch that ran both sides.
func both(a, b store.Launch) store.Launch {
	a.Runs = append(a.Runs, b.Runs...)
	return a
}

// pageOf builds the generic page of launches over the visual cases a and b.
func pageOf(suite string, launches ...store.Launch) historyPage {
	all := visualCases("a", "b")
	return newHistoryPage("generic", suite, all, newHistory(launches, all), optionsOf(launches))
}

// optionsOf lists the models of launches, which are in order of their start.
func optionsOf(launches []store.Launch) []modelOption {
	var reported []store.ReportedModel
	for _, l := range launches {
		for _, r := range l.Runs {
			for _, t := range r.Trials {
				reported = append(reported, store.ReportedModel{Harness: r.Harness, Model: r.Model, Effort: r.Effort, Reported: t.ReportedModel})
			}
		}
	}
	return modelOptions(reported)
}

// ends returns the end labels of a panel, each as its value and, where shown, its line's name.
func ends(p panelView) []string {
	var out []string
	for _, m := range regexp.MustCompile(`class="end"[^>]*>([^<]*)</text>(?:<text[^>]*>([^<]*)<)?`).FindAllStringSubmatch(string(p.SVG), -1) {
		out = append(out, strings.TrimSpace(html.UnescapeString(m[1]+" "+m[2])))
	}
	return out
}

func spending(t store.Trial, usd float64, seconds int64) store.Trial {
	t.CostUSD, t.WallMS = usd, seconds*1000
	return t
}

func TestHistory_GroupsEveryVersionOfAModel(t *testing.T) {
	high := visualRun("4", "sonnet", 3, "", trial("a", 0))
	high.Runs[0].Effort = "high"
	launches := []store.Launch{
		visualRun("1", "sonnet", 0, "", trial("a", 100)),
		visualRun("2", "claude-sonnet-5-5", 1, "", trial("a", 0)),
		visualRun("3", "claude-sonnet-5-6", 2, "", trial("a", 100)),
		high,
	}
	page := pageOf("visual", launches...)
	var got []string
	for _, r := range slices.Backward(page.Rows) {
		got = append(got, r.Model+": "+r.Suites[0].Cases[0].Results[noFlow].Status)
	}
	if want := []string{"sonnet low: first", "sonnet-5.5 low: worse", "sonnet-5.6 low: better", "sonnet high: firstfail"}; !slices.Equal(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}
	passes := page.Charts[noFlow].Panels[passing]
	if got, want := ends(passes), []string{"100% sonnet low", "0% sonnet high"}; !slices.Equal(got, want) {
		t.Errorf("lines end in %q, want %q", got, want)
	}
	if got := marks(page.Charts[noFlow], "m0"); got != "1 2 3" {
		t.Errorf("the sonnet line covers %q, want every version's run", got)
	}
	if page.Head.Share != "50%" {
		t.Errorf("health = %s, want one result per effort", page.Head.Share)
	}
}

func TestSuiteChart_KeepsEachModelsAndSidesSpendingApart(t *testing.T) {
	page := pageOf("visual",
		both(visualRun("1", "m", 0, "", spending(trial("a", 100), 1, 10)), visualRun("1f", "m", 0, "visual-verify", spending(trial("a", 100), 2, 20))),
		both(visualRun("2", "n", 1, "", spending(trial("a", 100), 3, 30)), visualRun("2f", "n", 1, "visual-verify", spending(trial("a", 100), 4, 40))),
	)
	for side, want := range [sides][metrics][]string{
		{passing: {"100% m low", "100% n low"}, pricing: {"$3.00", "$1.00"}, timing: {"30 s", "10 s"}},
		{passing: {"100% m low", "100% n low"}, pricing: {"$4.00", "$2.00"}, timing: {"40 s", "20 s"}},
	} {
		for m, p := range page.Charts[side].Panels {
			if got := ends(p); !slices.Equal(got, want[m]) {
				t.Errorf("%s, %s ends in %q, want %q", _sideNames[side], p.Name, got, want[m])
			}
			if dated := strings.Contains(string(p.SVG), ">1 Dec<"); dated != (m == timing) {
				t.Errorf("%s has dates = %t", p.Name, dated)
			}
		}
	}
	grid := regexp.MustCompile(`<line class="grid"[^>]*/><text[^>]*>[^<]*<`)
	for m := range metrics {
		basic, flow := grid.FindAllString(string(page.Charts[noFlow].Panels[m].SVG), -1), grid.FindAllString(string(page.Charts[withFlow].Panels[m].SVG), -1)
		if len(basic) < 2 || !slices.Equal(basic, flow) {
			t.Errorf("the sides' axes differ:\n%q\n%q", basic, flow)
		}
	}
	cheap := pageOf("visual", visualRun("1", "m", 0, "", spending(trial("a", 100), 0.02, 0)))
	if svg := string(cheap.Charts[noFlow].Panels[pricing].SVG); !strings.Contains(svg, ">$0.01<") {
		t.Errorf("the price axis has no cent steps: %s", svg)
	}
	if svg := string(cheap.Charts[noFlow].Panels[timing].SVG); !strings.Contains(svg, ">1 s<") {
		t.Errorf("the time axis has steps below a second: %s", svg)
	}
}

func TestHeadline(t *testing.T) {
	page := pageOf("",
		visualRun("1", "m", 0, "", trial("a", 100), trial("b", 100)),
		// b has no flow result, so it is left out of flow against no flow.
		both(visualRun("2", "m", 1, "", trial("a", 0), trial("b", 100)), visualRun("2f", "m", 1, "visual-verify", trial("a", 100))),
	)
	want := headView{Share: "67%", Change: -33, Previous: true, Flow: "100%", NoFlow: "0%"}
	if *page.Head != want {
		t.Errorf("head = %+v, want %+v", *page.Head, want)
	}
	if page := pageOf("", visualRun("1", "m", 0, "", trial("a", 100))); *page.Head != (headView{Share: "100%"}) {
		t.Errorf("first run's head = %+v", *page.Head)
	}
}

// marks returns the launches a chart has a point for on lines of colour.
func marks(chart chartView, colour string) string {
	var out []string
	for _, m := range regexp.MustCompile(`data-run="([^"]*)"[^>]*><circle[^>]*/><[^>]*fill="var\(--(\w+)\)"`).FindAllStringSubmatch(string(chart.Panels[0].SVG), -1) {
		if m[2] == colour {
			out = append(out, m[1])
		}
	}
	return strings.Join(out, " ")
}

func TestSuiteChart_DrawsEachSidesStockModels(t *testing.T) {
	page := pageOf("visual",
		visualRun("old", "gone", 0, "", trial("a", 100)),
		visualRun("1", "m", 40, "", trial("a", 100)),
		visualRun("2", "m", 41, "visual-verify", trial("a", 0)),
		visualRun("3", "m", 42, "review-test-proof", trial("a", 100)),
		withPrompt(visualRun("4", "m", 43, "", trial("a", 0)), "/tmp/x.md"),
		both(visualRun("5", "m", 44, "", trial("a", 100)), visualRun("5f", "m", 44, "visual-verify", trial("a", 100))),
	)
	if len(page.Charts) != 2 {
		t.Fatalf("%d charts, want one per side", len(page.Charts))
	}
	for side, want := range []string{"1 5", "2 5"} {
		if got := marks(page.Charts[side], "m1"); got != want {
			t.Errorf("%s points = %q, want %q", _sideNames[side], got, want)
		}
		if got := marks(page.Charts[side], "m0"); got != "" {
			t.Errorf("%s still draws the dropped model at %q", _sideNames[side], got)
		}
		if n := strings.Count(string(page.Charts[side].Panels[passing].SVG), `stroke-width="2"`); n != 1 {
			t.Errorf("%s draws %d lines, want 1", _sideNames[side], n)
		}
	}
	if total := pageOf("", withPrompt(visualRun("x", "m", 0, "", trial("a", 0)), "/tmp/x.md")); total.Head != nil || len(total.Charts) != 0 || len(total.Rows) != 1 {
		t.Errorf("a custom prompt alone gives head %+v, %d charts and %d rows", total.Head, len(total.Charts), len(total.Rows))
	}
}

func TestTotalChart_SkipsCustomPrompts(t *testing.T) {
	page := pageOf("",
		visualRun("1", "m", 0, "", trial("a", 100)),
		withPrompt(visualRun("2", "m", 1, "", trial("a", 0)), "/tmp/x.md"))
	if got := marks(page.Charts[0], "accent"); got != "1" {
		t.Errorf("points = %q, want only the stock launch", got)
	}
	if page.Head.Previous || page.Head.Share != "100%" {
		t.Errorf("head = %+v, want the stock launch as the first run", *page.Head)
	}
}

func TestPercentAxis(t *testing.T) {
	for low, want := range map[float64]float64{100: 80, 80: 80, 79: 75, 50: 50, 49: 25, 0: 0} {
		if got := percentAxis([]chartLine{{points: []chartPoint{{value: 100}, {value: low}}}}); got.low != want || got.high != 100 {
			t.Errorf("axis for %v = %+v, want it to start at %v", low, got, want)
		}
	}
}

func TestAmountAxis(t *testing.T) {
	for _, tc := range []struct{ top, least, high, step float64 }{
		{0, 0.01, 0.01, 0.01}, {0.13, 0.01, 0.15, 0.05}, {0.3, 0.01, 0.3, 0.1}, {0.4, 1, 1, 1}, {17, 1, 20, 10}, {300, 1, 300, 100},
	} {
		got := amountAxis([]chartLine{{points: []chartPoint{{value: tc.top}}}}, tc.least)
		if got.low != 0 || math.Abs(got.high-tc.high) > 1e-9 || math.Abs(got.step-tc.step) > 1e-9 {
			t.Errorf("axis up to %v = %+v, want 0 to %v by %v", tc.top, got, tc.high, tc.step)
		}
	}
}

func TestEndLabels_DoNotOverlap(t *testing.T) {
	line := func(name string, v float64) chartLine { return chartLine{name: name, points: []chartPoint{{value: v}}} }
	for _, tc := range []struct {
		name   string
		values []float64
		want   []string
	}{
		{"pushed down", []float64{0, 100, 98}, []string{"4.0", "19.0", "104.0"}},
		{"kept above the bottom", []float64{0, 1, 2}, []string{"74.0", "89.0", "104.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lines []chartLine
			for _, v := range tc.values {
				lines = append(lines, line("x", v))
			}
			var b strings.Builder
			drawEndLabels(&b, lines, panel{format: wholePercent}, 100, func(v float64) float64 { return 100 - v })
			var got []string
			for _, m := range regexp.MustCompile(`class="end" x="26" y="([^"]*)"`).FindAllStringSubmatch(b.String(), -1) {
				got = append(got, m[1])
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("label heights = %v, want %v", got, tc.want)
			}
		})
	}
}

// tips returns the tooltips of a panel.
func tips(p panelView) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-tip="([^"]*)"`).FindAllStringSubmatch(string(p.SVG), -1) {
		out = append(out, strings.ReplaceAll(html.UnescapeString(m[1]), "\n", " | "))
	}
	return out
}

func TestSuiteChart_ShowsPriceAndTimePerCase(t *testing.T) {
	dear, quick := trial("a", 100), trial("b", 100)
	dear.CostUSD, dear.WallMS = 3, 30_000
	launches := []store.Launch{
		visualRun("1", "m", 0, "", dear, dear, trial("b", 100)), // two trials of a cost no more per case
		visualRun("2", "m", 1, "", quick),
	}
	page := pageOf("visual", launches...)
	var names []string
	for _, p := range page.Charts[noFlow].Panels {
		names = append(names, p.Name)
	}
	if want := []string{"Passing", "Price per case", "Time per case"}; !slices.Equal(names, want) {
		t.Fatalf("panels = %q, want %q", names, want)
	}
	for m, want := range map[int][]string{
		pricing: {"1 Dec 09:00, m low | $2.00 per case", "2 Dec 09:00, m low | $2.00 per case"},
		timing:  {"1 Dec 09:00, m low | 20 s per case", "2 Dec 09:00, m low | 20 s per case"},
	} {
		if got := tips(page.Charts[noFlow].Panels[m]); !slices.Equal(got, want) {
			t.Errorf("%s tooltips = %q, want %q", names[m], got, want)
		}
	}
	if page.Judge != "Price leaves out the judge." {
		t.Errorf("judge note = %q", page.Judge)
	}
	if total := pageOf("", launches...); len(total.Charts) != 1 || len(total.Charts[0].Panels) != 1 || total.Judge != "" {
		t.Errorf("the total shows more than health: %d charts, judge note %q", len(total.Charts), total.Judge)
	}
}

func TestRow_ShowsWhatChanged(t *testing.T) {
	slow := trial("b", 90)
	slow.WallMS = 30_000
	page := pageOf("",
		visualRun("1", "m", 0, "", trial("a", 100), trial("b", 100)),
		visualRun("2", "m", 1, "", trial("a", 0), slow),
		both(visualRun("3", "m", 2, "", trial("a", 0), slow), visualRun("3f", "m", 2, "visual-verify", trial("a", 100))),
		visualRun("4", "n", 3, "", trial("a", 100), trial("b", 100)),
	)
	first, worse, sided, calm := page.Rows[3], page.Rows[2], page.Rows[1], page.Rows[0]

	want := laneView{Ran: true, Passed: 1, Scored: 2, Worse: 2, Seconds: "20 s", PerCase: "$1.00", Price: "$2.00", Drift: "100% slower",
		Activity: []string{"turns and tool calls not recorded"}}
	if got := worse.Suites[0].Lanes[noFlow]; !reflect.DeepEqual(got, want) {
		t.Errorf("lane = %+v, want %+v", got, want)
	}
	if b := worse.Suites[0].Cases[1].Results[noFlow]; b.Status != "worse" || !b.Pass || !b.Explainable || b.Why != "why b" {
		t.Errorf("a passing case that got worse = %+v, want it explained", b)
	}
	if a := first.Suites[0].Cases[0].Results[noFlow]; a.Explainable || a.Why != "" {
		t.Errorf("a first pass = %+v, want no explanation", a)
	}
	if !worse.Suites[0].Open || !sided.Suites[0].Open || first.Suites[0].Open || calm.Suites[0].Open {
		t.Error("only suites with something to look at open by themselves")
	}
	if worse.Compare || !sided.Compare {
		t.Errorf("compare link: one side %v, both sides %v", worse.Compare, sided.Compare)
	}
}

func TestRunRow_ShowsAverageTimeAndPricePerCase(t *testing.T) {
	// Trials of a cost no more per case, and the judge's price is left out.
	cheap := spending(trial("a", 100), 0.25, 30)
	cheap.JudgeCostUSD = 5
	// An infra error counts neither towards a case's time nor its price.
	infra := spending(trial("a", 0), 0, 0)
	infra.InfraError = true
	// A case with nothing scored is left out of both averages.
	unscored := spending(trial("c", 0), 9, 900)
	unscored.InfraError = true
	page := pageOf("",
		visualRun("1", "m", 0, "", cheap, cheap, infra, spending(trial("b", 100), 0.05, 60), unscored),
		both(
			visualRun("2", "m", 1, "", spending(trial("a", 100), 0.25, 60), spending(trial("b", 100), 0.05, 120)),
			visualRun("2f", "m", 1, "visual-verify", unscored),
		),
	)
	var b strings.Builder
	if err := historyTmpl.Execute(&b, page); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range strings.Split(b.String(), `<details class="run"`)[1:] {
		row, _, _ = strings.Cut(row, "</summary>")
		text := html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString("<details"+row, " "))
		got = append(got, strings.Join(strings.Fields(text), " "))
	}
	want := []string{ // newest first
		"2 Dec 09:00 m low 2/2 same 90 s · $0.15 per case 100% slower 0/0 1 not scored",
		"1 Dec 09:00 m low 2/2 1 not scored 45 s · $0.15 per case –", // the side with flow did not run
	}
	if !slices.Equal(got, want) {
		t.Errorf("run rows = %q, want %q", got, want)
	}
}

func TestSuiteSummary_ShowsEachSideInItsColumn(t *testing.T) {
	quick := trial("a", 0)
	quick.WallMS, quick.CostUSD = 3000, 0.5
	var b strings.Builder
	page := pageOf("", both(visualRun("base", "m", 0, "", quick), visualRun("flow", "m", 0, "visual-verify", trial("a", 100))))
	if err := historyTmpl.Execute(&b, page); err != nil {
		t.Fatal(err)
	}
	_, summary, _ := strings.Cut(b.String(), "cases/generic/visual/</span></span>")
	summary, _, _ = strings.Cut(summary, "</summary>")
	columns := regexp.MustCompile(`<[^>]*>|\s+`).ReplaceAllString(strings.ReplaceAll(summary, `<a class="open small" href="/runs/`, "|"), " ")
	got := strings.Split(columns, "|")[1:] // drop what precedes the first link
	for i, want := range []string{
		`base">Open run 0/1 first run avg 3 s · $0.50 total turns and tool calls not recorded`,
		`flow">Open run 1/1 first run avg 10 s · $1.00 total turns and tool calls not recorded`,
	} {
		if len(got) != sides {
			t.Fatalf("suite summary has %d linked columns, want %d: %q", len(got), sides, got)
		}
		if text := strings.Join(strings.Fields(got[i]), " "); text != want {
			t.Errorf("%s column = %q, want %q", _sideNames[i], text, want)
		}
	}
}

func TestComparePage_PicksRuns(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for i, r := range []store.Run{
		{ID: "g1", Role: "impl"}, {ID: "g2", Role: "impl"}, {ID: "g3", Role: "impl"},
		{ID: "p1", Role: "impl", CaseKind: "prod"}, {ID: "p2", Role: "impl", CaseKind: "prod"},
		{ID: "Kv", LaunchID: "K", Role: "visual"}, {ID: "Kvf", LaunchID: "K", Role: "visual", FlowRole: "visual-verify"},
		{ID: "Lr", LaunchID: "L", Role: "review"}, // no flow side
		{ID: "Lv", LaunchID: "L", Role: "visual"}, {ID: "Lvf", LaunchID: "L", Role: "visual", FlowRole: "visual-verify"},
	} {
		r.Harness, r.Model, r.Effort, r.K, r.StartedAt = "agy", "m", "low", 1, _day.Add(time.Duration(i)*time.Minute)
		createRun(t, st, r)
	}
	h := NewHandler(st, t.TempDir())
	check := func(name, path, wantBase, wantCand string) {
		t.Helper()
		if base, cand := picked(get(t, h, path)); base != wantBase || cand != wantCand {
			t.Errorf("%s: compares %q with %q, want %q with %q", name, base, cand, wantBase, wantCand)
		}
	}
	check("no run picked", "/diff?role=impl", "g2", "g3")
	check("no prod run picked", "/diff?role=impl&kind=prod", "p1", "p2")
	check("two picked runs", "/diff?base=g3&cand=g1", "g3", "g1")
	check("a candidate alone", "/diff?cand=p2", "", "p2")
	check("a base alone", "/diff?base=p1", "p1", "")
	check("the launch's only two-sided suite", "/diff?launch=L&role=review", "Lv", "Lvf")

	if page := get(t, h, "/diff?launch=L"); strings.Contains(page, "role=review") || strings.Contains(page, `value="Kv"`) {
		t.Error("the launch page offers a one-sided suite or another launch's runs")
	}
	for path, want := range map[string]bool{"/diff?cand=p2": false, "/diff?base=p1": false, "/diff?base=p1&cand=p2": true} {
		if got := strings.Contains(get(t, h, path), "Swap"); got != want {
			t.Errorf("%s offers to swap = %t, want %t", path, got, want)
		}
	}
	if page := get(t, h, "/diff?role=review"); !strings.Contains(page, "currently 1") {
		t.Error("a role with one run does not say that two are needed")
	}
	if page := get(t, h, "/runs/p2"); !strings.Contains(page, `href="/diff?role=impl&cand=p2"`) {
		t.Error("the run page does not link to a comparison with the run as candidate")
	}
	for _, path := range []string{"/diff?cand=gone", "/diff?base=gone", "/diff?base=gone&cand=p2", "/diff?base=p1&cand=gone"} {
		if page := get(t, h, path); !strings.Contains(page, "run gone: not found") || strings.Contains(page, "<select") {
			t.Errorf("%s does not show only that the run is missing", path)
		}
	}
}

func TestComparePage_ListsAPickedRunHoweverOld(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	create := func(id, role string, minute int) {
		t.Helper()
		r := store.Run{ID: id, Role: role, Harness: "agy", Model: "m", Effort: "low", K: 1,
			StartedAt: _day.Add(time.Duration(minute) * time.Minute)}
		createRun(t, st, r)
	}
	create("old1", "impl", 0)
	create("old2", "impl", 1)
	create("review1", "review", 2)
	create("review2", "review", 3)
	for i := range _compareRuns {
		create(fmt.Sprintf("new%d", i), "impl", 10+i)
	}
	h := NewHandler(st, t.TempDir())
	for _, tt := range []struct {
		path, base, cand string
		listed           []string // in both lists
	}{
		{"/diff?cand=old1", "", "old1", []string{"old1"}},
		{"/diff?base=old1", "old1", "", []string{"old1"}},
		{"/diff?base=old1&cand=old2", "old1", "old2", []string{"old1", "old2"}},
		{"/diff?cand=new5", "", "new5", []string{"new5"}},
		{"/diff?cand=review1", "", "review1", []string{"review1", "review2"}}, // older than the newest runs of another role
	} {
		page := get(t, h, tt.path)
		if base, cand := picked(page); base != tt.base || cand != tt.cand {
			t.Errorf("%s picks %q and %q, want %q and %q", tt.path, base, cand, tt.base, tt.cand)
		}
		for _, id := range tt.listed {
			if n := strings.Count(page, `<option value="`+id+`"`); n != 2 {
				t.Errorf("%s lists %s %d times, want once in each list", tt.path, id, n)
			}
		}
	}
}

func TestWriteRunDetail_SaysInterrupted(t *testing.T) {
	var b strings.Builder
	d := store.RunDetail{Summary: store.RunSummary{Run: store.Run{ID: "r", Interrupted: true}}}
	WriteRunDetail(&b, d)
	if !strings.Contains(b.String(), "[INTERRUPTED]") {
		t.Errorf("detail = %q", b.String())
	}
}
