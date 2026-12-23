package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tweety53/flow-eval/internal/store"
)

func TestDispatchCasesAndHelp(t *testing.T) {
	if code := dispatch([]string{"--help"}); code != 0 {
		t.Fatalf("--help exited %d, want 0", code)
	}
	root := filepath.Join("..", "..", "cases")
	if code := dispatch([]string{"cases", "--root", root}); code != 0 {
		t.Fatalf("cases exited %d, want 0", code)
	}
	if code := dispatch([]string{"unknown"}); code != 2 {
		t.Fatalf("unknown command exited %d, want 2", code)
	}
}

// writeCases creates a cases root with two generic review cases, a generic visual one, and a prod
// visual one, plus the basic and /flow prompts, and returns options that read them.
func writeCases(t *testing.T) runOptions {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"prompts/review.md": "basic review", "prompts/visual.md": "basic visual", "custom.md": "custom",
		"agents/skills/flow/reviewers/common.md":     "common",
		"agents/skills/flow/reviewers/primary.md":    "primary",
		"agents/skills/flow/reviewers/test-proof.md": "test proof",
		"agents/skills/flow/visual/verifier.md":      "verifier",
	}
	for _, id := range []string{"r1", "r2"} {
		base := "cases/generic/review/" + id
		files[base+"/case.json"] = fmt.Sprintf(`{"id":%q,"role":"review","title":"t"}`, id)
		files[base+"/diff.patch"] = "diff"
		files[base+"/labels.json"] = `{"defects":[]}`
	}
	for _, c := range [][2]string{{"generic", "v1"}, {"prod", "p1"}} {
		base := "cases/" + c[0] + "/visual/" + c[1]
		files[base+"/case.json"] = fmt.Sprintf(`{"id":%q,"role":"visual","title":"t"}`, c[1])
		files[base+"/mockup.png"], files[base+"/capture.png"] = "png", "png"
		files[base+"/labels.json"] = `{"verdict":"match"}`
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return runOptions{
		kind: "generic", noFlow: true, withFlow: true,
		root: filepath.Join(dir, "cases"), promptDir: filepath.Join(dir, "prompts"), agentsDir: filepath.Join(dir, "agents"),
	}
}

func TestPlanRuns_ExpandsKindsSuitesAndSides(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*runOptions)
		want []string // kind/role/flow role: selected of suite
	}{
		{"every generic suite on both sides", func(*runOptions) {}, []string{
			"generic/review/: 2 of 2", "generic/review/review-primary: 2 of 2",
			"generic/visual/: 1 of 1", "generic/visual/visual-verify: 1 of 1",
		}},
		{"prod only", func(o *runOptions) { o.kind = "prod" }, []string{"prod/visual/: 1 of 1", "prod/visual/visual-verify: 1 of 1"}},
		{"all kinds, no flow", func(o *runOptions) { o.kind, o.withFlow = "all", false }, []string{
			"generic/review/: 2 of 2", "generic/visual/: 1 of 1", "prod/visual/: 1 of 1",
		}},
		{"some cases with flow", func(o *runOptions) { o.only, o.noFlow = "r2", false }, []string{"generic/review/review-primary: 1 of 2"}},
		{"one role with another flow role", func(o *runOptions) { o.role, o.flowRole, o.noFlow = "review", "review-test-proof", false },
			[]string{"generic/review/review-test-proof: 2 of 2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := writeCases(t)
			tc.edit(&opts)
			cfgs, err := planRuns(opts)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range cfgs {
				got = append(got, fmt.Sprintf("%s/%s/%s: %d of %d", c.CaseKind, c.Role, c.FlowRole, len(c.Cases), c.SuiteCases))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestPlanRuns_RejectsContradictions(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*runOptions)
	}{
		{"flow role without a role", func(o *runOptions) { o.flowRole = "review-primary" }},
		{"prompt without a role", func(o *runOptions) { o.prompt = "custom.md" }},
		{"flow role without the flow side", func(o *runOptions) { o.role, o.flowRole, o.withFlow = "review", "review-primary", false }},
		{"unknown kind", func(o *runOptions) { o.kind = "basic" }},
		{"unknown case", func(o *runOptions) { o.only = "nope" }},
		{"a kind with no such suite", func(o *runOptions) { o.kind, o.role = "prod", "impl" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := writeCases(t)
			tc.edit(&opts)
			if cfgs, err := planRuns(opts); err == nil {
				t.Errorf("planned %d runs, want an error", len(cfgs))
			}
		})
	}
}

func TestPlanRuns_RefusesToRunBesideAnInvalidCase(t *testing.T) {
	opts := writeCases(t)
	if err := os.Remove(filepath.Join(opts.root, "generic/visual/v1/mockup.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := planRuns(opts); err == nil || !strings.Contains(err.Error(), "mockup.png") {
		t.Errorf("err = %v, want the invalid case named", err)
	}
}

func TestSideFlag(t *testing.T) {
	for _, tc := range []struct {
		name             string
		args             []string
		flowRole, prompt string
		noFlow, withFlow bool
	}{
		{"default", nil, "", "", true, true},
		{"--flow", []string{"--flow"}, "", "", false, true},
		{"--flow=false", []string{"--flow=false"}, "", "", true, false},
		{"--flow-role", nil, "review-primary", "", false, true},
		{"--prompt", nil, "", "p.md", true, false},
		{"--prompt --flow", []string{"--flow"}, "", "p.md", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("run", flag.ContinueOnError)
			pick := sideFlag(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			noFlow, withFlow := pick(tc.flowRole, tc.prompt)
			if noFlow != tc.noFlow || withFlow != tc.withFlow {
				t.Errorf("got %v, %v, want %v, %v", noFlow, withFlow, tc.noFlow, tc.withFlow)
			}
		})
	}
}

func TestDiff_ExitCodes(t *testing.T) {
	db := filepath.Join(t.TempDir(), "eval.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range []store.Trial{
		{RunID: "pass", CaseID: "a", Passed: true, Score: 100},
		{RunID: "fail", CaseID: "a"},
		{RunID: "timeout", CaseID: "a", InfraError: true},
		{RunID: "other", CaseID: "b", Passed: true, Score: 100},
	} {
		r := store.Run{ID: tr.RunID, Role: "impl", Harness: "agy", Model: "m", Effort: "low", K: 1, StartedAt: time.Now()}
		if err := st.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordTrial(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for cand, want := range map[string]int{"pass": 0, "fail": 1, "timeout": 2, "other": 2} {
		if got := dispatch([]string{"diff", "--db", db, "pass", cand}); got != want {
			t.Errorf("diff pass %s exited %d, want %d", cand, got, want)
		}
	}
}

func TestCommands_RejectBadArgumentsBeforeOpeningTheDatabase(t *testing.T) {
	db := filepath.Join(t.TempDir(), "eval.db")
	for _, args := range [][]string{
		{"list", "--db", db, "--cases-kind", "basic"},
		{"diff", "--db", db, "one-run"},
		{"regrade", "--db", db},
		{"regrade", "--db", db, "--all", "one-run"},
		{"regrade", "--db", db, "--root", filepath.Join(t.TempDir(), "absent"), "--all"},
		{"diff", "--db", db, "one-run", "another", "third"},
		{"serve", "--db", db, "--addr", "127.0.0.1:0", "--root", filepath.Join(t.TempDir(), "absent")},
	} {
		if got := dispatch(args); got != 2 {
			t.Errorf("%v exited %d, want 2", args, got)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Errorf("the database was created: %v", err)
	}
}

func TestJudgedRuns(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for i, role := range []string{"review", "impl", "visual"} {
		if err := st.CreateRun(t.Context(), store.Run{ID: role, Role: role, StartedAt: time.Unix(int64(i), 0)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		ids     []string
		want    []string
		wantErr string
	}{
		{name: "all leaves out impl runs", want: []string{"visual", "review"}},
		{name: "a run named twice is regraded once", ids: []string{"review", "review"}, want: []string{"review"}},
		{name: "an impl run is refused", ids: []string{"review", "impl"}, wantErr: "impl"},
		{name: "an unknown run is refused", ids: []string{"review", "nope"}, wantErr: "nope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs, err := judgedRuns(t.Context(), st, tc.ids)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("err = %v, want one naming %q", err, tc.wantErr)
				}
				return
			}
			var got []string
			for _, r := range runs {
				got = append(got, r.ID)
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestRegrade_JudgesAStoredOutputAgain(t *testing.T) {
	opts := writeCases(t)
	bin := t.TempDir() // a claude that answers as a judge, so that none is paid
	answer := `{"type":"result","subtype":"success","result":"{\"matched\":[],\"false_positives\":[],\"summary\":\"clean\"}","total_cost_usd":0.02}`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\ncat >/dev/null\ncat <<'END'\n"+answer+"\nEND\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	db := filepath.Join(t.TempDir(), "eval.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	r := store.Run{ID: "run", Role: "review", CaseKind: "generic", JudgeHarness: "claude", JudgeModel: "sonnet", JudgeEffort: "low"}
	if err := st.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordTrial(t.Context(), store.Trial{RunID: "run", CaseID: "r1", TrialNum: 1, Score: 60, Output: "x"}); err != nil {
		t.Fatal(err)
	}
	if code := dispatch([]string{"regrade", "--db", db, "--root", opts.root, "run"}); code != 0 {
		t.Errorf("exited %d, want 0", code)
	}
	d, err := st.GetRun(t.Context(), "run")
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Trials[0]; !got.Passed || got.Score != 100 || got.Summary != "clean" || got.JudgeCostUSD != 0.02 {
		t.Errorf("trial = %+v, want the new grade with its price", got)
	}

	if err := st.RecordTrial(t.Context(), store.Trial{RunID: "run", CaseID: "deleted-case", TrialNum: 1, Score: 60, Output: "x"}); err != nil {
		t.Fatal(err)
	}
	if code := dispatch([]string{"regrade", "--db", db, "--root", opts.root, "--all"}); code != 1 {
		t.Errorf("exited %d with a trial that kept its old grade, want 1", code)
	}
}
