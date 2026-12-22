// Package store persists eval runs, trials, and baselines in SQLite and computes structured
// summaries and run-to-run diffs.
package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/tweety53/flow-eval/internal/trace"
)

const schema = `
CREATE TABLE IF NOT EXISTS runs (
	id          TEXT PRIMARY KEY,
	role        TEXT NOT NULL,
	flow_role   TEXT NOT NULL DEFAULT '',
	harness     TEXT NOT NULL,
	model       TEXT NOT NULL,
	effort      TEXT NOT NULL,
	prompt_name TEXT NOT NULL DEFAULT '',
	prompt_hash TEXT NOT NULL DEFAULT '',
	prompt_text TEXT NOT NULL DEFAULT '',
	k           INTEGER NOT NULL,
	started_at  TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT '',
	notes       TEXT NOT NULL DEFAULT '',
	case_kind   TEXT NOT NULL DEFAULT 'generic',
	launch_id   TEXT NOT NULL DEFAULT '',
	requested_cases TEXT NOT NULL DEFAULT '',
	suite_cases INTEGER NOT NULL DEFAULT 0,
	interrupted INTEGER NOT NULL DEFAULT 0,
	judge_harness TEXT NOT NULL DEFAULT '',
	judge_model   TEXT NOT NULL DEFAULT '',
	judge_effort  TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS trials (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id        TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	case_id       TEXT NOT NULL,
	trial_num     INTEGER NOT NULL,
	passed        INTEGER NOT NULL,
	score         REAL NOT NULL,
	cost_usd      REAL NOT NULL,
	wall_ms       INTEGER NOT NULL,
	input_tokens  INTEGER NOT NULL,
	output_tokens INTEGER NOT NULL,
	infra_error   INTEGER NOT NULL,
	error         TEXT NOT NULL DEFAULT '',
	summary       TEXT NOT NULL DEFAULT '',
	details_json  TEXT NOT NULL DEFAULT '',
	output        TEXT NOT NULL DEFAULT '',
	diff_patch    TEXT NOT NULL DEFAULT '',
	verify_log    TEXT NOT NULL DEFAULT '',
	judge_cost_usd      REAL NOT NULL DEFAULT 0,
	cost_includes_judge INTEGER NOT NULL DEFAULT 0,
	judge_cost_unknown  INTEGER NOT NULL DEFAULT 0,
	turns           INTEGER, -- this and the four below are NULL when not recorded
	cached_tokens   INTEGER,
	thinking_tokens INTEGER,
	model_ms        INTEGER,
	tool_ms         INTEGER,
	reported_model  TEXT NOT NULL DEFAULT '',
	UNIQUE(run_id, case_id, trial_num)
);

CREATE TABLE IF NOT EXISTS tool_calls (
	trial_id INTEGER NOT NULL REFERENCES trials(id) ON DELETE CASCADE,
	seq      INTEGER NOT NULL,
	name     TEXT NOT NULL,
	input    TEXT NOT NULL,
	output   TEXT NOT NULL,
	ms       INTEGER, -- NULL when the call did not finish
	PRIMARY KEY (trial_id, seq)
);

CREATE TABLE IF NOT EXISTS baselines (
	case_kind TEXT NOT NULL,
	role      TEXT NOT NULL,
	run_id    TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	set_at    TEXT NOT NULL,
	PRIMARY KEY (case_kind, role)
);

CREATE INDEX IF NOT EXISTS idx_runs_role_started ON runs(role, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_trials_run_case ON trials(run_id, case_id, trial_num);
`

// DefaultDiffMargin is the default score-point threshold used to classify improvements/regressions.
const DefaultDiffMargin = 2.0

// Verdicts of a diff that has nothing to compare.
const (
	VerdictNoSharedCases = "no shared cases"
	VerdictNotScored     = "not scored" // cases are shared, but none is scored in both runs
)

// ErrNotFound is returned when a requested run or baseline does not exist.
var ErrNotFound = errors.New("not found")

// _traceColumns are a trial t's trace.Totals and reported model, in the order traceFields scans them.
// Calls are counted only where the trial has a trace, so that none made differs from not recorded.
const _traceColumns = `
			t.turns, CASE WHEN t.turns IS NOT NULL THEN (SELECT COUNT(*) FROM tool_calls c WHERE c.trial_id = t.id) END,
			t.cached_tokens, t.thinking_tokens, t.model_ms, t.tool_ms, t.reported_model`

func traceFields(t *trace.Trace) []any {
	return []any{&t.Turns, &t.ToolCalls, &t.CachedTokens, &t.ThinkingTokens, &t.ModelMS, &t.ToolMS, &t.ReportedModel}
}

const runSummarySelect = `
		SELECT
			r.id, r.role, r.flow_role, r.harness, r.model, r.effort, r.prompt_name, r.prompt_hash, r.prompt_text,
			r.k, r.started_at, r.finished_at, r.notes,
			r.case_kind, r.launch_id, r.requested_cases, r.suite_cases, r.interrupted,
			r.judge_harness, r.judge_model, r.judge_effort,
			CASE WHEN b.run_id IS NOT NULL THEN 1 ELSE 0 END AS is_baseline,
			COUNT(DISTINCT t.case_id) AS cases_count,
			COUNT(t.id) AS trials_total,
			COALESCE(SUM(CASE WHEN t.infra_error = 0 THEN 1 ELSE 0 END), 0) AS valid_trials,
			COALESCE(SUM(CASE WHEN t.infra_error = 0 AND t.passed = 1 THEN 1 ELSE 0 END), 0) AS passes,
			COALESCE(SUM(CASE WHEN t.infra_error = 1 THEN 1 ELSE 0 END), 0) AS infra_errors,
			COALESCE(AVG(CASE WHEN t.infra_error = 0 THEN t.score END), 0) AS mean_score,
			COALESCE(SUM(t.cost_usd), 0) AS total_cost_usd,
			COALESCE(SUM(t.judge_cost_usd), 0) AS judge_cost_usd,
			COALESCE(MAX(t.cost_includes_judge), 0) AS cost_includes_judge,
			COALESCE(MAX(t.judge_cost_unknown), 0) AS judge_cost_unknown,
			COALESCE(AVG(CASE WHEN t.infra_error = 0 THEN t.wall_ms END), 0) AS avg_wall_ms,
			COALESCE(SUM(t.input_tokens), 0) AS total_input_tokens,
			COALESCE(SUM(t.output_tokens), 0) AS total_output_tokens,
			COALESCE(SUM(t.input_tokens + t.output_tokens), 0) AS total_tokens
		FROM runs r
		LEFT JOIN trials t ON t.run_id = r.id
		LEFT JOIN baselines b ON b.run_id = r.id
`

// Store wraps the SQLite database.
type Store struct {
	db *sql.DB
}

// Run is one evaluation run's metadata.
type Run struct {
	ID         string    `json:"id"`
	Role       string    `json:"role"`
	FlowRole   string    `json:"flow_role,omitempty"`
	Harness    string    `json:"harness"`
	Model      string    `json:"model"`
	Effort     string    `json:"effort"`
	PromptName string    `json:"prompt_name,omitempty"`
	PromptHash string    `json:"prompt_hash,omitempty"`
	PromptText string    `json:"prompt_text,omitempty"`
	K          int       `json:"k"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
	Notes      string    `json:"notes,omitempty"`

	CaseKind       string   `json:"case_kind"`                 // generic or prod
	LaunchID       string   `json:"launch_id"`                 // shared by the runs one `run` command records
	RequestedCases []string `json:"requested_cases,omitempty"` // empty on runs recorded before launches
	SuiteCases     int      `json:"suite_cases,omitzero"`      // cases the suite held at launch; 0 when not recorded
	Interrupted    bool     `json:"interrupted,omitzero"`

	// The judge that graded a review run; empty on other roles and on runs recorded before it was stored.
	JudgeHarness string `json:"judge_harness,omitempty"`
	JudgeModel   string `json:"judge_model,omitempty"`
	JudgeEffort  string `json:"judge_effort,omitempty"`
}

// Launch is the runs of one case kind that one `run` command recorded.
type Launch struct {
	ID   string
	Runs []LaunchRun
}

// LaunchRun is a run with its trials, without the trials' output, patch, details, log, and tool calls' contents.
type LaunchRun struct {
	Run
	Trials []Trial
}

// Cost is what the model under test and the judge cost. On trials recorded before the two were kept
// apart, CostIncludesJudge is set: the model's cost then holds the judge's too, and JudgeCostUSD is
// unknown rather than zero. JudgeCostUnknown is set when a judge call failed without reporting its
// price; the model's cost does not hold it. A sum is marked when any of its trials is, and its
// JudgeCostUSD then covers only the known prices.
type Cost struct {
	JudgeCostUSD      float64 `json:"judge_cost_usd,omitzero"`
	CostIncludesJudge bool    `json:"cost_includes_judge,omitzero"`
	JudgeCostUnknown  bool    `json:"judge_cost_unknown,omitzero"`
}

// Add adds o to c.
func (c *Cost) Add(o Cost) {
	c.JudgeCostUSD += o.JudgeCostUSD
	c.CostIncludesJudge = c.CostIncludesJudge || o.CostIncludesJudge
	c.JudgeCostUnknown = c.JudgeCostUnknown || o.JudgeCostUnknown
}

// ComparableCosts returns the two sides' costs on the same footing: the model's alone, or with the
// judge's added, and withJudge set, when either side recorded only the sum.
func ComparableCosts(baseUSD float64, base Cost, candUSD float64, cand Cost) (b, c float64, withJudge bool) {
	if !base.CostIncludesJudge && !cand.CostIncludesJudge {
		return baseUSD, candUSD, false
	}
	return baseUSD + base.JudgeCostUSD, candUSD + cand.JudgeCostUSD, true
}

// Trial is one recorded execution of a case within a run.
type Trial struct {
	Cost
	trace.Trace
	RunID        string  `json:"run_id"`
	CaseID       string  `json:"case_id"`
	TrialNum     int     `json:"trial_num"`
	Passed       bool    `json:"passed"`
	Score        float64 `json:"score"`
	CostUSD      float64 `json:"cost_usd"`
	WallMS       int64   `json:"wall_ms"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	InfraError   bool    `json:"infra_error"`
	Error        string  `json:"error,omitempty"`
	Summary      string  `json:"summary,omitempty"`
	DetailsJSON  string  `json:"details_json,omitempty"`
	Output       string  `json:"output,omitempty"`
	DiffPatch    string  `json:"diff_patch,omitempty"`
	VerifyLog    string  `json:"verify_log,omitempty"`
}

// RunSummary aggregates a run's trials for list views and diff headers.
type RunSummary struct {
	Run
	Cost
	IsBaseline        bool    `json:"is_baseline"`
	CasesCount        int     `json:"cases_count"`
	TrialsTotal       int     `json:"trials_total"`
	ValidTrials       int     `json:"valid_trials"`
	Passes            int     `json:"passes"`
	InfraErrors       int     `json:"infra_errors"`
	PassRate          float64 `json:"pass_rate"`
	MeanScore         float64 `json:"mean_score"`
	TotalCostUSD      float64 `json:"total_cost_usd"`
	AvgWallMS         int64   `json:"avg_wall_ms"`
	TotalInputTokens  int64   `json:"total_input_tokens"`
	TotalOutputTokens int64   `json:"total_output_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
}

// CaseSummary aggregates one case's trials inside a run.
type CaseSummary struct {
	Cost
	trace.Totals
	CaseID       string  `json:"case_id"`
	TrialsTotal  int     `json:"trials_total"`
	ValidTrials  int     `json:"valid_trials"`
	Passes       int     `json:"passes"`
	InfraErrors  int     `json:"infra_errors"`
	PassRate     float64 `json:"pass_rate"`
	MeanScore    float64 `json:"mean_score"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	AvgWallMS    int64   `json:"avg_wall_ms"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	Summary      string  `json:"summary,omitempty"`
}

// RunDetail is a run with its per-case breakdown and raw trials.
type RunDetail struct {
	Summary RunSummary    `json:"summary"`
	Totals  trace.Totals  `json:"totals"`
	Cases   []CaseSummary `json:"cases"`
	Trials  []Trial       `json:"trials"`
}

// CaseDiff compares one case between a baseline run and a candidate run. Its costs are the model's
// alone, or, when CostIncludesJudge is set, the model's and judge's together on both sides, because
// one side recorded only that sum.
type CaseDiff struct {
	CaseID            string  `json:"case_id"`
	Status            string  `json:"status"` // "improved", "regressed", "same"
	BaseScore         float64 `json:"base_score"`
	CandScore         float64 `json:"cand_score"`
	ScoreDelta        float64 `json:"score_delta"`
	BasePasses        int     `json:"base_passes"`
	BaseValid         int     `json:"base_valid"`
	CandPasses        int     `json:"cand_passes"`
	CandValid         int     `json:"cand_valid"`
	BaseCostUSD       float64 `json:"base_cost_usd"`
	CandCostUSD       float64 `json:"cand_cost_usd"`
	CostDeltaUSD      float64 `json:"cost_delta_usd"`
	CostIncludesJudge bool    `json:"cost_includes_judge,omitzero"`
	BaseAvgWallMS     int64   `json:"base_avg_wall_ms"`
	CandAvgWallMS     int64   `json:"cand_avg_wall_ms"`
	WallMSDelta       int64   `json:"wall_ms_delta"`
	BaseTokens        int64   `json:"base_tokens"`
	CandTokens        int64   `json:"cand_tokens"`
	TokensDelta       int64   `json:"tokens_delta"`
	BaseSummary       string  `json:"base_summary,omitempty"`
	CandSummary       string  `json:"cand_summary,omitempty"`
	BaseTrials        []Trial `json:"base_trials,omitempty"`
	CandTrials        []Trial `json:"cand_trials,omitempty"`
}

// RunDiff compares two runs side by side across their overlapping cases.
type RunDiff struct {
	Base              RunSummary `json:"base"`
	Cand              RunSummary `json:"cand"`
	Margin            float64    `json:"margin"`
	Verdict           string     `json:"verdict"` // "improved", "regressed", "same", or a Verdict constant
	ScoreDelta        float64    `json:"score_delta"`
	PassRateDelta     float64    `json:"pass_rate_delta"`
	CostDeltaUSD      float64    `json:"cost_delta_usd"`
	CostIncludesJudge bool       `json:"cost_includes_judge,omitzero"` // CostDeltaUSD covers the judge, as in CaseDiff
	WallMSDelta       int64      `json:"wall_ms_delta"`
	TokensDelta       int64      `json:"tokens_delta"`
	Cases             []CaseDiff `json:"cases"`
	OnlyInBase        []string   `json:"only_in_base,omitempty"`
	OnlyInCand        []string   `json:"only_in_cand,omitempty"`
}

// Open opens (or creates) the SQLite database at path and applies migrations.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	// A transaction takes the write lock at once: the migration must hold it before it reads.
	db, err := sql.Open("sqlite", path+"?_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1) // SQLite serializes writers; one pooled connection avoids SQLITE_BUSY.
	for _, pragma := range []string{
		"PRAGMA busy_timeout=5000;", // first, so the others wait for a process holding the lock
		"PRAGMA journal_mode=WAL;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("sqlite %s: %w", pragma, err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// _schemaVersion is the user_version of a database migrate has nothing to do for.
const _schemaVersion = 3

// migrate brings a database written by an earlier version to the current schema, in one transaction.
// PRAGMA user_version tells whether that is done, so an up-to-date database is only read.
func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version >= _schemaVersion {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after Commit
	runs, err := columns(tx, "runs")
	if err != nil {
		return err
	}
	for _, col := range []struct{ name, ddl string }{
		{"flow_role", `TEXT NOT NULL DEFAULT ''`},
		{"prompt_text", `TEXT NOT NULL DEFAULT ''`},
		{"case_kind", `TEXT NOT NULL DEFAULT 'generic'`},
		{"launch_id", `TEXT NOT NULL DEFAULT ''`},
		{"requested_cases", `TEXT NOT NULL DEFAULT ''`},
		{"suite_cases", `INTEGER NOT NULL DEFAULT 0`},
		{"interrupted", `INTEGER NOT NULL DEFAULT 0`},
		{"judge_harness", `TEXT NOT NULL DEFAULT ''`},
		{"judge_model", `TEXT NOT NULL DEFAULT ''`},
		{"judge_effort", `TEXT NOT NULL DEFAULT ''`},
	} {
		if !runs[col.name] {
			if _, err := tx.Exec(`ALTER TABLE runs ADD COLUMN ` + col.name + ` ` + col.ddl); err != nil {
				return err
			}
		}
	}
	if !runs["launch_id"] {
		if err := groupOldRuns(tx); err != nil {
			return err
		}
	}
	trials, err := columns(tx, "trials")
	if err != nil {
		return err
	}
	if !trials["cost_includes_judge"] {
		// Only a review that reached grading had a judge; a harness error is stored without "grade: ".
		if _, err := tx.Exec(`
			ALTER TABLE trials ADD COLUMN judge_cost_usd REAL NOT NULL DEFAULT 0;
			ALTER TABLE trials ADD COLUMN cost_includes_judge INTEGER NOT NULL DEFAULT 0;
			ALTER TABLE trials ADD COLUMN judge_cost_unknown INTEGER NOT NULL DEFAULT 0;
			UPDATE trials SET cost_includes_judge = 1
			WHERE run_id IN (SELECT id FROM runs WHERE role = 'review')
				AND (infra_error = 0 OR error LIKE 'grade: %');`); err != nil {
			return err
		}
	}
	if !trials["turns"] {
		if _, err := tx.Exec(`
			ALTER TABLE trials ADD COLUMN turns INTEGER;
			ALTER TABLE trials ADD COLUMN cached_tokens INTEGER;
			ALTER TABLE trials ADD COLUMN thinking_tokens INTEGER;
			ALTER TABLE trials ADD COLUMN model_ms INTEGER;
			ALTER TABLE trials ADD COLUMN tool_ms INTEGER;
			ALTER TABLE trials ADD COLUMN reported_model TEXT NOT NULL DEFAULT '';`); err != nil {
			return err
		}
	}
	baselines, err := columns(tx, "baselines")
	if err != nil {
		return err
	}
	if !baselines["case_kind"] {
		if _, err := tx.Exec(`
			ALTER TABLE baselines RENAME TO baselines_by_role;
			CREATE TABLE baselines (
				case_kind TEXT NOT NULL,
				role      TEXT NOT NULL,
				run_id    TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
				set_at    TEXT NOT NULL,
				PRIMARY KEY (case_kind, role)
			);
			INSERT INTO baselines (case_kind, role, run_id, set_at)
				SELECT 'generic', role, run_id, set_at FROM baselines_by_role;
			DROP TABLE baselines_by_role;`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_runs_kind_launch ON runs(case_kind, launch_id, started_at)`); err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, _schemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func columns(tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// _oldLaunchGap bounds how long after a launch's first run an old run can still belong to it.
const _oldLaunchGap = 10 * time.Minute

// groupOldRuns gives runs recorded before launches existed a launch id: runs of different suites
// with the same harness, model, effort, and flow side, started within _oldLaunchGap of the first,
// were one sitting and share that first run's id. Every other run is a launch of its own.
func groupOldRuns(tx *sql.Tx) error {
	rows, err := tx.Query(`
		SELECT id, role, harness || '|' || model || '|' || effort || '|' || (flow_role <> ''), started_at
		FROM runs ORDER BY started_at, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type open struct {
		id    string
		start time.Time
		roles map[string]bool
	}
	latest := map[string]*open{}
	launchOf := map[string]string{}
	for rows.Next() {
		var id, role, key, started string
		if err := rows.Scan(&id, &role, &key, &started); err != nil {
			return err
		}
		at, err := time.Parse(time.RFC3339Nano, started)
		if err != nil {
			return fmt.Errorf("run %s: %w", id, err)
		}
		l := latest[key]
		if l == nil || l.roles[role] || at.Sub(l.start) > _oldLaunchGap {
			l = &open{id: id, start: at, roles: map[string]bool{}}
			latest[key] = l
		}
		l.roles[role] = true
		launchOf[id] = l.id
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, launch := range launchOf {
		if _, err := tx.Exec(`UPDATE runs SET launch_id = ? WHERE id = ?`, launch, id); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error { return s.db.Close() }

// CreateRun inserts a new run row. An empty case kind is generic; an empty launch id makes the run
// a launch of its own.
func (s *Store) CreateRun(ctx context.Context, r Run) error {
	var finished string
	if !r.FinishedAt.IsZero() {
		finished = r.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (id, role, flow_role, harness, model, effort, prompt_name, prompt_hash, prompt_text, k, started_at, finished_at, notes,
			case_kind, launch_id, requested_cases, suite_cases, interrupted, judge_harness, judge_model, judge_effort)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Role, r.FlowRole, r.Harness, r.Model, r.Effort, r.PromptName, r.PromptHash, r.PromptText, r.K,
		r.StartedAt.UTC().Format(time.RFC3339Nano), finished, r.Notes,
		cmp.Or(r.CaseKind, "generic"), cmp.Or(r.LaunchID, r.ID), strings.Join(r.RequestedCases, ","), r.SuiteCases, boolInt(r.Interrupted),
		r.JudgeHarness, r.JudgeModel, r.JudgeEffort,
	)
	if err != nil {
		return fmt.Errorf("create run %s: %w", r.ID, err)
	}
	return nil
}

// FinishRun stamps finished_at on an existing run and records whether it was interrupted.
func (s *Store) FinishRun(ctx context.Context, id string, finishedAt time.Time, interrupted bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE runs SET finished_at = ?, interrupted = ? WHERE id = ?`,
		finishedAt.UTC().Format(time.RFC3339Nano), boolInt(interrupted), id)
	if err != nil {
		return fmt.Errorf("finish run %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("finish run %s: %w", id, ErrNotFound)
	}
	return nil
}

// RecordTrial inserts or replaces a trial and its tool calls.
func (s *Store) RecordTrial(ctx context.Context, t Trial) error {
	if err := s.recordTrial(ctx, t); err != nil {
		return fmt.Errorf("record trial %s/%s#%d: %w", t.RunID, t.CaseID, t.TrialNum, err)
	}
	return nil
}

func (s *Store) recordTrial(ctx context.Context, t Trial) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after Commit
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO trials (
			run_id, case_id, trial_num, passed, score, cost_usd, wall_ms,
			input_tokens, output_tokens, infra_error, error, summary,
			details_json, output, diff_patch, verify_log, judge_cost_usd, cost_includes_judge, judge_cost_unknown,
			turns, cached_tokens, thinking_tokens, model_ms, tool_ms, reported_model
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id, case_id, trial_num) DO UPDATE SET
			passed = excluded.passed,
			score = excluded.score,
			cost_usd = excluded.cost_usd,
			wall_ms = excluded.wall_ms,
			input_tokens = excluded.input_tokens,
			output_tokens = excluded.output_tokens,
			infra_error = excluded.infra_error,
			error = excluded.error,
			summary = excluded.summary,
			details_json = excluded.details_json,
			output = excluded.output,
			diff_patch = excluded.diff_patch,
			verify_log = excluded.verify_log,
			judge_cost_usd = excluded.judge_cost_usd,
			cost_includes_judge = excluded.cost_includes_judge,
			judge_cost_unknown = excluded.judge_cost_unknown,
			turns = excluded.turns,
			cached_tokens = excluded.cached_tokens,
			thinking_tokens = excluded.thinking_tokens,
			model_ms = excluded.model_ms,
			tool_ms = excluded.tool_ms,
			reported_model = excluded.reported_model
		RETURNING id`,
		t.RunID, t.CaseID, t.TrialNum, boolInt(t.Passed), t.Score, t.CostUSD, t.WallMS,
		t.InputTokens, t.OutputTokens, boolInt(t.InfraError), t.Error, t.Summary,
		t.DetailsJSON, t.Output, t.DiffPatch, t.VerifyLog, t.JudgeCostUSD, boolInt(t.CostIncludesJudge), boolInt(t.JudgeCostUnknown),
		t.Turns, t.CachedTokens, t.ThinkingTokens, t.ModelMS, t.ToolMS, t.ReportedModel,
	).Scan(&id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tool_calls WHERE trial_id = ?`, id); err != nil {
		return err
	}
	for i, c := range t.Calls {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tool_calls (trial_id, seq, name, input, output, ms) VALUES (?, ?, ?, ?, ?, ?)`,
			id, i+1, c.Name, c.Input, c.Output, c.MS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RunFilter selects runs; an empty field does not filter. Limit defaults to 100.
type RunFilter struct {
	Kind     string
	Role     string
	LaunchID string
	Limit    int
}

// ListRuns returns the selected runs' aggregated summaries, newest first.
func (s *Store) ListRuns(ctx context.Context, f RunFilter) ([]RunSummary, error) {
	if f.Limit <= 0 {
		f.Limit = 100
	}
	rows, err := s.db.QueryContext(ctx, runSummarySelect+`
		WHERE (? = '' OR r.case_kind = ?) AND (? = '' OR r.role = ?) AND (? = '' OR r.launch_id = ?)
		GROUP BY r.id ORDER BY r.started_at DESC, r.id DESC LIMIT ?`,
		f.Kind, f.Kind, f.Role, f.Role, f.LaunchID, f.LaunchID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()

	var out []RunSummary
	for rows.Next() {
		rs, err := scanRunSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rs)
	}
	return out, rows.Err()
}

// History returns the latest limit launches of a case kind, oldest first, each with its runs in
// start order and their trials.
func (s *Store) History(ctx context.Context, kind string, limit int) ([]Launch, error) {
	const latest = `
		SELECT launch_id, MIN(started_at) AS launched FROM runs WHERE case_kind = ?1
		GROUP BY launch_id ORDER BY launched DESC, launch_id DESC LIMIT ?2`
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.role, r.flow_role, r.harness, r.model, r.effort, r.prompt_name, r.k, r.started_at, r.finished_at,
			r.case_kind, r.launch_id, r.requested_cases, r.suite_cases, r.interrupted
		FROM runs r JOIN (`+latest+`) l ON l.launch_id = r.launch_id
		WHERE r.case_kind = ?1
		ORDER BY l.launched, r.launch_id, r.started_at, r.rowid`, kind, limit)
	if err != nil {
		return nil, fmt.Errorf("history runs: %w", err)
	}
	defer rows.Close()
	var out []Launch
	at := map[string][2]int{} // run id -> launch and run index
	for rows.Next() {
		var r Run
		var started, finished, requested string
		if err := rows.Scan(&r.ID, &r.Role, &r.FlowRole, &r.Harness, &r.Model, &r.Effort, &r.PromptName, &r.K, &started, &finished,
			&r.CaseKind, &r.LaunchID, &requested, &r.SuiteCases, &r.Interrupted); err != nil {
			return nil, fmt.Errorf("history runs: %w", err)
		}
		r.setStored(started, finished, requested)
		if len(out) == 0 || out[len(out)-1].ID != r.LaunchID {
			out = append(out, Launch{ID: r.LaunchID})
		}
		l := &out[len(out)-1]
		at[r.ID] = [2]int{len(out) - 1, len(l.Runs)}
		l.Runs = append(l.Runs, LaunchRun{Run: r})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history runs: %w", err)
	}

	tRows, err := s.db.QueryContext(ctx, `
		SELECT t.run_id, t.case_id, t.trial_num, t.passed, t.score, t.cost_usd, t.wall_ms, t.infra_error, t.error, t.summary,
			t.judge_cost_usd, t.cost_includes_judge, t.judge_cost_unknown,`+_traceColumns+`
		FROM trials t JOIN runs r ON r.id = t.run_id JOIN (`+latest+`) l ON l.launch_id = r.launch_id
		WHERE r.case_kind = ?1
		ORDER BY t.run_id, t.case_id, t.trial_num`, kind, limit)
	if err != nil {
		return nil, fmt.Errorf("history trials: %w", err)
	}
	defer tRows.Close()
	for tRows.Next() {
		var t Trial
		if err := tRows.Scan(append([]any{&t.RunID, &t.CaseID, &t.TrialNum, &t.Passed, &t.Score, &t.CostUSD, &t.WallMS,
			&t.InfraError, &t.Error, &t.Summary, &t.JudgeCostUSD, &t.CostIncludesJudge, &t.JudgeCostUnknown}, traceFields(&t.Trace)...)...); err != nil {
			return nil, fmt.Errorf("history trials: %w", err)
		}
		if i, ok := at[t.RunID]; ok { // a run recorded between the two queries has no place yet
			run := &out[i[0]].Runs[i[1]]
			run.Trials = append(run.Trials, t)
		}
	}
	if err := tRows.Err(); err != nil {
		return nil, fmt.Errorf("history trials: %w", err)
	}
	return out, nil
}

// Model is a model at an effort level.
type Model struct {
	Name   string
	Effort string
}

// Models lists every model that has a run, in order of its first one.
func (s *Store) Models(ctx context.Context) ([]Model, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT model, effort FROM runs GROUP BY model, effort ORDER BY MIN(started_at), MIN(id)`)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	defer rows.Close()
	var out []Model
	for rows.Next() {
		var m Model
		if err := rows.Scan(&m.Name, &m.Effort); err != nil {
			return nil, fmt.Errorf("list models: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// setStored fills the fields SQLite holds as text.
func (r *Run) setStored(started, finished, requested string) {
	r.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
	if finished != "" {
		r.FinishedAt, _ = time.Parse(time.RFC3339Nano, finished)
	}
	if requested != "" {
		r.RequestedCases = strings.Split(requested, ",")
	}
}

// GetRun returns the full run summary, per-case aggregates, and every trial.
func (s *Store) GetRun(ctx context.Context, id string) (RunDetail, error) {
	row := s.db.QueryRowContext(ctx, runSummarySelect+` WHERE r.id = ? GROUP BY r.id`, id)
	sum, err := scanRunSummary(row)
	if errors.Is(err, sql.ErrNoRows) {
		return RunDetail{}, fmt.Errorf("run %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return RunDetail{}, fmt.Errorf("get run %s: %w", id, err)
	}

	tRows, err := s.db.QueryContext(ctx, `
		SELECT
			run_id, case_id, trial_num, passed, score, cost_usd, wall_ms,
			input_tokens, output_tokens, infra_error, error, summary,
			details_json, output, diff_patch, verify_log, judge_cost_usd, cost_includes_judge, judge_cost_unknown,`+_traceColumns+`
		FROM trials t
		WHERE run_id = ?
		ORDER BY case_id ASC, trial_num ASC`, id)
	if err != nil {
		return RunDetail{}, fmt.Errorf("get trials %s: %w", id, err)
	}
	defer tRows.Close()

	var trials []Trial
	for tRows.Next() {
		var t Trial
		var passed, infra int
		if err := tRows.Scan(append([]any{
			&t.RunID, &t.CaseID, &t.TrialNum, &passed, &t.Score, &t.CostUSD, &t.WallMS,
			&t.InputTokens, &t.OutputTokens, &infra, &t.Error, &t.Summary,
			&t.DetailsJSON, &t.Output, &t.DiffPatch, &t.VerifyLog, &t.JudgeCostUSD, &t.CostIncludesJudge, &t.JudgeCostUnknown,
		}, traceFields(&t.Trace)...)...); err != nil {
			return RunDetail{}, err
		}
		t.Passed = passed != 0
		t.InfraError = infra != 0
		trials = append(trials, t)
	}
	if err := tRows.Err(); err != nil {
		return RunDetail{}, err
	}

	if err := s.loadCalls(ctx, id, trials); err != nil {
		return RunDetail{}, fmt.Errorf("get tool calls %s: %w", id, err)
	}

	return RunDetail{
		Summary: sum,
		Totals:  sumTotals(trials),
		Cases:   aggregateCases(trials),
		Trials:  trials,
	}, nil
}

// loadCalls fills in the tool calls of a run's trials.
func (s *Store) loadCalls(ctx context.Context, runID string, trials []Trial) error {
	type key struct {
		caseID string
		num    int
	}
	at := make(map[key]*Trial, len(trials))
	for i, t := range trials {
		at[key{t.CaseID, t.TrialNum}] = &trials[i]
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.case_id, t.trial_num, c.name, c.input, c.output, c.ms
		FROM tool_calls c JOIN trials t ON t.id = c.trial_id
		WHERE t.run_id = ? ORDER BY c.trial_id, c.seq`, runID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k key
		var c trace.Call
		if err := rows.Scan(&k.caseID, &k.num, &c.Name, &c.Input, &c.Output, &c.MS); err != nil {
			return err
		}
		if t := at[k]; t != nil { // a trial recorded since the trials were read has no place yet
			t.Calls = append(t.Calls, c)
		}
	}
	return rows.Err()
}

func sumTotals(trials []Trial) trace.Totals {
	all := make([]trace.Totals, len(trials))
	for i, t := range trials {
		all[i] = t.Totals
	}
	return trace.Sum(all)
}

// DeleteRun removes a run and cascades to its trials and baseline pointer.
func (s *Store) DeleteRun(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete run %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("delete run %s: %w", id, ErrNotFound)
	}
	return nil
}

// SetBaseline makes the run the baseline of its case kind and role, and returns both.
func (s *Store) SetBaseline(ctx context.Context, runID string, now time.Time) (string, error) {
	var kind, role string
	err := s.db.QueryRowContext(ctx, `SELECT case_kind, role FROM runs WHERE id = ?`, runID).Scan(&kind, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("run %s: %w", runID, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("lookup run %s: %w", runID, err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO baselines (case_kind, role, run_id, set_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(case_kind, role) DO UPDATE SET run_id = excluded.run_id, set_at = excluded.set_at`,
		kind, role, runID, now.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return "", fmt.Errorf("set baseline %s %s=%s: %w", kind, role, runID, err)
	}
	return kind + " " + role, nil
}

// GetBaseline returns the baseline run ID for a case kind and role.
func (s *Store) GetBaseline(ctx context.Context, kind, role string) (string, error) {
	var runID string
	err := s.db.QueryRowContext(ctx, `SELECT run_id FROM baselines WHERE case_kind = ? AND role = ?`, kind, role).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%s baseline for %s: %w", kind, role, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("get %s baseline %s: %w", kind, role, err)
	}
	return runID, nil
}

// DiffRuns compares candID against baseID across their intersecting cases.
// Negative margin defaults to DefaultDiffMargin; explicit 0 is honored.
func (s *Store) DiffRuns(ctx context.Context, baseID, candID string, margin float64) (RunDiff, error) {
	if margin < 0 {
		margin = DefaultDiffMargin
	}
	base, err := s.GetRun(ctx, baseID)
	if err != nil {
		return RunDiff{}, err
	}
	cand, err := s.GetRun(ctx, candID)
	if err != nil {
		return RunDiff{}, err
	}
	if base.Summary.Role != cand.Summary.Role {
		return RunDiff{}, fmt.Errorf("cannot diff %s (%s) with %s (%s): roles differ",
			baseID, base.Summary.Role, candID, cand.Summary.Role)
	}
	if base.Summary.CaseKind != cand.Summary.CaseKind {
		return RunDiff{}, fmt.Errorf("cannot diff %s (%s) with %s (%s): case kinds differ",
			baseID, base.Summary.CaseKind, candID, cand.Summary.CaseKind)
	}

	baseCases := make(map[string]CaseSummary, len(base.Cases))
	for _, c := range base.Cases {
		baseCases[c.CaseID] = c
	}
	candCases := make(map[string]CaseSummary, len(cand.Cases))
	for _, c := range cand.Cases {
		candCases[c.CaseID] = c
	}
	baseTrials := groupTrials(base.Trials)
	candTrials := groupTrials(cand.Trials)

	var diff RunDiff
	diff.Base = base.Summary
	diff.Cand = cand.Summary
	diff.Margin = margin

	var sharedBaseScore, sharedCandScore float64
	var sharedBasePasses, sharedBaseValid, sharedCandPasses, sharedCandValid int
	var sharedBaseCost, sharedCandCost float64
	var sharedBaseJudge, sharedCandJudge Cost
	var sharedBaseWall, sharedCandWall int64
	var sharedBaseTokens, sharedCandTokens int64
	var comparableCases int

	for id, bc := range baseCases {
		cc, ok := candCases[id]
		if !ok {
			diff.OnlyInBase = append(diff.OnlyInBase, id)
			continue
		}
		var scoreDelta float64
		status := "same"
		if bc.ValidTrials == 0 || cc.ValidTrials == 0 {
			status = "infra"
		} else {
			scoreDelta = cc.MeanScore - bc.MeanScore
			switch {
			case scoreDelta < -margin || (bc.Passes > 0 && cc.Passes == 0 && scoreDelta <= 0):
				status = "regressed"
			case scoreDelta > margin || (bc.Passes == 0 && cc.Passes > 0 && scoreDelta >= 0):
				status = "improved"
			}
			comparableCases++
			sharedBaseScore += bc.MeanScore
			sharedCandScore += cc.MeanScore
			sharedBasePasses += bc.Passes
			sharedBaseValid += bc.ValidTrials
			sharedCandPasses += cc.Passes
			sharedCandValid += cc.ValidTrials
			sharedBaseCost += bc.TotalCostUSD
			sharedCandCost += cc.TotalCostUSD
			sharedBaseJudge.Add(bc.Cost)
			sharedCandJudge.Add(cc.Cost)
			sharedBaseWall += bc.AvgWallMS
			sharedCandWall += cc.AvgWallMS
			sharedBaseTokens += bc.TotalTokens
			sharedCandTokens += cc.TotalTokens
		}
		baseUSD, candUSD, withJudge := ComparableCosts(bc.TotalCostUSD, bc.Cost, cc.TotalCostUSD, cc.Cost)
		diff.Cases = append(diff.Cases, CaseDiff{
			CaseID:            id,
			Status:            status,
			BaseScore:         bc.MeanScore,
			CandScore:         cc.MeanScore,
			ScoreDelta:        scoreDelta,
			BasePasses:        bc.Passes,
			BaseValid:         bc.ValidTrials,
			CandPasses:        cc.Passes,
			CandValid:         cc.ValidTrials,
			BaseCostUSD:       baseUSD,
			CandCostUSD:       candUSD,
			CostDeltaUSD:      candUSD - baseUSD,
			CostIncludesJudge: withJudge,
			BaseAvgWallMS:     bc.AvgWallMS,
			CandAvgWallMS:     cc.AvgWallMS,
			WallMSDelta:       cc.AvgWallMS - bc.AvgWallMS,
			BaseTokens:        bc.TotalTokens,
			CandTokens:        cc.TotalTokens,
			TokensDelta:       cc.TotalTokens - bc.TotalTokens,
			BaseSummary:       bc.Summary,
			CandSummary:       cc.Summary,
			BaseTrials:        baseTrials[id],
			CandTrials:        candTrials[id],
		})
	}
	for id := range candCases {
		if _, ok := baseCases[id]; !ok {
			diff.OnlyInCand = append(diff.OnlyInCand, id)
		}
	}
	slices.Sort(diff.OnlyInBase)
	slices.Sort(diff.OnlyInCand)
	slices.SortFunc(diff.Cases, func(a, b CaseDiff) int {
		return cmp.Or(statusRank(a.Status)-statusRank(b.Status), cmp.Compare(a.CaseID, b.CaseID))
	})

	if comparableCases > 0 {
		diff.ScoreDelta = (sharedCandScore - sharedBaseScore) / float64(comparableCases)
		baseUSD, candUSD, withJudge := ComparableCosts(sharedBaseCost, sharedBaseJudge, sharedCandCost, sharedCandJudge)
		diff.CostDeltaUSD, diff.CostIncludesJudge = candUSD-baseUSD, withJudge
		diff.WallMSDelta = (sharedCandWall - sharedBaseWall) / int64(comparableCases)
		diff.TokensDelta = sharedCandTokens - sharedBaseTokens
		var baseRate, candRate float64
		if sharedBaseValid > 0 {
			baseRate = float64(sharedBasePasses) / float64(sharedBaseValid)
		}
		if sharedCandValid > 0 {
			candRate = float64(sharedCandPasses) / float64(sharedCandValid)
		}
		diff.PassRateDelta = candRate - baseRate
	}

	hasRegression := slices.ContainsFunc(diff.Cases, func(c CaseDiff) bool { return c.Status == "regressed" })
	switch {
	case len(diff.Cases) == 0:
		diff.Verdict = VerdictNoSharedCases
	case comparableCases == 0:
		diff.Verdict = VerdictNotScored
	case diff.ScoreDelta < -margin || hasRegression:
		diff.Verdict = "regressed"
	case diff.ScoreDelta > margin:
		diff.Verdict = "improved"
	default:
		diff.Verdict = "same"
	}
	return diff, nil
}

func statusRank(s string) int {
	switch s {
	case "regressed":
		return 0
	case "infra":
		return 1
	case "improved":
		return 2
	default:
		return 3
	}
}

func aggregateCases(trials []Trial) []CaseSummary {
	grouped := groupTrials(trials)
	out := make([]CaseSummary, 0, len(grouped))
	for caseID, ts := range grouped {
		cs := CaseSummary{CaseID: caseID, TrialsTotal: len(ts), Totals: sumTotals(ts)}
		var scoreSum float64
		var wallSum int64
		for _, t := range ts {
			cs.TotalCostUSD += t.CostUSD
			cs.Cost.Add(t.Cost)
			cs.InputTokens += t.InputTokens
			cs.OutputTokens += t.OutputTokens
			cs.TotalTokens += t.InputTokens + t.OutputTokens
			if t.InfraError {
				cs.InfraErrors++
				continue
			}
			cs.ValidTrials++
			scoreSum += t.Score
			wallSum += t.WallMS
			if t.Passed {
				cs.Passes++
			}
			if cs.Summary == "" && t.Summary != "" {
				cs.Summary = t.Summary
			} else if !t.Passed && t.Error != "" && cs.Summary == "" {
				cs.Summary = t.Error
			}
		}
		if cs.ValidTrials > 0 {
			cs.PassRate = float64(cs.Passes) / float64(cs.ValidTrials)
			cs.MeanScore = scoreSum / float64(cs.ValidTrials)
			cs.AvgWallMS = wallSum / int64(cs.ValidTrials)
		}
		out = append(out, cs)
	}
	slices.SortFunc(out, func(a, b CaseSummary) int { return cmp.Compare(a.CaseID, b.CaseID) })
	return out
}

func groupTrials(trials []Trial) map[string][]Trial {
	m := map[string][]Trial{}
	for _, t := range trials {
		m[t.CaseID] = append(m[t.CaseID], t)
	}
	return m
}

type scanner interface {
	Scan(dest ...any) error
}

func scanRunSummary(sc scanner) (RunSummary, error) {
	var rs RunSummary
	var started, finished, requested string
	var isBase int
	var avgWall float64
	err := sc.Scan(
		&rs.ID, &rs.Role, &rs.FlowRole, &rs.Harness, &rs.Model, &rs.Effort, &rs.PromptName, &rs.PromptHash, &rs.PromptText,
		&rs.K, &started, &finished, &rs.Notes,
		&rs.CaseKind, &rs.LaunchID, &requested, &rs.SuiteCases, &rs.Interrupted,
		&rs.JudgeHarness, &rs.JudgeModel, &rs.JudgeEffort,
		&isBase, &rs.CasesCount, &rs.TrialsTotal, &rs.ValidTrials, &rs.Passes,
		&rs.InfraErrors, &rs.MeanScore, &rs.TotalCostUSD, &rs.JudgeCostUSD, &rs.CostIncludesJudge, &rs.JudgeCostUnknown, &avgWall,
		&rs.TotalInputTokens, &rs.TotalOutputTokens, &rs.TotalTokens,
	)
	if err != nil {
		return RunSummary{}, err
	}
	rs.IsBaseline = isBase != 0
	rs.AvgWallMS = int64(math.Round(avgWall))
	if rs.ValidTrials > 0 {
		rs.PassRate = float64(rs.Passes) / float64(rs.ValidTrials)
	}
	rs.setStored(started, finished, requested)
	return rs, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
