package run

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/store"
)

// DefaultJudge grades new runs unless told otherwise, and regrades the runs that name no judge.
var DefaultJudge = grade.JudgeIdentity{Harness: "claude", Model: "sonnet", Effort: "low"}

// RegradeConfig configures the regrading of stored runs.
type RegradeConfig struct {
	Store    *store.Store
	Cases    []cases.Case // the current cases, of any kind and role
	Parallel int
	Timeout  time.Duration // of one judge call
	NewJudge func(grade.JudgeIdentity) (grade.Judge, error)
	// OnTrial gets each trial tried: as regraded, or as it was along with why it could not be.
	// Calls do not overlap.
	OnTrial func(store.Trial, error)
}

// RegradeResult counts a run's trials by what regrading did with them.
type RegradeResult struct {
	Regraded int
	Failed   int // kept their old grade
	Skipped  int // never scored, so left alone
}

// Regrade grades the stored output of r's scored trials again, against the current cases and with the
// judge r names, and replaces their grades in place. A trial that cannot be graded keeps its old grade
// and is counted as failed. The error is for what ends the regrading: a cancelled ctx, the store, or a
// run no judge grades.
func Regrade(ctx context.Context, cfg RegradeConfig, r store.Run) (RegradeResult, error) {
	var res RegradeResult
	if r.Role != "review" && r.Role != "visual" {
		return res, fmt.Errorf("run %s: no judge grades %s runs", r.ID, r.Role)
	}
	if r.JudgeHarness == "" {
		r.JudgeHarness, r.JudgeModel, r.JudgeEffort = DefaultJudge.Harness, DefaultJudge.Model, DefaultJudge.Effort
	}
	judge, err := cfg.NewJudge(grade.JudgeIdentity{Harness: r.JudgeHarness, Model: r.JudgeModel, Effort: r.JudgeEffort})
	if err != nil {
		return res, fmt.Errorf("run %s: judge: %w", r.ID, err)
	}
	trials, err := cfg.Store.Trials(ctx, r.ID, "")
	if err != nil {
		return res, err
	}
	byID := map[string]cases.Case{}
	for _, c := range cfg.Cases {
		if c.Kind == r.CaseKind && c.Role == r.Role {
			byID[c.ID] = c
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}

	starting, stop := context.WithCancel(ctx) // stopped when a grade cannot be stored
	defer stop()
	sem := make(chan struct{}, max(cfg.Parallel, 1))
	var wg sync.WaitGroup
	var mu sync.Mutex // guards res, storeErr and calls of OnTrial
	var storeErr error

	for _, t := range trials {
		if t.InfraError {
			mu.Lock()
			res.Skipped++
			mu.Unlock()
			continue
		}
		sem <- struct{}{} // freed soon after a cancellation, which ends the judge calls
		if starting.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			graded, gradeErr := regradeTrial(ctx, cfg.Timeout, byID, t, judge)
			var recErr error
			if gradeErr == nil {
				if recErr = cfg.Store.UpdateGrade(context.WithoutCancel(ctx), r, graded); recErr != nil {
					stop()
				}
			}

			mu.Lock()
			defer mu.Unlock()
			storeErr = errors.Join(storeErr, recErr)
			if err := errors.Join(gradeErr, recErr); err != nil {
				res.Failed++
				graded = t
				gradeErr = err
			} else {
				res.Regraded++
			}
			if cfg.OnTrial != nil {
				cfg.OnTrial(graded, gradeErr)
			}
		})
	}
	wg.Wait()
	return res, errors.Join(storeErr, ctx.Err())
}

// regradeTrial returns t with the grade its output gets now.
func regradeTrial(ctx context.Context, timeout time.Duration, byID map[string]cases.Case, t store.Trial, judge grade.Judge) (store.Trial, error) {
	c, ok := byID[t.CaseID]
	if !ok {
		return t, errors.New("the case no longer exists")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	g, err := gradeReport(ctx, c, t.Output, judge)
	if err != nil {
		return t, err
	}
	setGrade(&t, g)
	return t, nil
}

// gradeReport grades what a review or visual trial answered.
func gradeReport(ctx context.Context, c cases.Case, output string, judge grade.Judge) (grade.Result, error) {
	switch c.Role {
	case "review":
		return grade.GradeReview(ctx, c, output, judge)
	case "visual":
		return grade.GradeVisual(ctx, c, output, judge)
	default:
		return grade.Result{}, fmt.Errorf("unsupported role %q", c.Role)
	}
}

// setGrade puts a judge's or a check's grade g on t.
func setGrade(t *store.Trial, g grade.Result) {
	t.JudgeCostUSD, t.JudgeCostUnknown = g.JudgeCost, g.JudgeCostUnknown
	t.Passed = g.Passed
	t.Score = g.Score
	t.Summary = g.Summary
	t.DetailsJSON = g.DetailsJSON
	t.DiffPatch = g.DiffPatch
	t.VerifyLog = g.VerifyLog
}
