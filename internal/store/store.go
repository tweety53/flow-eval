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
	"time"

	_ "modernc.org/sqlite"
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
	notes       TEXT NOT NULL DEFAULT ''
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
	UNIQUE(run_id, case_id, trial_num)
);

CREATE TABLE IF NOT EXISTS baselines (
	role   TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	set_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_runs_role_started ON runs(role, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_trials_run_case ON trials(run_id, case_id, trial_num);
`

// DefaultDiffMargin is the default score-point threshold used to classify improvements/regressions.
const DefaultDiffMargin = 2.0

// ErrNotFound is returned when a requested run or baseline does not exist.
var ErrNotFound = errors.New("not found")

const runSummarySelect = `
		SELECT
			r.id, r.role, r.flow_role, r.harness, r.model, r.effort, r.prompt_name, r.prompt_hash, r.prompt_text,
			r.k, r.started_at, r.finished_at, r.notes,
			CASE WHEN b.run_id IS NOT NULL THEN 1 ELSE 0 END AS is_baseline,
			COUNT(DISTINCT t.case_id) AS cases_count,
			COUNT(t.id) AS trials_total,
			COALESCE(SUM(CASE WHEN t.infra_error = 0 THEN 1 ELSE 0 END), 0) AS valid_trials,
			COALESCE(SUM(CASE WHEN t.infra_error = 0 AND t.passed = 1 THEN 1 ELSE 0 END), 0) AS passes,
			COALESCE(SUM(CASE WHEN t.infra_error = 1 THEN 1 ELSE 0 END), 0) AS infra_errors,
			COALESCE(AVG(CASE WHEN t.infra_error = 0 THEN t.score END), 0) AS mean_score,
			COALESCE(SUM(t.cost_usd), 0) AS total_cost_usd,
			COALESCE(AVG(CASE WHEN t.infra_error = 0 THEN t.wall_ms END), 0) AS avg_wall_ms,
			COALESCE(SUM(t.input_tokens), 0) AS total_input_tokens,
			COALESCE(SUM(t.output_tokens), 0) AS total_output_tokens,
			COALESCE(SUM(t.input_tokens + t.output_tokens), 0) AS total_tokens
		FROM runs r
		LEFT JOIN trials t ON t.run_id = r.id
		LEFT JOIN baselines b ON b.role = r.role AND b.run_id = r.id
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
}

// Trial is one recorded execution of a case within a run.
type Trial struct {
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
	Cases   []CaseSummary `json:"cases"`
	Trials  []Trial       `json:"trials"`
}

// CaseDiff compares one case between a baseline run and a candidate run.
type CaseDiff struct {
	CaseID        string  `json:"case_id"`
	Status        string  `json:"status"` // "improved", "regressed", "same"
	BaseScore     float64 `json:"base_score"`
	CandScore     float64 `json:"cand_score"`
	ScoreDelta    float64 `json:"score_delta"`
	BasePasses    int     `json:"base_passes"`
	BaseValid     int     `json:"base_valid"`
	CandPasses    int     `json:"cand_passes"`
	CandValid     int     `json:"cand_valid"`
	BaseCostUSD   float64 `json:"base_cost_usd"`
	CandCostUSD   float64 `json:"cand_cost_usd"`
	CostDeltaUSD  float64 `json:"cost_delta_usd"`
	BaseAvgWallMS int64   `json:"base_avg_wall_ms"`
	CandAvgWallMS int64   `json:"cand_avg_wall_ms"`
	WallMSDelta   int64   `json:"wall_ms_delta"`
	BaseTokens    int64   `json:"base_tokens"`
	CandTokens    int64   `json:"cand_tokens"`
	TokensDelta   int64   `json:"tokens_delta"`
	BaseSummary   string  `json:"base_summary,omitempty"`
	CandSummary   string  `json:"cand_summary,omitempty"`
	BaseTrials    []Trial `json:"base_trials,omitempty"`
	CandTrials    []Trial `json:"cand_trials,omitempty"`
}

// RunDiff compares two runs side by side across their overlapping cases.
type RunDiff struct {
	Base          RunSummary `json:"base"`
	Cand          RunSummary `json:"cand"`
	Margin        float64    `json:"margin"`
	Verdict       string     `json:"verdict"` // "improved", "regressed", "same"
	ScoreDelta    float64    `json:"score_delta"`
	PassRateDelta float64    `json:"pass_rate_delta"`
	CostDeltaUSD  float64    `json:"cost_delta_usd"`
	WallMSDelta   int64      `json:"wall_ms_delta"`
	TokensDelta   int64      `json:"tokens_delta"`
	Cases         []CaseDiff `json:"cases"`
	OnlyInBase    []string   `json:"only_in_base,omitempty"`
	OnlyInCand    []string   `json:"only_in_cand,omitempty"`
}

// Open opens (or creates) the SQLite database at path and applies migrations.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1) // SQLite serializes writers; one pooled connection avoids SQLITE_BUSY.
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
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
	if err := migrateRunsColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate runs columns: %w", err)
	}
	return &Store{db: db}, nil
}

func migrateRunsColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(runs)`)
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		existing[name] = true
	}
	rows.Close()
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"flow_role", `ALTER TABLE runs ADD COLUMN flow_role TEXT NOT NULL DEFAULT ''`},
		{"prompt_text", `ALTER TABLE runs ADD COLUMN prompt_text TEXT NOT NULL DEFAULT ''`},
	} {
		if !existing[col.name] {
			if _, err := db.Exec(col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error { return s.db.Close() }

// CreateRun inserts a new run row.
func (s *Store) CreateRun(ctx context.Context, r Run) error {
	var finished string
	if !r.FinishedAt.IsZero() {
		finished = r.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (id, role, flow_role, harness, model, effort, prompt_name, prompt_hash, prompt_text, k, started_at, finished_at, notes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Role, r.FlowRole, r.Harness, r.Model, r.Effort, r.PromptName, r.PromptHash, r.PromptText, r.K,
		r.StartedAt.UTC().Format(time.RFC3339Nano), finished, r.Notes,
	)
	if err != nil {
		return fmt.Errorf("create run %s: %w", r.ID, err)
	}
	return nil
}

// FinishRun stamps finished_at on an existing run.
func (s *Store) FinishRun(ctx context.Context, id string, finishedAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE runs SET finished_at = ? WHERE id = ?`,
		finishedAt.UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return fmt.Errorf("finish run %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("finish run %s: %w", id, ErrNotFound)
	}
	return nil
}

// RecordTrial inserts or replaces a trial row.
func (s *Store) RecordTrial(ctx context.Context, t Trial) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO trials (
			run_id, case_id, trial_num, passed, score, cost_usd, wall_ms,
			input_tokens, output_tokens, infra_error, error, summary,
			details_json, output, diff_patch, verify_log
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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
			verify_log = excluded.verify_log`,
		t.RunID, t.CaseID, t.TrialNum, boolInt(t.Passed), t.Score, t.CostUSD, t.WallMS,
		t.InputTokens, t.OutputTokens, boolInt(t.InfraError), t.Error, t.Summary,
		t.DetailsJSON, t.Output, t.DiffPatch, t.VerifyLog,
	)
	if err != nil {
		return fmt.Errorf("record trial %s/%s#%d: %w", t.RunID, t.CaseID, t.TrialNum, err)
	}
	return nil
}

// ListRuns returns aggregated run summaries newest-first, optionally filtered by role.
func (s *Store) ListRuns(ctx context.Context, role string, limit int) ([]RunSummary, error) {
	if limit <= 0 {
		limit = 100
	}
	query := runSummarySelect
	var args []any
	if role != "" {
		query += " WHERE r.role = ?"
		args = append(args, role)
	}
	query += " GROUP BY r.id ORDER BY r.started_at DESC, r.id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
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
			details_json, output, diff_patch, verify_log
		FROM trials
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
		if err := tRows.Scan(
			&t.RunID, &t.CaseID, &t.TrialNum, &passed, &t.Score, &t.CostUSD, &t.WallMS,
			&t.InputTokens, &t.OutputTokens, &infra, &t.Error, &t.Summary,
			&t.DetailsJSON, &t.Output, &t.DiffPatch, &t.VerifyLog,
		); err != nil {
			return RunDetail{}, err
		}
		t.Passed = passed != 0
		t.InfraError = infra != 0
		trials = append(trials, t)
	}
	if err := tRows.Err(); err != nil {
		return RunDetail{}, err
	}

	return RunDetail{
		Summary: sum,
		Cases:   aggregateCases(trials),
		Trials:  trials,
	}, nil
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

// SetBaseline sets the baseline run for the run's role.
func (s *Store) SetBaseline(ctx context.Context, runID string, now time.Time) (string, error) {
	var role string
	err := s.db.QueryRowContext(ctx, `SELECT role FROM runs WHERE id = ?`, runID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("run %s: %w", runID, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("lookup run %s: %w", runID, err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO baselines (role, run_id, set_at) VALUES (?, ?, ?)
		ON CONFLICT(role) DO UPDATE SET run_id = excluded.run_id, set_at = excluded.set_at`,
		role, runID, now.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return "", fmt.Errorf("set baseline %s=%s: %w", role, runID, err)
	}
	return role, nil
}

// GetBaseline returns the baseline run ID for role.
func (s *Store) GetBaseline(ctx context.Context, role string) (string, error) {
	var runID string
	err := s.db.QueryRowContext(ctx, `SELECT run_id FROM baselines WHERE role = ?`, role).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("baseline for %s: %w", role, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("get baseline %s: %w", role, err)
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
			sharedBaseWall += bc.AvgWallMS
			sharedCandWall += cc.AvgWallMS
			sharedBaseTokens += bc.TotalTokens
			sharedCandTokens += cc.TotalTokens
		}
		diff.Cases = append(diff.Cases, CaseDiff{
			CaseID:        id,
			Status:        status,
			BaseScore:     bc.MeanScore,
			CandScore:     cc.MeanScore,
			ScoreDelta:    scoreDelta,
			BasePasses:    bc.Passes,
			BaseValid:     bc.ValidTrials,
			CandPasses:    cc.Passes,
			CandValid:     cc.ValidTrials,
			BaseCostUSD:   bc.TotalCostUSD,
			CandCostUSD:   cc.TotalCostUSD,
			CostDeltaUSD:  cc.TotalCostUSD - bc.TotalCostUSD,
			BaseAvgWallMS: bc.AvgWallMS,
			CandAvgWallMS: cc.AvgWallMS,
			WallMSDelta:   cc.AvgWallMS - bc.AvgWallMS,
			BaseTokens:    bc.TotalTokens,
			CandTokens:    cc.TotalTokens,
			TokensDelta:   cc.TotalTokens - bc.TotalTokens,
			BaseSummary:   bc.Summary,
			CandSummary:   cc.Summary,
			BaseTrials:    baseTrials[id],
			CandTrials:    candTrials[id],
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
		diff.CostDeltaUSD = sharedCandCost - sharedBaseCost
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
		cs := CaseSummary{CaseID: caseID, TrialsTotal: len(ts)}
		var scoreSum float64
		var wallSum int64
		for _, t := range ts {
			cs.TotalCostUSD += t.CostUSD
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
	var started, finished string
	var isBase int
	var avgWall float64
	err := sc.Scan(
		&rs.ID, &rs.Role, &rs.FlowRole, &rs.Harness, &rs.Model, &rs.Effort, &rs.PromptName, &rs.PromptHash, &rs.PromptText,
		&rs.K, &started, &finished, &rs.Notes,
		&isBase, &rs.CasesCount, &rs.TrialsTotal, &rs.ValidTrials, &rs.Passes,
		&rs.InfraErrors, &rs.MeanScore, &rs.TotalCostUSD, &avgWall,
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
	rs.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
	if finished != "" {
		rs.FinishedAt, _ = time.Parse(time.RFC3339Nano, finished)
	}
	return rs, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
