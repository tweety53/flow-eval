package run

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/harness"
	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

const _allMatched = `{"matched":["D1","D2"],"missed":[],"false_positives":[],"summary":"all found"}`

// promptJudge answers with answer, or fails with err, and keeps the prompts it got.
type promptJudge struct {
	answer  string
	err     error
	prompts *[]string
}

func (promptJudge) Name() string { return "fake" }
func (j promptJudge) Run(_ context.Context, req harness.Request) (harness.Response, error) {
	*j.prompts = append(*j.prompts, req.Prompt)
	return harness.Response{Text: j.answer, CostUSD: 0.05}, j.err
}

// storedRun stores r with trials, as the run named "run", and returns its store.
func storedRun(t *testing.T, r store.Run, trials ...store.Trial) *store.Store {
	t.Helper()
	return storedRunAt(t, filepath.Join(t.TempDir(), "eval.db"), r, trials...)
}

// storedRunAt is storedRun with the database at path.
func storedRunAt(t *testing.T, path string, r store.Run, trials ...store.Trial) *store.Store {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r.ID, r.CaseKind, r.Harness, r.Model, r.Effort, r.K, r.StartedAt = "run", "generic", "claude", "m", "low", 1, time.Now()
	if err := st.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	for _, tr := range trials {
		tr.RunID = r.ID
		if err := st.RecordTrial(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func getRun(t *testing.T, st *store.Store) store.RunDetail {
	t.Helper()
	d, err := st.GetRun(t.Context(), "run")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// regradeConfig regrades against cs with judge, whatever harness a run names, one trial at a time.
func regradeConfig(st *store.Store, judge harness.Harness, cs ...cases.Case) RegradeConfig {
	return RegradeConfig{
		Store: st, Cases: cs, Parallel: 1,
		NewJudge: func(id grade.JudgeIdentity) (grade.Judge, error) {
			return grade.HarnessJudge{Harness: judge, Model: id.Model, Effort: id.Effort}, nil
		},
	}
}

func TestRegrade_ReplacesOnlyTheGradeUsingTheCurrentCase(t *testing.T) {
	c := mismatchCase(t, "c1")
	c.Description = "the current notes"
	old := store.Trial{
		CaseID: "c1", TrialNum: 1, Score: 10, CostUSD: 0.3, WallMS: 1200, InputTokens: 7, OutputTokens: 8,
		Cost: store.Cost{JudgeCostUSD: 0.01}, Summary: "old", DetailsJSON: "{}", Output: `{"verdict":"mismatch","defects":["small title","corners"]}`,
		Trace: trace.Trace{Totals: trace.Totals{Turns: new(int64(2))}, ReportedModel: "exact", Calls: []trace.Call{{Name: "Read"}}},
	}
	st := storedRun(t, store.Run{Role: "visual", JudgeHarness: "fake", JudgeModel: "j-model", JudgeEffort: "high"}, old)
	before := getRun(t, st)

	var prompts []string
	got, err := Regrade(t.Context(), regradeConfig(st, promptJudge{answer: _allMatched, prompts: &prompts}, c), before.Summary.Run)
	if err != nil || got != (RegradeResult{Regraded: 1}) {
		t.Fatalf("Regrade = %+v, %v", got, err)
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "the current notes") || !strings.Contains(prompts[0], "square corners") ||
		!strings.Contains(prompts[0], "small title") {
		t.Errorf("prompts = %q, want one with the current notes and labels and the stored output", prompts)
	}
	after := getRun(t, st)
	want := before.Trials[0]
	want.Passed, want.Score, want.Summary, want.JudgeCostUSD = true, 100, "all found", 0.05
	want.DetailsJSON = after.Trials[0].DetailsJSON
	if !reflect.DeepEqual(after.Trials[0], want) {
		t.Errorf("trial = %+v\nwant    %+v", after.Trials[0], want)
	}
	if !strings.Contains(want.DetailsJSON, `"matched":["D1","D2"]`) {
		t.Errorf("details = %s, want the new verdict", want.DetailsJSON)
	}
	if !reflect.DeepEqual(after.Summary.Run, before.Summary.Run) {
		t.Errorf("run = %+v, want it as it was: %+v", after.Summary.Run, before.Summary.Run)
	}
}

func TestRegrade_KeepsTheOldGradeWhenTheJudgeFails(t *testing.T) {
	for name, judge := range map[string]promptJudge{
		"failed call":       {err: errors.New("exit status 1")},
		"unreadable answer": {answer: "no json"},
	} {
		t.Run(name, func(t *testing.T) {
			st := storedRun(t, store.Run{Role: "review", JudgeHarness: "fake", JudgeModel: "j"},
				store.Trial{CaseID: "r1", TrialNum: 1, Passed: true, Score: 100, Summary: "old", Output: "report", Cost: store.Cost{JudgeCostUSD: 0.01}})
			before := getRun(t, st)
			judge.prompts = new([]string)
			cfg := regradeConfig(st, judge, reviewCase(t, "r1"))
			var reported error
			cfg.OnTrial = func(_ store.Trial, err error) { reported = err }
			got, err := Regrade(t.Context(), cfg, before.Summary.Run)
			if err != nil || got != (RegradeResult{Failed: 1}) || reported == nil {
				t.Errorf("Regrade = %+v, %v, reported %v, want one reported failure", got, err, reported)
			}
			if after := getRun(t, st); !reflect.DeepEqual(after, before) {
				t.Errorf("run = %+v, want it unchanged", after)
			}
		})
	}
}

func TestRegrade_LeavesUnscoredTrialsAlone(t *testing.T) {
	st := storedRun(t, store.Run{Role: "review", JudgeHarness: "fake", JudgeModel: "j"},
		store.Trial{CaseID: "r1", TrialNum: 1, InfraError: true, Error: "timeout", Output: "partial"})
	before := getRun(t, st)
	var prompts []string
	got, err := Regrade(t.Context(), regradeConfig(st, promptJudge{answer: _allMatched, prompts: &prompts}, reviewCase(t, "r1")), before.Summary.Run)
	if err != nil || got != (RegradeResult{Skipped: 1}) || len(prompts) != 0 {
		t.Errorf("Regrade = %+v, %v with %d judge calls, want the trial skipped", got, err, len(prompts))
	}
	if after := getRun(t, st); !reflect.DeepEqual(after, before) {
		t.Errorf("run = %+v, want it unchanged", after)
	}
}

func TestRegrade_ReportsATrialWhoseCaseIsGone(t *testing.T) {
	st := storedRun(t, store.Run{Role: "review", JudgeHarness: "fake", JudgeModel: "j"}, store.Trial{CaseID: "gone", TrialNum: 1, Score: 40, Output: "report"})
	before := getRun(t, st)
	prod := reviewCase(t, "gone")
	prod.Kind = "prod" // the same id of another kind is another case
	var prompts []string
	got, err := Regrade(t.Context(), regradeConfig(st, promptJudge{answer: _allMatched, prompts: &prompts}, prod), before.Summary.Run)
	if err != nil || got != (RegradeResult{Failed: 1}) || len(prompts) != 0 {
		t.Errorf("Regrade = %+v, %v with %d judge calls, want one failure", got, err, len(prompts))
	}
}

func TestRegrade_NamesTheJudgeOfARunThatHadNone(t *testing.T) {
	st := storedRun(t, store.Run{Role: "visual"}, store.Trial{
		CaseID: "c1", TrialNum: 1, Passed: true, Score: 100, Output: `{"verdict":"mismatch","defects":["x"]}`, DetailsJSON: `{"verdict":"mismatch","defects":["x"]}`,
	})
	_, err := Regrade(t.Context(), regradeConfig(st, promptJudge{answer: _allMatched, prompts: new([]string)}, mismatchCase(t, "c1")), getRun(t, st).Summary.Run)
	if err != nil {
		t.Fatal(err)
	}
	if s := getRun(t, st).Summary; s.JudgeHarness != "claude" || s.JudgeModel != "sonnet" || s.JudgeEffort != "low" || s.JudgeCostUSD != 0.05 {
		t.Errorf("judge = %q %q %q, cost %v, want the default one named with its price", s.JudgeHarness, s.JudgeModel, s.JudgeEffort, s.JudgeCostUSD)
	}
}

func TestRegrade_CancelledKeepsTheRemainingGrades(t *testing.T) {
	st := storedRun(t, store.Run{Role: "review", JudgeHarness: "fake", JudgeModel: "j"}, store.Trial{CaseID: "r1", TrialNum: 1, Score: 40, Output: "report"})
	before := getRun(t, st)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var prompts []string
	_, err := Regrade(ctx, regradeConfig(st, promptJudge{answer: _allMatched, prompts: &prompts}, reviewCase(t, "r1")), before.Summary.Run)
	if !errors.Is(err, context.Canceled) || len(prompts) != 0 {
		t.Errorf("err = %v with %d judge calls, want context.Canceled and none", err, len(prompts))
	}
	if after := getRun(t, st); !reflect.DeepEqual(after, before) {
		t.Errorf("run = %+v, want it unchanged", after)
	}
}

func TestRegrade_RefusesAnImplRun(t *testing.T) {
	if _, err := Regrade(t.Context(), RegradeConfig{}, store.Run{ID: "i", Role: "impl"}); err == nil {
		t.Error("an impl run was accepted")
	}
}

func TestRegrade_NeedsNoLabelFileForOtherCases(t *testing.T) {
	c := reviewCase(t, "r1")
	if err := os.Remove(filepath.Join(c.Dir, "labels.json")); err != nil {
		t.Fatal(err)
	}
	st := storedRun(t, store.Run{Role: "review", JudgeHarness: "fake", JudgeModel: "j"},
		store.Trial{CaseID: "r1", TrialNum: 1, Score: 40, Output: "report"}, store.Trial{CaseID: "r2", TrialNum: 1, Score: 40, Output: "report"})
	got, err := Regrade(t.Context(), regradeConfig(st, promptJudge{answer: _allMatched, prompts: new([]string)}, c, reviewCase(t, "r2")), getRun(t, st).Summary.Run)
	if err != nil || got != (RegradeResult{Regraded: 1, Failed: 1}) {
		t.Errorf("Regrade = %+v, %v, want the readable case regraded", got, err)
	}
}

func TestRegrade_KeepsAJudgeNamedWithoutAModel(t *testing.T) {
	st := storedRun(t, store.Run{Role: "review", JudgeHarness: "agy", JudgeEffort: "high"}, store.Trial{CaseID: "r1", TrialNum: 1, Output: "report"})
	got, err := Regrade(t.Context(), regradeConfig(st, promptJudge{answer: _allMatched, prompts: new([]string)}, reviewCase(t, "r1")), getRun(t, st).Summary.Run)
	if err != nil || got != (RegradeResult{Regraded: 1}) {
		t.Fatalf("Regrade = %+v, %v", got, err)
	}
	if s := getRun(t, st).Summary; s.JudgeHarness != "agy" || s.JudgeModel != "" || s.JudgeEffort != "high" {
		t.Errorf("judge = %q %q %q, want the one the run named", s.JudgeHarness, s.JudgeModel, s.JudgeEffort)
	}
}

func TestRegrade_StopsWhenAGradeCannotBeStored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eval.db")
	st := storedRunAt(t, path, store.Run{Role: "review", JudgeHarness: "fake", JudgeModel: "j"},
		store.Trial{CaseID: "r1", TrialNum: 1, Score: 40, Output: "report"}, store.Trial{CaseID: "r1", TrialNum: 2, Score: 40, Output: "report"})
	before := getRun(t, st)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TRIGGER full BEFORE UPDATE ON trials BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	got, err := Regrade(t.Context(), regradeConfig(st, promptJudge{answer: _allMatched, prompts: &prompts}, reviewCase(t, "r1")), before.Summary.Run)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err = %v, want the store's", err)
	}
	if got != (RegradeResult{Failed: 1}) || len(prompts) != 1 {
		t.Errorf("Regrade = %+v with %d judge calls, want none after the first grade could not be stored", got, len(prompts))
	}
	if after := getRun(t, st); !reflect.DeepEqual(after, before) {
		t.Errorf("run = %+v, want it unchanged", after)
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
