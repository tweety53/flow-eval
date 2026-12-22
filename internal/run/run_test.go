package run

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
