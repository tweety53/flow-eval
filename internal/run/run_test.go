package run

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/harness"
	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

type fakeHarness struct {
	text string
	cost float64 // 0 means 0.01
}

func (f fakeHarness) Name() string { return "fake" }
func (f fakeHarness) Run(context.Context, harness.Request) (harness.Response, error) {
	return harness.Response{Text: f.text, CostUSD: cmp.Or(f.cost, 0.01), InputTokens: 100, OutputTokens: 20}, nil
}

func TestExecuteVisualEndToEnd(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeAtEnd(t, st)

	caseDir := filepath.Join(t.TempDir(), "visual", "c1")
	_ = os.MkdirAll(caseDir, 0o755)
	_ = os.WriteFile(filepath.Join(caseDir, "mockup.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(caseDir, "capture.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(caseDir, "labels.json"), []byte(`{"verdict":"match"}`), 0o644)

	const prompt = "Compare {{.Mockup}} and {{.Capture}}"

	id, err := Execute(ctx, Config{
		Role:       "visual",
		FlowRole:   "visual-verify",
		Harness:    fakeHarness{text: `{"verdict":"match","defects":[]}`},
		Model:      "test-model",
		Effort:     "low",
		PromptName: "prompts/visual.md",
		PromptText: prompt,
		K:          2,
		Parallel:   2,
		Cases:      []cases.Case{{ID: "c1", Role: "visual", Title: "t", Dir: caseDir}},
		Store:      st,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	detail, err := st.GetRun(ctx, id)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if detail.Summary.Passes != 2 || detail.Summary.MeanScore != 100 || detail.Summary.FlowRole != "visual-verify" || detail.Summary.PromptText == "" {
		t.Fatalf("unexpected summary: %+v", detail.Summary)
	}

	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(prompt)))
	if s := detail.Summary; s.PromptName != "prompts/visual.md" || s.PromptText != prompt || s.PromptHash != hash {
		t.Errorf("prompt = %q %q %q, want it stored as given with its hash", s.PromptName, s.PromptText, s.PromptHash)
	}

	// Cancelled context must stop scheduling and return context.Canceled.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = Execute(cctx, Config{
		Role:       "visual",
		Harness:    fakeHarness{text: `{"verdict":"match"}`},
		Model:      "test-model",
		Effort:     "low",
		PromptText: prompt,
		K:          3,
		Parallel:   1,
		Cases:      []cases.Case{{ID: "c1", Role: "visual", Title: "t", Dir: caseDir}},
		Store:      st,
	})
	if err == nil {
		t.Fatal("expected error for cancelled context")
	}
}

// blockingHarness signals each start and answers only once its context ends.
type blockingHarness struct{ started chan struct{} }

func (blockingHarness) Name() string { return "blocking" }
func (h blockingHarness) Run(ctx context.Context, _ harness.Request) (harness.Response, error) {
	h.started <- struct{}{}
	<-ctx.Done()
	return harness.Response{}, ctx.Err()
}

func TestExecute_ReturnsWhenCancelledWhileTrialsRun(t *testing.T) {
	for range 20 { // the scheduler has to be waiting for a free slot when the run is cancelled
		st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		h := blockingHarness{started: make(chan struct{}, 3)}
		done := make(chan error, 1)
		go func() {
			_, err := Execute(ctx, Config{
				Role: "visual", Harness: h, Model: "m", Effort: "low", PromptText: "p", K: 3, Parallel: 1, Store: st,
				Cases: []cases.Case{visualCase(t, "c1")},
			})
			done <- err
		}()
		<-h.started
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Execute hangs after cancellation")
		}
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}
}

// visualCase writes a match case and returns it.
func visualCase(t *testing.T, id string) cases.Case {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"mockup.png": "png", "capture.png": "png", "labels.json": `{"verdict":"match"}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return cases.Case{ID: id, Role: "visual", Kind: "generic", Title: "t", Dir: dir}
}

// cancellingHarness answers every trial and cancels the launch during trial number after.
type cancellingHarness struct {
	calls  *atomic.Int64
	after  int64
	cancel context.CancelFunc
}

func (cancellingHarness) Name() string { return "cancelling" }
func (h cancellingHarness) Run(ctx context.Context, _ harness.Request) (harness.Response, error) {
	if h.calls.Add(1) == h.after {
		h.cancel()
		return harness.Response{}, ctx.Err()
	}
	return harness.Response{Text: `{"verdict":"match"}`}, nil
}

func TestLaunch_RecordsEverySuiteAndMarksTheOnesCutShort(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := cancellingHarness{calls: new(atomic.Int64), after: 3, cancel: cancel}
	cfg := Config{
		CaseKind: "generic", Role: "visual", Harness: h, Model: "m", Effort: "low", PromptText: "p", Parallel: 1, Store: st, SuiteCases: 4,
		Cases: []cases.Case{visualCase(t, "c1"), visualCase(t, "c2")},
	}
	flow := cfg
	flow.FlowRole = "visual-verify"
	prod := cfg
	prod.CaseKind = "prod"
	ids, err := Launch(ctx, []Config{cfg, flow, prod})
	if !errors.Is(err, context.Canceled) || len(ids) != 3 {
		t.Fatalf("Launch = %v, %v", ids, err)
	}
	launches, err := st.History(t.Context(), store.HistoryFilter{Kind: "generic", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(launches) != 1 || len(launches[0].Runs) != 2 {
		t.Fatalf("launches = %+v, want one with two generic runs", launches)
	}
	for i, want := range []struct {
		trials      int
		interrupted bool
	}{{2, false}, {1, true}} {
		r := launches[0].Runs[i]
		if len(r.Trials) != want.trials || r.Interrupted != want.interrupted || len(r.RequestedCases) != 2 || r.SuiteCases != 4 {
			t.Errorf("run %d = %+v, want %+v", i, r, want)
		}
	}
	last, err := st.GetRun(t.Context(), ids[2])
	if err != nil {
		t.Fatal(err)
	}
	if last.Summary.CaseKind != "prod" || !last.Summary.Interrupted || last.Summary.TrialsTotal != 0 || last.Summary.LaunchID != launches[0].ID {
		t.Errorf("prod run = %+v, want an interrupted run of the same launch with no trials", last.Summary)
	}
}

func TestExecute_MarksARunCancelledDuringItsLastTrial(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	id, err := Execute(ctx, Config{
		Role: "visual", Harness: cancellingHarness{calls: new(atomic.Int64), after: 2, cancel: cancel},
		Model: "m", Effort: "low", PromptText: "p", Parallel: 1, Store: st,
		Cases: []cases.Case{visualCase(t, "c1"), visualCase(t, "c2")},
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	d, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Summary.Interrupted || d.Summary.TrialsTotal != 2 {
		t.Errorf("interrupted = %v with %d trials, want an interrupted run holding both", d.Summary.Interrupted, d.Summary.TrialsTotal)
	}
}

func TestLaunch_StopsWhenAResultCannotBeStored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eval.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, db)
	if _, err := db.Exec(`CREATE TRIGGER full BEFORE INSERT ON trials BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	h := cancellingHarness{calls: new(atomic.Int64)}
	for _, n := range []int{1, 2} { // failing on the last trial, and with more left
		cfg := Config{Role: "visual", Harness: h, Model: "m", Effort: "low", PromptText: "p", Parallel: 1, Store: st}
		for range n {
			cfg.Cases = append(cfg.Cases, visualCase(t, "c"))
		}
		h.calls.Store(0)
		ids, err := Launch(t.Context(), []Config{cfg, cfg})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Errorf("err = %v, want the store's", err)
		}
		if calls := h.calls.Load(); calls != 1 {
			t.Errorf("%d trials ran, want none after the first could not be stored", calls)
		}
		for _, id := range ids {
			if d, err := st.GetRun(t.Context(), id); err != nil || !d.Summary.Interrupted {
				t.Errorf("run %s: interrupted = %v, err = %v", id, d.Summary.Interrupted, err)
			}
		}
	}
}

// reviewCase writes a review case with one labelled defect and returns it.
func reviewCase(t *testing.T, id string) cases.Case {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"diff.patch": "diff --git a/x.go b/x.go\n", "labels.json": `{"defects":[{"id":"D1","file":"x.go","severity":"critical","summary":"bug"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return cases.Case{ID: id, Role: "review", Kind: "generic", Title: "t", Dir: dir}
}

func TestExecute_KeepsTheJudgesPriceApart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	for name, answer := range map[string]string{
		"graded":               `{"matched":["D1"],"missed":[],"false_positives":[],"summary":"ok"}`,
		"unreadable judgement": "no json here",
	} {
		t.Run(name, func(t *testing.T) {
			id, err := Execute(t.Context(), Config{
				Role: "review", Harness: fakeHarness{text: "report"}, Model: name, Effort: "low", PromptText: "p", Store: st,
				Cases: []cases.Case{reviewCase(t, "r1")},
				Judge: grade.HarnessJudge{Harness: fakeHarness{text: answer, cost: 0.02}, Model: "judge-model", Effort: "high"},
			})
			if err != nil {
				t.Fatal(err)
			}
			d, err := st.GetRun(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if got := d.Trials[0]; got.CostUSD != 0.01 || got.JudgeCostUSD != 0.02 {
				t.Errorf("model cost %v, judge cost %v, want 0.01 and 0.02 apart", got.CostUSD, got.JudgeCostUSD)
			}
			if s := d.Summary; s.JudgeHarness != "fake" || s.JudgeModel != "judge-model" || s.JudgeEffort != "high" {
				t.Errorf("judge = %q %q %q", s.JudgeHarness, s.JudgeModel, s.JudgeEffort)
			}
		})
	}
}

func TestLaunch_RefusesAnEmptyPromptBeforeAnyTrial(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	h := cancellingHarness{calls: new(atomic.Int64)}
	cfg := Config{
		Role: "visual", Harness: h, Model: "m", Effort: "low", PromptName: "x.md", PromptText: "p", Store: st,
		Cases: []cases.Case{visualCase(t, "c1")},
	}
	empty := cfg
	empty.PromptText = " \n"
	if _, err := Launch(t.Context(), []Config{cfg, empty}); err == nil || !strings.Contains(err.Error(), "prompt x.md is empty") {
		t.Errorf("err = %v, want the empty prompt named", err)
	}
	runs, err := st.ListRuns(t.Context(), store.RunFilter{})
	if err != nil || len(runs) != 0 || h.calls.Load() != 0 {
		t.Errorf("%d runs recorded and %d trials run, %v, want none", len(runs), h.calls.Load(), err)
	}
}

// failingHarness fails every call without reporting a price.
type failingHarness struct{}

func (failingHarness) Name() string { return "failing" }
func (failingHarness) Run(context.Context, harness.Request) (harness.Response, error) {
	return harness.Response{}, errors.New("exit status 1")
}

func TestExecute_DoesNotCallAFailedJudgeFree(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	id, err := Execute(t.Context(), Config{
		Role: "review", Harness: fakeHarness{text: "report"}, Model: "m", Effort: "low", PromptText: "p", Store: st,
		Cases: []cases.Case{reviewCase(t, "r1")}, Judge: grade.HarnessJudge{Harness: failingHarness{}, Model: "j", Effort: "low"},
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Trials[0]; !got.JudgeCostUnknown || got.CostUSD != 0.01 || !got.InfraError {
		t.Errorf("trial = %+v, want an unscored one with an unknown judge's price", got)
	}
}

// cutHarness fails after one turn, as a CLI killed by the time limit does.
type cutHarness struct{}

func (cutHarness) Name() string { return "cut" }
func (cutHarness) Run(context.Context, harness.Request) (harness.Response, error) {
	return harness.Response{Trace: trace.Trace{
		Totals: trace.Totals{Turns: new(int64(1)), ToolCalls: new(int64(1))}, ReportedModel: "exact", Calls: []trace.Call{{Name: "Read"}},
	}}, errors.New("signal: killed")
}

func TestExecute_KeepsTheTraceOfAFailedTrial(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	id, err := Execute(t.Context(), Config{
		Role: "visual", Harness: cutHarness{}, Model: "alias", Effort: "low", PromptText: "p", Store: st,
		Cases: []cases.Case{visualCase(t, "c1")},
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	got := d.Trials[0]
	if !got.InfraError || got.Turns == nil || *got.Turns != 1 || len(got.Calls) != 1 || got.ReportedModel != "exact" || d.Summary.Model != "alias" {
		t.Errorf("trial = %+v of %s, want an unscored one with its trace", got, d.Summary.Model)
	}
}

// mismatchCase writes a visual case with two labelled defects and returns it.
func mismatchCase(t *testing.T, id string) cases.Case {
	t.Helper()
	c := visualCase(t, id)
	labels := `{"verdict":"mismatch","defects":[{"summary":"title too small"},{"summary":"square corners"}]}`
	if err := os.WriteFile(filepath.Join(c.Dir, "labels.json"), []byte(labels), 0o644); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestExecute_GradesTheDefectsAVisualTrialNames(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	id, err := Execute(t.Context(), Config{
		Role: "visual", Harness: fakeHarness{text: `{"verdict":"mismatch","defects":["wrong icon"]}`}, Model: "m", Effort: "low", PromptText: "p", Store: st,
		Cases: []cases.Case{mismatchCase(t, "c1")},
		Judge: grade.HarnessJudge{
			Harness: fakeHarness{text: `{"matched":[],"missed":["D1","D2"],"false_positives":["wrong icon"],"summary":"none"}`, cost: 0.02}, Model: "j", Effort: "high",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Trials[0]; got.Passed || got.Score != 0 || got.JudgeCostUSD != 0.02 || got.InfraError {
		t.Errorf("trial = %+v, want a failed one, score 0, with the judge's price", got)
	}
	if s := d.Summary; s.JudgeHarness != "fake" || s.JudgeModel != "j" || s.JudgeEffort != "high" {
		t.Errorf("judge = %q %q %q", s.JudgeHarness, s.JudgeModel, s.JudgeEffort)
	}
}

func TestExecute_PaysNoJudgeForAVerdictAlone(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, st)
	id, err := Execute(t.Context(), Config{
		Role: "visual", Harness: fakeHarness{text: `{"verdict":"match"}`}, Model: "m", Effort: "low", PromptText: "p", Store: st,
		Cases: []cases.Case{visualCase(t, "right"), mismatchCase(t, "wrong")},
		Judge: grade.HarnessJudge{Harness: failingHarness{}, Model: "j", Effort: "low"}, // a call would leave the trial unscored
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if d.Summary.InfraErrors != 0 || d.Summary.Passes != 1 || d.Summary.JudgeCostUnknown {
		t.Errorf("summary = %+v, want both trials scored without a judge call", d.Summary)
	}
}

func TestPrepare_NamesTheJudgeOnlyWhereOneGrades(t *testing.T) {
	for role, want := range map[string]string{"review": "j", "visual": "j", "impl": ""} {
		p, err := prepare(Config{
			Role: role, Harness: fakeHarness{}, PromptText: "p", Cases: []cases.Case{{ID: "c"}},
			Judge: grade.HarnessJudge{Harness: fakeHarness{}, Model: "j", Effort: "low"},
		}, "stamp-suffix", time.Now(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if p.run.JudgeModel != want {
			t.Errorf("%s run names judge %q, want %q", role, p.run.JudgeModel, want)
		}
	}
}
