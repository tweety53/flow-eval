package run

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/harness"
	"github.com/tweety53/flow-eval/internal/store"
)

type fakeHarness struct {
	text string
}

func (f fakeHarness) Name() string { return "fake" }
func (f fakeHarness) Run(context.Context, harness.Request) (harness.Response, error) {
	return harness.Response{Text: f.text, CostUSD: 0.01, InputTokens: 100, OutputTokens: 20}, nil
}

func TestExecuteVisualEndToEnd(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	caseDir := filepath.Join(t.TempDir(), "visual", "c1")
	_ = os.MkdirAll(caseDir, 0o755)
	_ = os.WriteFile(filepath.Join(caseDir, "mockup.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(caseDir, "capture.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(caseDir, "labels.json"), []byte(`{"verdict":"match"}`), 0o644)

	promptFile := filepath.Join(t.TempDir(), "visual.md")
	_ = os.WriteFile(promptFile, []byte("Compare {{.Mockup}} and {{.Capture}}"), 0o644)

	id, err := Execute(ctx, Config{
		Role:       "visual",
		FlowRole:   "visual-verify",
		Harness:    fakeHarness{text: `{"verdict":"match","defects":[]}`},
		Model:      "test-model",
		Effort:     "low",
		PromptPath: promptFile,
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

	// Cancelled context must stop scheduling and return context.Canceled.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = Execute(cctx, Config{
		Role:       "visual",
		Harness:    fakeHarness{text: `{"verdict":"match"}`},
		Model:      "test-model",
		Effort:     "low",
		PromptPath: promptFile,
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
		st.Close()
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
	defer st.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := cancellingHarness{calls: new(atomic.Int64), after: 3, cancel: cancel}
	cfg := Config{
		Role: "visual", Harness: h, Model: "m", Effort: "low", PromptText: "p", Parallel: 1, Store: st, SuiteCases: 4,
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
	launches, err := st.History(t.Context(), "generic", 10)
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
	defer st.Close()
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
	defer st.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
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
