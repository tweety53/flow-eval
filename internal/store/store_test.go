package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	if err := st.FinishRun(ctx, "run-base", now.Add(10*time.Second), false); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}

	role, err := st.SetBaseline(ctx, "run-base", now)
	if err != nil || role != "generic review" {
		t.Fatalf("SetBaseline: role=%q err=%v", role, err)
	}
	gotBase, err := st.GetBaseline(ctx, "generic", "review")
	if err != nil || gotBase != "run-base" {
		t.Fatalf("GetBaseline: got=%q err=%v", gotBase, err)
	}

	list, err := st.ListRuns(ctx, RunFilter{Role: "review", Limit: 10})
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

// seedRuns creates one run per entry, each with one passing trial of its case.
func seedRuns(t *testing.T, st *Store, runs []Run, caseIDs ...string) {
	t.Helper()
	for i, r := range runs {
		r.Harness, r.Model, r.Effort, r.K = "claude", "sonnet", "low", 1
		if r.StartedAt.IsZero() {
			r.StartedAt = time.Date(2026, 12, 22, 10, i, 0, 0, time.UTC)
		}
		if err := st.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordTrial(t.Context(), Trial{RunID: r.ID, CaseID: caseIDs[i], TrialNum: 1, Passed: true, Score: 100}); err != nil {
			t.Fatal(err)
		}
	}
}

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestDiffRuns_WithoutSharedCasesIsNotSame(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "a", Role: "impl"}, {ID: "b", Role: "impl"}}, "case-1", "case-2")
	d, err := st.DiffRuns(t.Context(), "a", "b", DefaultDiffMargin)
	if err != nil {
		t.Fatal(err)
	}
	if d.Verdict != "no shared cases" {
		t.Errorf("verdict = %q, want %q", d.Verdict, "no shared cases")
	}
}

func TestDiffRuns_WithOnlyUnscoredSharedCasesIsNotSame(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "a", Role: "impl"}, {ID: "b", Role: "impl"}}, "case-1", "case-1")
	if err := st.RecordTrial(t.Context(), Trial{RunID: "b", CaseID: "case-1", TrialNum: 1, InfraError: true}); err != nil {
		t.Fatal(err)
	}
	d, err := st.DiffRuns(t.Context(), "a", "b", DefaultDiffMargin)
	if err != nil {
		t.Fatal(err)
	}
	if d.Verdict != VerdictNotScored {
		t.Errorf("verdict = %q, want %q", d.Verdict, VerdictNotScored)
	}
}

func TestDiffRuns_RefusesRunsOfDifferentKinds(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "a", Role: "impl", CaseKind: "generic"}, {ID: "b", Role: "impl", CaseKind: "prod"}}, "c", "c")
	if _, err := st.DiffRuns(t.Context(), "a", "b", DefaultDiffMargin); err == nil {
		t.Error("a generic run was compared with a prod run")
	}
}

func TestBaselines_AreKeptPerKindAndRole(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "g", Role: "impl", CaseKind: "generic"}, {ID: "p", Role: "impl", CaseKind: "prod"}}, "c1", "c2")
	for _, id := range []string{"g", "p"} {
		if _, err := st.SetBaseline(t.Context(), id, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for kind, want := range map[string]string{"generic": "g", "prod": "p"} {
		if got, err := st.GetBaseline(t.Context(), kind, "impl"); err != nil || got != want {
			t.Errorf("%s baseline = %q, %v, want %q", kind, got, err, want)
		}
	}
}

func TestHistory_GroupsRunsIntoLaunchesOfOneKind(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{
		{ID: "1", LaunchID: "L1", Role: "review"},
		{ID: "2", LaunchID: "L1", Role: "impl", PromptName: "p.md", RequestedCases: []string{"c2", "c3"}, SuiteCases: 5},
		{ID: "3", LaunchID: "L1", Role: "impl", CaseKind: "prod"},
		{ID: "4", LaunchID: "L2", Role: "impl"},
	}, "c1", "c2", "c3", "c4")
	if err := st.FinishRun(t.Context(), "2", time.Now(), true); err != nil {
		t.Fatal(err)
	}
	got, err := st.History(t.Context(), "generic", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "L1" || got[1].ID != "L2" || len(got[0].Runs) != 2 {
		t.Fatalf("history = %+v, want L1 with two runs, then L2", got)
	}
	r := got[0].Runs[1]
	if !r.Interrupted || r.PromptName != "p.md" || r.SuiteCases != 5 || !slices.Equal(r.RequestedCases, []string{"c2", "c3"}) || len(r.Trials) != 1 {
		t.Errorf("run 2 = %+v", r)
	}
	if latest, err := st.History(t.Context(), "generic", 1); err != nil || len(latest) != 1 || latest[0].ID != "L2" {
		t.Errorf("limit 1 = %+v, %v, want the latest launch", latest, err)
	}
}

// _oldSchema is the runs and baselines layout before case kinds and launches.
// Open has always put its databases in WAL mode.
const _oldSchema = `
PRAGMA journal_mode=WAL;
CREATE TABLE runs (id TEXT PRIMARY KEY, role TEXT NOT NULL, harness TEXT NOT NULL, model TEXT NOT NULL,
	effort TEXT NOT NULL, prompt_name TEXT NOT NULL DEFAULT '', prompt_hash TEXT NOT NULL DEFAULT '',
	k INTEGER NOT NULL, started_at TEXT NOT NULL, finished_at TEXT NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '', flow_role TEXT NOT NULL DEFAULT '', prompt_text TEXT NOT NULL DEFAULT '');
CREATE TABLE baselines (role TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE, set_at TEXT NOT NULL);
INSERT INTO runs (id, role, flow_role, harness, model, effort, k, started_at) VALUES
	('neon-review', 'review', '', 'agy', 'neon', 'low', 1, '2026-12-22T10:04:13Z'),
	('neon-visual', 'visual', '', 'agy', 'neon', 'low', 1, '2026-12-22T10:04:38Z'),
	('carbon-review', 'review', '', 'agy', 'carbon', 'low', 1, '2026-12-22T10:05:36Z'),
	('neon-impl', 'impl', '', 'agy', 'neon', 'low', 1, '2026-12-22T10:08:54Z'),
	('neon-review-again', 'review', '', 'agy', 'neon', 'low', 1, '2026-12-22T10:09:30Z'),
	('neon-flow', 'review', 'review-primary', 'agy', 'neon', 'low', 1, '2026-12-22T11:01:59Z'),
	('gap-review', 'review', '', 'agy', 'gap', 'low', 1, '2026-12-22T12:00:00Z'),
	('gap-impl', 'impl', '', 'agy', 'gap', 'low', 1, '2026-12-22T12:10:00Z'),
	('gap-visual', 'visual', '', 'agy', 'gap', 'low', 1, '2026-12-22T12:10:01Z'),
	('side-basic', 'review', '', 'agy', 'side', 'low', 1, '2026-12-22T13:00:00Z'),
	('side-flow', 'impl', 'implementer', 'agy', 'side', 'low', 1, '2026-12-22T13:01:00Z');
INSERT INTO baselines VALUES ('review', 'neon-review', '2026-12-22T10:05:36Z');`

// writeOldDB creates a database in the old layout and returns its path.
func writeOldDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "eval.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(_oldSchema); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpen_MigratesOnceWhenOpenedConcurrently(t *testing.T) {
	const databases, openers = 10, 6
	for range databases {
		path := writeOldDB(t)
		start, errs := make(chan struct{}), make(chan error)
		for range openers {
			go func() {
				<-start
				st, err := Open(path)
				if err == nil {
					err = st.Close()
				}
				errs <- err
			}()
		}
		close(start)
		for range openers {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
	}
}

func TestListRuns_Filters(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{
		{ID: "g", LaunchID: "L", Role: "impl"}, {ID: "p", LaunchID: "L", Role: "impl", CaseKind: "prod"},
		{ID: "r", LaunchID: "M", Role: "review"},
	}, "c", "c", "c")
	for _, tc := range []struct {
		name   string
		filter RunFilter
		want   []string
	}{
		{"none", RunFilter{}, []string{"r", "p", "g"}},
		{"kind", RunFilter{Kind: "generic"}, []string{"r", "g"}},
		{"role", RunFilter{Role: "impl"}, []string{"p", "g"}},
		{"launch", RunFilter{LaunchID: "L"}, []string{"p", "g"}},
		{"limit", RunFilter{Limit: 1}, []string{"r"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs, err := st.ListRuns(t.Context(), tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range runs {
				got = append(got, r.ID)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestModels_ListsEachOnceInOrderOfItsFirstRun(t *testing.T) {
	st := openTemp(t)
	for i, model := range []string{"zeta", "alpha", "zeta", "mid"} {
		r := Run{ID: strconv.Itoa(9 - i), Role: "impl", Harness: "agy", Model: model, Effort: "low", K: 1,
			StartedAt: time.Date(2026, 12, 22, 10, i, 0, 0, time.UTC)}
		if err := st.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []Model{{"zeta", "low"}, {"alpha", "low"}, {"mid", "low"}}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestOpen_MigratesOldRunsToGenericLaunches(t *testing.T) {
	path := writeOldDB(t)
	for range 2 { // the second open must change nothing
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		launches, err := st.History(t.Context(), "generic", 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, l := range launches {
			var ids []string
			for _, r := range l.Runs {
				ids = append(ids, r.ID)
			}
			got = append(got, strings.Join(ids, "+"))
		}
		want := []string{"neon-review+neon-visual+neon-impl", "carbon-review", "neon-review-again", "neon-flow",
			"gap-review+gap-impl", "gap-visual", "side-basic", "side-flow"}
		if !slices.Equal(got, want) {
			t.Errorf("launches = %q, want %q", got, want)
		}
		if id, err := st.GetBaseline(t.Context(), "generic", "review"); err != nil || id != "neon-review" {
			t.Errorf("baseline = %q, %v", id, err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
