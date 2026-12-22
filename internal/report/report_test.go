package report

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/store"
)

func TestReportFormattingAndWebHandler(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	_ = st.CreateRun(ctx, store.Run{ID: "r1", Role: "impl", Harness: "claude-code", Model: "sonnet", Effort: "low", K: 1, StartedAt: now})
	_ = st.CreateRun(ctx, store.Run{ID: "r2", Role: "impl", Harness: "claude-code", Model: "haiku", Effort: "low", K: 1, StartedAt: now.Add(time.Minute)})
	_ = st.RecordTrial(ctx, store.Trial{RunID: "r1", CaseID: "c1", TrialNum: 1, Passed: false, Score: 0, CostUSD: 0.05, WallMS: 2000, Summary: "test failed"})
	_ = st.RecordTrial(ctx, store.Trial{RunID: "r2", CaseID: "c1", TrialNum: 1, Passed: true, Score: 100, CostUSD: 0.01, WallMS: 1000, Summary: "all green"})

	diff, err := st.DiffRuns(ctx, "r1", "r2", 2.0)
	if err != nil {
		t.Fatalf("DiffRuns: %v", err)
	}
	var buf bytes.Buffer
	WriteRunDiff(&buf, diff)
	out := buf.String()
	for _, want := range []string{"IMPROVED", "r1", "r2", "c1", "+100.0"} {
		if !strings.Contains(out, want) {
			t.Errorf("diff output missing %q:\n%s", want, out)
		}
	}

	h := NewHandler(st)
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/", "r1"},
		{"/runs/r2", "all green"},
		{"/diff?base=r1&cand=r2", "improved"},
		{"/api/runs", `"r2"`},
		{"/api/diff?base=r1&cand=r2", `"verdict": "improved"`},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: status %d", tc.path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("GET %s: body missing %q", tc.path, tc.want)
		}
	}
}

func TestDiffLines(t *testing.T) {
	d := DiffLines("a\nb\nc\n", "a\nx\nc\nd\n")
	if d.Added != 2 || d.Removed != 1 {
		t.Fatalf("got +%d/-%d, want +2/-1: %+v", d.Added, d.Removed, d.Lines)
	}
}
