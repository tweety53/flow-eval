package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/trace"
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

	list, err := st.ListRuns(ctx, RunFilter{Role: "review", Limit: 10})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListRuns len = %d, want 2", len(list))
	}
	if list[0].ID != "run-cand" || list[1].ID != "run-base" {
		t.Fatalf("unexpected list order: %+v", list)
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
	got, err := st.History(t.Context(), HistoryFilter{Kind: "generic", Limit: 10})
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
	if latest, err := st.History(t.Context(), HistoryFilter{Kind: "generic", Limit: 1}); err != nil || len(latest) != 1 || latest[0].ID != "L2" {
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

func TestReportedModels_ListsEachOnceInOrderOfItsFirstRun(t *testing.T) {
	st := openTemp(t)
	for i, model := range []string{"zeta", "alpha", "zeta", "mid"} {
		r := Run{ID: strconv.Itoa(9 - i), Role: "impl", Harness: "agy", Model: model, Effort: "low", K: 1,
			StartedAt: time.Date(2026, 12, 22, 10, i, 0, 0, time.UTC)}
		if err := st.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.ReportedModels(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []ReportedModel{{"agy", "zeta", "low", ""}, {"agy", "alpha", "low", ""}, {"agy", "mid", "low", ""}}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestOpen_DropsBaselinesOfAVersion3Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eval.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	seedRuns(t, st, []Run{{ID: "kept", Role: "impl"}}, "c")
	if _, err := st.db.Exec(`
		CREATE TABLE baselines (case_kind TEXT NOT NULL, role TEXT NOT NULL,
			run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE, set_at TEXT NOT NULL, PRIMARY KEY (case_kind, role));
		INSERT INTO baselines VALUES ('generic', 'impl', 'kept', '2026-12-22T10:05:36Z');
		PRAGMA user_version = 3;`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var left int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'baselines'`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d baselines tables left, %v", left, err)
	}
	if d, err := st.GetRun(t.Context(), "kept"); err != nil || len(d.Trials) != 1 {
		t.Errorf("run = %+v, %v, want it kept with its trial", d, err)
	}
}

func TestOpen_MigratesOldRunsToGenericLaunches(t *testing.T) {
	path := writeOldDB(t)
	for range 2 { // the second open must change nothing
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		launches, err := st.History(t.Context(), HistoryFilter{Kind: "generic", Limit: 10})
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
		var left int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'baselines'`).Scan(&left); err != nil || left != 0 {
			t.Errorf("%d baselines tables left, %v", left, err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// _oldTrials is the trials layout, with rows, from before the judge's price was kept apart.
const _oldTrials = `
CREATE TABLE trials (id INTEGER PRIMARY KEY AUTOINCREMENT, run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	case_id TEXT NOT NULL, trial_num INTEGER NOT NULL, passed INTEGER NOT NULL, score REAL NOT NULL, cost_usd REAL NOT NULL,
	wall_ms INTEGER NOT NULL, input_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL, infra_error INTEGER NOT NULL,
	error TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '', details_json TEXT NOT NULL DEFAULT '',
	output TEXT NOT NULL DEFAULT '', diff_patch TEXT NOT NULL DEFAULT '', verify_log TEXT NOT NULL DEFAULT '',
	UNIQUE(run_id, case_id, trial_num));
INSERT INTO trials (run_id, case_id, trial_num, passed, score, cost_usd, wall_ms, input_tokens, output_tokens, infra_error, error) VALUES
	('neon-review', 'graded', 1, 1, 100, 0.5, 1, 1, 1, 0, ''),
	('neon-review', 'judge-failed', 1, 0, 0, 0.5, 1, 1, 1, 1, 'grade: parse judge json'),
	('neon-review', 'model-failed', 1, 0, 0, 0.5, 1, 1, 1, 1, 'claude: exit status 1'),
	('neon-impl', 'impl', 1, 1, 100, 0.5, 1, 1, 1, 0, '');`

func TestOpen_MarksOldReviewCostsAsHoldingTheJudges(t *testing.T) {
	path := writeOldDB(t)
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(_oldTrials); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second open must change nothing
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, id := range []string{"neon-review", "neon-impl"} {
			d, err := st.GetRun(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			for _, tr := range d.Trials {
				got[tr.CaseID] = tr.CostIncludesJudge
				if tr.CostUSD != 0.5 {
					t.Errorf("%s: cost = %v, want it untouched", tr.CaseID, tr.CostUSD)
				}
			}
			if want := id == "neon-review"; d.Summary.CostIncludesJudge != want {
				t.Errorf("%s: total includes the judge = %v, want %v", id, d.Summary.CostIncludesJudge, want)
			}
		}
		want := map[string]bool{"graded": true, "judge-failed": true, "model-failed": false, "impl": false}
		if !maps.Equal(got, want) {
			t.Errorf("costs including the judge = %v, want %v", got, want)
		}
		// A run recorded after the migration keeps the two apart, whatever the next Open does.
		if err := st.RecordTrial(t.Context(), Trial{RunID: "carbon-review", CaseID: "new", TrialNum: 1, CostUSD: 0.3, JudgeCostUSD: 0.1}); err != nil {
			t.Fatal(err)
		}
		if d, err := st.GetRun(t.Context(), "carbon-review"); err != nil || d.Summary.CostIncludesJudge || d.Summary.JudgeCostUSD != 0.1 {
			t.Errorf("new review = %+v, %v, want a judge's cost of 0.1", d.Summary.Cost, err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiffRuns_ComparesCostsOnTheSameFooting(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "old", Role: "review"}, {ID: "new", Role: "review"}, {ID: "newer", Role: "review"}}, "c", "c", "c")
	for _, tr := range []Trial{
		{RunID: "old", CostUSD: 0.75, CostIncludesJudge: true},
		{RunID: "new", CostUSD: 0.5, JudgeCostUSD: 0.5},
		{RunID: "newer", CostUSD: 0.25, JudgeCostUSD: 2},
	} {
		tr.CaseID, tr.TrialNum, tr.Passed, tr.Score = "c", 1, true, 100
		if err := st.RecordTrial(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, base, cand string
		delta            float64
		withJudge        bool
	}{
		{"both apart", "new", "newer", -0.25, false},
		{"base holds the judge's", "old", "new", 0.25, true},
		{"candidate holds the judge's", "new", "old", -0.25, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := st.DiffRuns(t.Context(), tc.base, tc.cand, DefaultDiffMargin)
			if err != nil {
				t.Fatal(err)
			}
			if d.CostDeltaUSD != tc.delta || d.CostIncludesJudge != tc.withJudge {
				t.Errorf("run delta = %v, with judge %v, want %v, %v", d.CostDeltaUSD, d.CostIncludesJudge, tc.delta, tc.withJudge)
			}
			c := d.Cases[0]
			if c.CostDeltaUSD != tc.delta || c.CandCostUSD-c.BaseCostUSD != tc.delta || c.CostIncludesJudge != tc.withJudge {
				t.Errorf("case = %+v, want a delta of %v, with judge %v", c, tc.delta, tc.withJudge)
			}
		})
	}
}

func TestOpen_MigratesAVersion1Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eval.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	seedRuns(t, st, []Run{{ID: "r", Role: "review"}, {ID: "i", Role: "impl"}}, "c", "c")
	if _, err := st.db.Exec(`
		ALTER TABLE runs DROP COLUMN judge_harness; ALTER TABLE runs DROP COLUMN judge_model; ALTER TABLE runs DROP COLUMN judge_effort;
		ALTER TABLE trials DROP COLUMN judge_cost_usd; ALTER TABLE trials DROP COLUMN cost_includes_judge;
		ALTER TABLE trials DROP COLUMN judge_cost_unknown;
		PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for id, want := range map[string]bool{"r": true, "i": false} {
		d, err := st.GetRun(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if d.Summary.CostIncludesJudge != want {
			t.Errorf("run %s: cost includes the judge = %v, want %v", id, d.Summary.CostIncludesJudge, want)
		}
	}
}

func TestGetRun_SumsJudgeCostsOverTrials(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "r", Role: "review"}}, "c")
	for i, c := range []Cost{{JudgeCostUSD: 0.25, CostIncludesJudge: true}, {JudgeCostUnknown: true}, {JudgeCostUSD: 0.5}} {
		if err := st.RecordTrial(t.Context(), Trial{RunID: "r", CaseID: "c", TrialNum: i + 1, Cost: c}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := st.GetRun(t.Context(), "r")
	if err != nil {
		t.Fatal(err)
	}
	want := Cost{JudgeCostUSD: 0.75, CostIncludesJudge: true, JudgeCostUnknown: true}
	if d.Summary.Cost != want || d.Cases[0].Cost != want {
		t.Errorf("run = %+v, case = %+v, want %+v", d.Summary.Cost, d.Cases[0].Cost, want)
	}
}

func TestDiffRuns_SumsTheJudgeOverEverySharedCase(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "old", Role: "review"}, {ID: "new", Role: "review"}}, "a", "a")
	for _, id := range []string{"a", "b"} {
		for _, tr := range []Trial{
			{RunID: "old", CostUSD: 1, CostIncludesJudge: true},
			{RunID: "new", CostUSD: 1, JudgeCostUSD: 0.5},
		} {
			tr.CaseID, tr.TrialNum, tr.Passed, tr.Score = id, 1, true, 100
			if err := st.RecordTrial(t.Context(), tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		base, cand string
		want       float64
	}{{"old", "new", 1}, {"new", "old", -1}} {
		d, err := st.DiffRuns(t.Context(), tc.base, tc.cand, DefaultDiffMargin)
		if err != nil {
			t.Fatal(err)
		}
		if d.CostDeltaUSD != tc.want || !d.CostIncludesJudge {
			t.Errorf("%s to %s: delta = %v, with judge %v, want %v with it", tc.base, tc.cand, d.CostDeltaUSD, d.CostIncludesJudge, tc.want)
		}
	}
}

func TestRecordTrial_KeepsTheTrace(t *testing.T) {
	st := openTemp(t)
	seedRuns(t, st, []Run{{ID: "r", Role: "impl"}}, "seed")
	full := trace.Trace{
		Totals:        trace.Totals{Turns: new(int64(3)), ToolCalls: new(int64(2)), CachedTokens: new(int64(0)), ThinkingTokens: new(int64(7)), ModelMS: new(int64(900)), ToolMS: new(int64(41))},
		ReportedModel: "claude-sonnet-5-6",
		Calls:         []trace.Call{{Name: "Read", Input: `{"a":1}`, Output: "text", MS: new(int64(41))}, {Name: "Bash", Input: "{}"}},
	}
	none := trace.Trace{Totals: trace.Totals{Turns: new(int64(1)), ToolCalls: new(int64(0))}}
	for _, want := range []trace.Trace{full, none, {}, full} { // each replaces the one before
		if err := st.RecordTrial(t.Context(), Trial{RunID: "r", CaseID: "seed", TrialNum: 1, Trace: want}); err != nil {
			t.Fatal(err)
		}
		d, err := st.GetRun(t.Context(), "r")
		if err != nil {
			t.Fatal(err)
		}
		if got := d.Trials[0].Trace; !reflect.DeepEqual(got, want) {
			t.Errorf("trace = %+v, want %+v", got, want)
		}
		if !reflect.DeepEqual(d.Totals, want.Totals) || !reflect.DeepEqual(d.Cases[0].Totals, want.Totals) {
			t.Errorf("run totals = %+v, case totals = %+v, want %+v", d.Totals, d.Cases[0].Totals, want.Totals)
		}
		h, err := st.History(t.Context(), HistoryFilter{Kind: "generic", Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if got := h[0].Runs[0].Trials[0]; !reflect.DeepEqual(got.Totals, want.Totals) || got.ReportedModel != want.ReportedModel || got.Calls != nil {
			t.Errorf("history trial = %+v, want its totals without its calls", got.Trace)
		}
	}
	if err := st.DeleteRun(t.Context(), "r"); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM tool_calls`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d tool calls left of a deleted run, %v", left, err)
	}
}

func TestOpen_LeavesTheTracesOfAVersion2DatabaseUnrecorded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eval.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	seedRuns(t, st, []Run{{ID: "r", Role: "impl"}}, "c")
	if _, err := st.db.Exec(`
		DROP TABLE tool_calls;
		DROP INDEX idx_trials_reported;
		ALTER TABLE trials DROP COLUMN turns; ALTER TABLE trials DROP COLUMN cached_tokens; ALTER TABLE trials DROP COLUMN thinking_tokens;
		ALTER TABLE trials DROP COLUMN model_ms; ALTER TABLE trials DROP COLUMN tool_ms; ALTER TABLE trials DROP COLUMN reported_model;
		PRAGMA user_version = 2;`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d, err := st.GetRun(t.Context(), "r")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Trials) != 1 || !reflect.DeepEqual(d.Trials[0].Trace, trace.Trace{}) || d.Totals.Recorded() {
		t.Errorf("trials = %+v, want one without a trace", d.Trials)
	}
}

func TestGetRun_SumsTracesOverTrialsAndCases(t *testing.T) {
	st := openTemp(t)
	if err := st.CreateRun(t.Context(), Run{ID: "r", Role: "impl", K: 2}); err != nil {
		t.Fatal(err)
	}
	for i, tr := range []Trial{{CaseID: "a", TrialNum: 1}, {CaseID: "a", TrialNum: 2}, {CaseID: "b", TrialNum: 1}} {
		tr.RunID, tr.Turns = "r", new(int64(1)<<i)
		tr.Calls = make([]trace.Call, i)
		if err := st.RecordTrial(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	d, err := st.GetRun(t.Context(), "r")
	if err != nil {
		t.Fatal(err)
	}
	totals := func(turns, calls int64) trace.Totals { return trace.Totals{Turns: &turns, ToolCalls: &calls} }
	for _, tc := range []struct {
		name      string
		got, want trace.Totals
	}{{"run", d.Totals, totals(7, 3)}, {"case a", d.Cases[0].Totals, totals(3, 1)}, {"case b", d.Cases[1].Totals, totals(4, 2)}} {
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s totals = %+v, want %+v", tc.name, tc.got, tc.want)
		}
	}
}

func TestHistory_NarrowsToOneCase(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i, r := range []struct {
		id, role string
		cases    []string
	}{{"1", "impl", []string{"a", "b"}}, {"2", "impl", []string{"b"}}, {"3", "impl", []string{"a"}}, {"4", "visual", []string{"a"}}} {
		run := Run{ID: r.id, Role: r.role, Harness: "claude", Model: "sonnet", Effort: "low", K: 1, StartedAt: at.AddDate(0, 0, i)}
		if err := st.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		for _, c := range r.cases {
			trial := Trial{RunID: r.id, CaseID: c, TrialNum: 1}
			trial.ReportedModel = "claude-sonnet-5-6"
			if err := st.RecordTrial(t.Context(), trial); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := st.History(t.Context(), HistoryFilter{Kind: "generic", Role: "impl", CaseID: "a", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "1" || got[1].ID != "3" || len(got[0].Runs[0].Trials) != 1 || got[0].Runs[0].Trials[0].CaseID != "a" {
		t.Errorf("history of a = %+v, want launches 1 and 3 with its trials alone", got)
	}
	models, err := st.ReportedModels(t.Context())
	want := ReportedModel{Harness: "claude", Model: "sonnet", Effort: "low", Reported: "claude-sonnet-5-6"}
	if err != nil || len(models) != 1 || models[0] != want {
		t.Errorf("reported models = %+v, %v, want %+v", models, err, want)
	}
	for caseID, want := range map[string]int{"": 2, "b": 1, "nope": 0} {
		if trials, err := st.Trials(t.Context(), "1", caseID); err != nil || len(trials) != want {
			t.Errorf("run 1 has %d trials of %q, %v, want %d", len(trials), caseID, err, want)
		}
	}
}

func TestReportedModels_ReadsNoTrialRows(t *testing.T) {
	st := openTemp(t)
	rows, err := st.db.Query("EXPLAIN QUERY PLAN" + _reportedModels)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var step string
		if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(step + "\n")
	}
	if !strings.Contains(plan.String(), "t USING COVERING INDEX idx_trials_reported") {
		t.Errorf("plan:\n%s", plan.String())
	}
}
