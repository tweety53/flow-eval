package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreLifecycleAndDiff(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "eval.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	baseRun := Run{
		ID: "run-base", Role: "review", Harness: "claude-code", Model: "sonnet", Effort: "low",
		PromptName: "prompts/review.md", PromptHash: "abc123", K: 2, StartedAt: now,
	}
	candRun := Run{
		ID: "run-cand", Role: "review", Harness: "claude-code", Model: "haiku", Effort: "low",
		PromptName: "prompts/review.md", PromptHash: "abc123", K: 2, StartedAt: now.Add(time.Minute),
	}
	if err := st.CreateRun(ctx, baseRun); err != nil {
		t.Fatalf("CreateRun base: %v", err)
	}
	if err := st.CreateRun(ctx, candRun); err != nil {
		t.Fatalf("CreateRun cand: %v", err)
	}

	for _, tr := range []Trial{
		{RunID: "run-base", CaseID: "case-a", TrialNum: 1, Passed: true, Score: 100, CostUSD: 0.05, WallMS: 2000, InputTokens: 500, OutputTokens: 100, Summary: "found D1"},
		{RunID: "run-base", CaseID: "case-b", TrialNum: 1, Passed: false, Score: 40, CostUSD: 0.05, WallMS: 3000, InputTokens: 500, OutputTokens: 100, Summary: "missed D2"},
		{RunID: "run-base", CaseID: "case-only-base", TrialNum: 1, Passed: true, Score: 100, CostUSD: 0.02, WallMS: 1000},
		{RunID: "run-cand", CaseID: "case-a", TrialNum: 1, Passed: true, Score: 100, CostUSD: 0.01, WallMS: 1000, InputTokens: 500, OutputTokens: 90, Summary: "found D1"},
		{RunID: "run-cand", CaseID: "case-b", TrialNum: 1, Passed: true, Score: 90, CostUSD: 0.01, WallMS: 1500, InputTokens: 500, OutputTokens: 90, Summary: "found D2"},
		{RunID: "run-cand", CaseID: "case-only-cand", TrialNum: 1, Passed: true, Score: 100, CostUSD: 0.01, WallMS: 900},
	} {
		if err := st.RecordTrial(ctx, tr); err != nil {
			t.Fatalf("RecordTrial: %v", err)
		}
	}
	if err := st.FinishRun(ctx, "run-base", now.Add(10*time.Second)); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}

	role, err := st.SetBaseline(ctx, "run-base", now)
	if err != nil || role != "review" {
		t.Fatalf("SetBaseline: role=%q err=%v", role, err)
	}
	gotBase, err := st.GetBaseline(ctx, "review")
	if err != nil || gotBase != "run-base" {
		t.Fatalf("GetBaseline: got=%q err=%v", gotBase, err)
	}

	list, err := st.ListRuns(ctx, "review", 10)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListRuns len = %d, want 2", len(list))
	}
	if list[0].ID != "run-cand" || list[1].ID != "run-base" || !list[1].IsBaseline {
		t.Fatalf("unexpected list order/baseline: %+v", list)
	}

	diff, err := st.DiffRuns(ctx, "run-base", "run-cand", 2.0)
	if err != nil {
		t.Fatalf("DiffRuns: %v", err)
	}
	if diff.Verdict != "improved" {
		t.Fatalf("verdict = %q, want improved", diff.Verdict)
	}
	if len(diff.Cases) != 2 {
		t.Fatalf("shared cases = %d, want 2", len(diff.Cases))
	}
	if diff.Cases[0].CaseID != "case-b" || diff.Cases[0].Status != "improved" {
		t.Fatalf("expected case-b improved first, got %+v", diff.Cases[0])
	}
	if len(diff.OnlyInBase) != 1 || diff.OnlyInBase[0] != "case-only-base" {
		t.Fatalf("OnlyInBase = %v", diff.OnlyInBase)
	}
	if len(diff.OnlyInCand) != 1 || diff.OnlyInCand[0] != "case-only-cand" {
		t.Fatalf("OnlyInCand = %v", diff.OnlyInCand)
	}

	if err := st.DeleteRun(ctx, "run-cand"); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	if _, err := st.GetRun(ctx, "run-cand"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRun after delete: got %v, want ErrNotFound", err)
	}
}

func TestDiffRunsInfraAndZeroMargin(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	_ = st.CreateRun(ctx, Run{ID: "b", Role: "review", Harness: "claude", Model: "sonnet", Effort: "low", K: 1, StartedAt: now})
	_ = st.CreateRun(ctx, Run{ID: "c", Role: "review", Harness: "claude", Model: "haiku", Effort: "low", K: 1, StartedAt: now.Add(time.Second)})
	_ = st.RecordTrial(ctx, Trial{RunID: "b", CaseID: "ok", TrialNum: 1, Passed: true, Score: 90})
	_ = st.RecordTrial(ctx, Trial{RunID: "c", CaseID: "ok", TrialNum: 1, Passed: true, Score: 91})
	_ = st.RecordTrial(ctx, Trial{RunID: "b", CaseID: "err", TrialNum: 1, Passed: true, Score: 100})
	_ = st.RecordTrial(ctx, Trial{RunID: "c", CaseID: "err", TrialNum: 1, InfraError: true, Error: "timeout"})

	// Explicit margin=0 must be respected (not replaced by DefaultDiffMargin), and infra case must not cause false regression.
	d, err := st.DiffRuns(ctx, "b", "c", 0)
	if err != nil {
		t.Fatalf("DiffRuns: %v", err)
	}
	if d.Margin != 0 {
		t.Fatalf("margin = %v, want 0", d.Margin)
	}
	if d.Verdict != "improved" || d.ScoreDelta != 1.0 {
		t.Fatalf("verdict=%q delta=%.1f, want improved/+1.0", d.Verdict, d.ScoreDelta)
	}
	if d.Cases[0].CaseID != "err" || d.Cases[0].Status != "infra" {
		t.Fatalf("expected infra status for err case, got %+v", d.Cases[0])
	}
}
