// Package run executes an eval suite against a harness and records every trial in SQLite.
package run

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/harness"
	"github.com/tweety53/flow-eval/internal/store"
)

// Config configures one eval run.
type Config struct {
	CaseKind   string // generic or prod; empty means generic
	SuiteCases int    // cases the suite holds, of which Cases may be a selection
	Role       string
	FlowRole   string
	Harness    harness.Harness
	Model      string
	Effort     string
	PromptName string
	PromptText string
	PromptPath string // optional fallback when PromptText is empty
	K          int
	Parallel   int
	Timeout    time.Duration
	Cases      []cases.Case
	Store      *store.Store
	Judge      grade.Judge
	Notes      string
	OnProgress func(done, total int, t store.Trial)
}

var nowFn = time.Now

// Execute runs one Config as a launch of its own and returns the run ID.
func Execute(ctx context.Context, cfg Config) (string, error) {
	ids, err := Launch(ctx, []Config{cfg})
	if len(ids) == 0 {
		return "", err
	}
	return ids[0], err
}

// Launch records every Config as one run of the same launch, in order, and returns the run IDs.
// All runs are created before the first trial starts, so a launch cancelled halfway still shows
// what it was asked to do: each run it did not complete is marked interrupted. A result that cannot be
// stored stops the launch too, letting trials already running end.
func Launch(ctx context.Context, cfgs []Config) ([]string, error) {
	started := nowFn().UTC()
	var suffix [3]byte
	_, _ = rand.Read(suffix[:])
	launchID := fmt.Sprintf("%s-%x", started.Format("20060102T150405Z"), suffix)

	runs := make([]*prepared, 0, len(cfgs))
	for i, cfg := range cfgs {
		p, err := prepare(cfg, launchID, started, i)
		if err != nil {
			return nil, err
		}
		runs = append(runs, p)
	}
	var ids []string
	for _, p := range runs {
		if err := p.cfg.Store.CreateRun(ctx, p.run); err != nil {
			return ids, err
		}
		ids = append(ids, p.run.ID)
	}
	starting, stop := context.WithCancel(ctx)
	defer stop()
	var errs []error
	for _, p := range runs {
		errs = append(errs, p.execute(ctx, starting, stop))
	}
	return ids, errors.Join(append(errs, ctx.Err())...)
}

// prepared is a Config with its defaults applied, its prompt parsed, and its run row built.
type prepared struct {
	cfg  Config
	tmpl *template.Template
	run  store.Run
}

func prepare(cfg Config, launchID string, started time.Time, n int) (*prepared, error) {
	if cfg.K < 1 {
		cfg.K = 1
	}
	if cfg.Parallel < 1 {
		cfg.Parallel = 2
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	if len(cfg.Cases) == 0 {
		return nil, fmt.Errorf("no cases selected for role %s", cfg.Role)
	}

	promptName := cfg.PromptName
	promptText := cfg.PromptText
	if promptText == "" {
		raw, err := os.ReadFile(cfg.PromptPath)
		if err != nil {
			return nil, fmt.Errorf("read prompt %s: %w", cfg.PromptPath, err)
		}
		promptText = string(raw)
		if promptName == "" {
			promptName = cfg.PromptPath
		}
	}
	tmpl, err := template.New("prompt").Parse(promptText)
	if err != nil {
		return nil, fmt.Errorf("parse prompt template %s: %w", promptName, err)
	}
	sum := sha256.Sum256([]byte(promptText))

	stamp, suffix, _ := strings.Cut(launchID, "-")
	var requested []string
	for _, c := range cfg.Cases {
		requested = append(requested, c.ID)
	}
	var judge grade.JudgeIdentity
	if cfg.Role == "review" && cfg.Judge != nil {
		judge = cfg.Judge.Identity()
	}
	return &prepared{cfg: cfg, tmpl: tmpl, run: store.Run{
		ID:             fmt.Sprintf("%s-%s-%s-%s-%s%d", stamp, cfg.Role, sanitize(cfg.Model), sanitize(cfg.Effort), suffix, n),
		Role:           cfg.Role,
		FlowRole:       cfg.FlowRole,
		Harness:        cfg.Harness.Name(),
		Model:          cfg.Model,
		Effort:         cfg.Effort,
		PromptName:     promptName,
		PromptHash:     hex.EncodeToString(sum[:]),
		PromptText:     promptText,
		K:              cfg.K,
		StartedAt:      started,
		Notes:          cfg.Notes,
		CaseKind:       cfg.CaseKind,
		LaunchID:       launchID,
		RequestedCases: requested,
		SuiteCases:     cfg.SuiteCases,
		JudgeHarness:   judge.Harness,
		JudgeModel:     judge.Model,
		JudgeEffort:    judge.Effort,
	}}, nil
}

// execute runs every trial under ctx and stamps the run finished. It starts no trial once starting
// is done, and calls stop, which ends starting, when a result cannot be stored.
func (p *prepared) execute(ctx, starting context.Context, stop func()) error {
	cfg := p.cfg
	type job struct {
		c        cases.Case
		trialNum int
	}
	var jobs []job
	for _, c := range cfg.Cases {
		for n := 1; n <= cfg.K; n++ {
			jobs = append(jobs, job{c: c, trialNum: n})
		}
	}

	sem := make(chan struct{}, cfg.Parallel)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var storeErr error
	done, recorded := 0, 0

schedule:
	for _, j := range jobs {
		select {
		case sem <- struct{}{}:
		case <-starting.Done():
			break schedule
		}
		if starting.Err() != nil { // both were ready
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()

			trial := runTrial(ctx, cfg, p.tmpl, p.run.ID, j.c, j.trialNum)
			cut := trial.InfraError && ctx.Err() != nil
			recErr := cfg.Store.RecordTrial(context.WithoutCancel(ctx), trial)
			if recErr != nil {
				stop()
			}

			mu.Lock()
			defer mu.Unlock()
			storeErr = errors.Join(storeErr, recErr)
			done++
			if !cut && recErr == nil {
				recorded++
			}
			if cfg.OnProgress != nil {
				cfg.OnProgress(done, len(jobs), trial)
			}
		})
	}
	wg.Wait()
	finErr := cfg.Store.FinishRun(context.WithoutCancel(ctx), p.run.ID, nowFn().UTC(), recorded < len(jobs))
	return errors.Join(storeErr, finErr)
}

func runTrial(ctx context.Context, cfg Config, tmpl *template.Template, runID string, c cases.Case, trialNum int) store.Trial {
	t := store.Trial{
		RunID:    runID,
		CaseID:   c.ID,
		TrialNum: trialNum,
	}
	tctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	workDir, err := os.MkdirTemp("", "flow-eval-trial-")
	if err != nil {
		t.InfraError = true
		t.Error = err.Error()
		return t
	}
	defer os.RemoveAll(workDir)

	prompt, disableTools, err := preparePrompt(tctx, tmpl, c, workDir)
	if err != nil {
		t.InfraError = true
		t.Error = err.Error()
		return t
	}

	start := time.Now()
	resp, err := cfg.Harness.Run(tctx, harness.Request{
		Prompt:       prompt,
		Model:        cfg.Model,
		Effort:       cfg.Effort,
		WorkDir:      workDir,
		DisableTools: disableTools,
	})
	t.WallMS = time.Since(start).Milliseconds()
	t.CostUSD = resp.CostUSD
	t.InputTokens = resp.InputTokens
	t.OutputTokens = resp.OutputTokens
	t.Output = resp.Text
	t.Trace = resp.Trace
	if err != nil {
		t.InfraError = true
		t.Error = err.Error()
		return t
	}

	gradeCtx, gradeCancel := context.WithTimeout(ctx, cfg.Timeout)
	defer gradeCancel()

	var g grade.Result
	switch c.Role {
	case "impl":
		g, err = grade.GradeImpl(gradeCtx, c, workDir)
	case "review":
		g, err = grade.GradeReview(gradeCtx, c, resp.Text, cfg.Judge)
	case "visual":
		g, err = grade.GradeVisual(c, resp.Text)
	default:
		err = fmt.Errorf("unsupported role %q", c.Role)
	}
	t.JudgeCostUSD, t.JudgeCostUnknown = g.JudgeCost, g.JudgeCostUnknown
	if err != nil {
		t.InfraError = true
		t.Error = "grade: " + err.Error()
		return t
	}
	t.Passed = g.Passed
	t.Score = g.Score
	t.Summary = g.Summary
	t.DetailsJSON = g.DetailsJSON
	t.DiffPatch = g.DiffPatch
	t.VerifyLog = g.VerifyLog
	return t
}

func preparePrompt(ctx context.Context, tmpl *template.Template, c cases.Case, workDir string) (prompt string, disableTools bool, err error) {
	data := map[string]string{
		"ID":          c.ID,
		"Title":       c.Title,
		"Description": c.Description,
	}
	switch c.Role {
	case "impl":
		task, err := os.ReadFile(filepath.Join(c.Dir, "task.md"))
		if err != nil {
			return "", false, err
		}
		if err := os.CopyFS(workDir, os.DirFS(filepath.Join(c.Dir, "fixture"))); err != nil {
			return "", false, err
		}
		if err := initGitRepo(ctx, workDir); err != nil {
			return "", false, err
		}
		data["Task"] = string(task)
		disableTools = false
	case "review":
		diff, err := os.ReadFile(filepath.Join(c.Dir, "diff.patch"))
		if err != nil {
			return "", true, err
		}
		data["Diff"] = string(diff)
		disableTools = true
	case "visual":
		// Copy only the two PNGs into workDir so the agent cannot read sibling labels.json.
		for _, name := range []string{"mockup.png", "capture.png"} {
			raw, err := os.ReadFile(filepath.Join(c.Dir, name))
			if err != nil {
				return "", false, err
			}
			if err := os.WriteFile(filepath.Join(workDir, name), raw, 0o644); err != nil {
				return "", false, err
			}
		}
		data["Mockup"] = filepath.Join(workDir, "mockup.png")
		data["Capture"] = filepath.Join(workDir, "capture.png")
		disableTools = false // model needs Read tool to inspect PNG files
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", disableTools, err
	}
	return buf.String(), disableTools, nil
}

func initGitRepo(ctx context.Context, dir string) error {
	for _, args := range [][]string{
		{"init", "-q", "-b", "eval-trial"},
		{"config", "gc.auto", "0"},
		{"config", "user.name", "flow-eval"},
		{"config", "user.email", "flow-eval@localhost"},
		{"add", "-A"},
		{"commit", "-q", "-m", "fixture"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, string(out))
		}
	}
	return nil
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
