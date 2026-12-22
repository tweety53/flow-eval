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

// Execute runs all cases k times, writes results to cfg.Store, and returns the run ID.
func Execute(ctx context.Context, cfg Config) (string, error) {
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
		return "", fmt.Errorf("no cases selected for role %s", cfg.Role)
	}

	promptName := cfg.PromptName
	promptText := cfg.PromptText
	if promptText == "" {
		raw, err := os.ReadFile(cfg.PromptPath)
		if err != nil {
			return "", fmt.Errorf("read prompt %s: %w", cfg.PromptPath, err)
		}
		promptText = string(raw)
		if promptName == "" {
			promptName = cfg.PromptPath
		}
	}
	tmpl, err := template.New("prompt").Parse(promptText)
	if err != nil {
		return "", fmt.Errorf("parse prompt template %s: %w", promptName, err)
	}
	sum := sha256.Sum256([]byte(promptText))
	promptHash := hex.EncodeToString(sum[:])

	started := nowFn().UTC()
	var suffix [3]byte
	_, _ = rand.Read(suffix[:])
	id := fmt.Sprintf("%s-%s-%s-%s-%x", started.Format("20060102T150405Z"), cfg.Role, sanitize(cfg.Model), sanitize(cfg.Effort), suffix)

	if err := cfg.Store.CreateRun(ctx, store.Run{
		ID:         id,
		Role:       cfg.Role,
		FlowRole:   cfg.FlowRole,
		Harness:    cfg.Harness.Name(),
		Model:      cfg.Model,
		Effort:     cfg.Effort,
		PromptName: promptName,
		PromptHash: promptHash,
		PromptText: promptText,
		K:          cfg.K,
		StartedAt:  started,
		Notes:      cfg.Notes,
	}); err != nil {
		return "", err
	}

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
	done := 0
	total := len(jobs)

	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break
		}
		if ctx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			defer func() { <-sem }()

			trial := runTrial(ctx, cfg, tmpl, id, j.c, j.trialNum)
			recErr := cfg.Store.RecordTrial(context.Background(), trial)

			mu.Lock()
			if recErr != nil {
				storeErr = errors.Join(storeErr, recErr)
			}
			done++
			if cfg.OnProgress != nil {
				cfg.OnProgress(done, total, trial)
			}
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	finErr := cfg.Store.FinishRun(context.Background(), id, nowFn().UTC())
	return id, errors.Join(ctx.Err(), storeErr, finErr)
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
	t.CostUSD += g.JudgeCost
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
