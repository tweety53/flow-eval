// Package run executes an eval suite against a harness and records every trial in SQLite.
package run

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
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
	Harness    harness.Harness
	Model      string
	Effort     string
	PromptPath string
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

	promptRaw, err := os.ReadFile(cfg.PromptPath)
	if err != nil {
		return "", fmt.Errorf("read prompt %s: %w", cfg.PromptPath, err)
	}
	tmpl, err := template.New("prompt").Parse(string(promptRaw))
	if err != nil {
		return "", fmt.Errorf("parse prompt template %s: %w", cfg.PromptPath, err)
	}
	sum := sha256.Sum256(promptRaw)
	promptHash := hex.EncodeToString(sum[:])

	started := nowFn().UTC()
	id := fmt.Sprintf("%s-%s-%s-%s", started.Format("20060102T150405Z"), cfg.Role, sanitize(cfg.Model), sanitize(cfg.Effort))

	if err := cfg.Store.CreateRun(ctx, store.Run{
		ID:         id,
		Role:       cfg.Role,
		Harness:    cfg.Harness.Name(),
		Model:      cfg.Model,
		Effort:     cfg.Effort,
		PromptName: cfg.PromptPath,
		PromptHash: promptHash,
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
	done := 0
	total := len(jobs)

	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			trial := runTrial(ctx, cfg, tmpl, id, j.c, j.trialNum)
			_ = cfg.Store.RecordTrial(context.Background(), trial)

			mu.Lock()
			done++
			cur := done
			mu.Unlock()
			if cfg.OnProgress != nil {
				cfg.OnProgress(cur, total, trial)
			}
		}(j)
	}
	wg.Wait()
	_ = cfg.Store.FinishRun(context.Background(), id, nowFn().UTC())
	return id, nil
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

	prompt, disableTools, err := preparePrompt(tmpl, c, workDir)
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

	var g grade.Result
	switch c.Role {
	case "impl":
		g, err = grade.GradeImpl(tctx, c, workDir)
	case "review":
		g, err = grade.GradeReview(tctx, c, resp.Text, cfg.Judge)
	case "visual":
		g, err = grade.GradeVisual(c, resp.Text)
	default:
		err = fmt.Errorf("unsupported role %q", c.Role)
	}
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

func preparePrompt(tmpl *template.Template, c cases.Case, workDir string) (prompt string, disableTools bool, err error) {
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
		if err := copyDir(filepath.Join(c.Dir, "fixture"), workDir); err != nil {
			return "", false, err
		}
		if err := initGitRepo(workDir); err != nil {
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
		mockupAbs, _ := filepath.Abs(filepath.Join(c.Dir, "mockup.png"))
		captureAbs, _ := filepath.Abs(filepath.Join(c.Dir, "capture.png"))
		data["Mockup"] = mockupAbs
		data["Capture"] = captureAbs
		disableTools = false // model needs Read tool to inspect PNG files
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", disableTools, err
	}
	return buf.String(), disableTools, nil
}

func initGitRepo(dir string) error {
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "gc.auto", "0"},
		{"config", "user.name", "flow-eval"},
		{"config", "user.email", "flow-eval@localhost"},
		{"add", "-A"},
		{"commit", "-q", "-m", "fixture"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, string(out))
		}
	}
	return nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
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
