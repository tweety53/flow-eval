// Command flow-eval runs lightweight, self-contained agent evals, stores structured results in
// SQLite, and renders clean terminal diffs and a local web viewer.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/harness"
	"github.com/tweety53/flow-eval/internal/prompts"
	"github.com/tweety53/flow-eval/internal/report"
	"github.com/tweety53/flow-eval/internal/run"
	"github.com/tweety53/flow-eval/internal/store"
)

const defaultDB = "data/eval.db"

type command struct {
	name    string
	summary string
	fn      func([]string) int
}

var commands = []command{
	{"run", "run eval cases, without and with flow, and store results in SQLite", runCmd},
	{"regrade", "regrade <run-id>... | --all: judge stored outputs again, against the current cases", regradeCmd},
	{"list", "list recorded runs with pass rate, score, and cost", listCmd},
	{"show", "show structured summary and per-case results for a run", showCmd},
	{"diff", "compare two runs of the same case kind and role", diffCmd},
	{"delete", "delete <run-id>: remove a run and its trials from SQLite", deleteCmd},
	{"serve", "start local web UI for browsing runs and side-by-side diffs", serveCmd},
	{"cases", "list and validate eval cases", casesCmd},
}

func main() {
	os.Exit(dispatch(os.Args[1:]))
}

func dispatch(args []string) int {
	if len(args) == 0 {
		usage(os.Stderr)
		return 2
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage(os.Stdout)
		return 0
	}
	for _, c := range commands {
		if c.name == args[0] {
			return c.fn(args[1:])
		}
	}
	fmt.Fprintf(os.Stderr, "flow-eval: unknown command %q\n", args[0])
	usage(os.Stderr)
	return 2
}

func usage(w io.Writer) {
	var b strings.Builder
	b.WriteString("usage: flow-eval <command> [flags]\n\ncommands:\n")
	for _, c := range commands {
		fmt.Fprintf(&b, "  %-10s %s\n", c.name, c.summary)
	}
	_, _ = io.WriteString(w, b.String()) // a usage text that cannot be written has nowhere to be reported
}

// runOptions are the flags that decide which runs a launch holds.
type runOptions struct {
	kind      string // all, generic, or prod
	role      string // "" runs every suite
	only      string // comma-separated case ids
	noFlow    bool
	withFlow  bool
	flowRole  string // "" is each suite's default
	prompt    string // custom prompt path
	root      string
	promptDir string
	agentsDir string
}

// planRuns expands opts into one Config per case kind, suite, and side, holding the cases, prompt,
// and flow role. A suite with no selected case is left out.
func planRuns(opts runOptions) ([]run.Config, error) {
	if (opts.flowRole != "" || opts.prompt != "") && opts.role == "" {
		return nil, errors.New("--flow-role and --prompt need --role")
	}
	if opts.flowRole != "" && opts.noFlow {
		return nil, errors.New("--flow-role cannot be used with --flow=false")
	}
	all, invalid, err := cases.LoadAll(opts.root, opts.kind, opts.role)
	if err != nil {
		return nil, err
	}
	if len(invalid) > 0 {
		return nil, fmt.Errorf("invalid cases:\n%w", errors.Join(invalid...))
	}
	selected, err := cases.Filter(all, opts.only)
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no %s cases to run in %s", strings.TrimSpace(opts.kind+" "+opts.role), opts.root)
	}
	in := func(cs []cases.Case, kind, role string) []cases.Case {
		return slices.DeleteFunc(slices.Clone(cs), func(c cases.Case) bool { return c.Kind != kind || c.Role != role })
	}
	var out []run.Config
	for _, kind := range cases.Kinds {
		for _, role := range cases.Roles {
			suite := in(selected, kind, role)
			if len(suite) == 0 {
				continue
			}
			var flowRoles []string
			if opts.noFlow {
				flowRoles = append(flowRoles, "")
			}
			if opts.withFlow {
				flowRoles = append(flowRoles, cmp.Or(opts.flowRole, prompts.DefaultFlowRole(role)))
			}
			for _, flowRole := range flowRoles {
				prompt, err := prompts.Resolve(role, flowRole, opts.prompt, opts.promptDir, opts.agentsDir)
				if err != nil {
					return nil, err
				}
				out = append(out, run.Config{
					CaseKind: kind, SuiteCases: len(in(all, kind, role)), Role: role, FlowRole: flowRole,
					PromptName: prompt.Name, PromptText: prompt.Text, Cases: suite,
				})
			}
		}
	}
	return out, nil
}

// sideFlag registers --flow on fs and returns, for after parsing, which sides a launch runs: both,
// unless --flow names one, a --flow-role is given (flow), or a custom prompt is (the basic side,
// whose prompt it replaces).
func sideFlag(fs *flag.FlagSet) func(flowRole, prompt string) (noFlow, withFlow bool) {
	flow := fs.Bool("flow", false, "run only the /flow prompts; --flow=false runs only the basic ones (default: both)")
	return func(flowRole, prompt string) (noFlow, withFlow bool) {
		given := false
		fs.Visit(func(f *flag.Flag) { given = given || f.Name == "flow" })
		switch {
		case given:
			return !*flow, *flow
		case flowRole != "":
			return false, true
		case prompt != "":
			return true, false
		default:
			return true, true
		}
	}
}

func runCmd(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	kind := fs.String("cases-kind", cases.KindGeneric, "which cases to run: all, generic, or prod")
	role := fs.String("role", "", "run one suite only: impl, review, or visual (default: every suite)")
	pickSides := sideFlag(fs)
	flowRole := fs.String("flow-role", "", "run only this /flow role prompt (implementer, review-primary, review-test-proof, visual-verify); needs --role")
	harnessName := fs.String("harness", "claude", "harness: claude or agy")
	model := fs.String("model", "", "model name (e.g. sonnet, haiku, opus)")
	effort := fs.String("effort", "low", "effort level")
	k := fs.Int("k", 1, "trials per case")
	parallel := fs.Int("parallel", 2, "concurrent trials")
	only := fs.String("cases", "", "comma-separated case IDs (default: all)")
	root := fs.String("root", "cases", "cases root directory")
	promptPath := fs.String("prompt", "", "custom prompt template path, run as one side and left out of health; needs --role")
	agentsDir := fs.String("agents", "../agents", "agents repo checkout used to capture live /flow prompts at run time")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	judgeHarnessName := fs.String("judge-harness", run.DefaultJudge.Harness, "harness used by the judge of review and visual cases: claude or agy")
	judgeModel := fs.String("judge-model", run.DefaultJudge.Model, "model used by the judge of review and visual cases")
	judgeEffort := fs.String("judge-effort", run.DefaultJudge.Effort, "effort used by the judge of review and visual cases")
	notes := fs.String("notes", "", "optional run note")
	timeout := fs.Duration("timeout", 5*time.Minute, "per-trial timeout")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *model == "" {
		fmt.Fprintln(os.Stderr, "flow-eval run: --model is required")
		fs.Usage()
		return 2
	}
	h, err := harness.New(*harnessName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	jh, err := harness.New(*judgeHarnessName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: invalid --judge-harness: %v\n", err)
		return 2
	}
	opts := runOptions{
		kind: *kind, role: *role, only: *only, flowRole: strings.TrimSpace(*flowRole), prompt: *promptPath,
		root: *root, promptDir: "prompts", agentsDir: *agentsDir,
	}
	opts.noFlow, opts.withFlow = pickSides(opts.flowRole, opts.prompt)
	cfgs, err := planRuns(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	defer func() { _ = st.Close() }()

	for i := range cfgs {
		cfg := &cfgs[i]
		cfg.Harness, cfg.Model, cfg.Effort = h, *model, *effort
		cfg.K, cfg.Parallel, cfg.Timeout = *k, *parallel, *timeout
		cfg.Store, cfg.Notes = st, *notes
		cfg.Judge = grade.HarnessJudge{Harness: jh, Model: *judgeModel, Effort: *judgeEffort}
		label := fmt.Sprintf("%s %s, %s", cfg.CaseKind, cfg.Role, cmp.Or(cfg.FlowRole, "no flow"))
		cfg.OnProgress = func(done, total int, t store.Trial) {
			status := "PASS"
			if t.InfraError {
				status = "INFRA"
			} else if !t.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(os.Stderr, "[%s %d/%d] %s #%d: %s (%.1f, %.1fs)\n",
				label, done, total, t.CaseID, t.TrialNum, status, t.Score, float64(t.WallMS)/1000)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ids, err := run.Launch(ctx, cfgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	for _, id := range ids {
		detail, err := st.GetRun(context.Background(), id)
		if err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
			return 2
		}
		fmt.Println()
		if err := report.WriteRunDetail(os.Stdout, detail); err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
			return 2
		}
	}
	return 0
}

func regradeCmd(args []string) int {
	fs := flag.NewFlagSet("regrade", flag.ContinueOnError)
	all := fs.Bool("all", false, "regrade every review and visual run")
	root := fs.String("root", "cases", "cases root directory")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	parallel := fs.Int("parallel", 2, "concurrent judge calls")
	timeout := fs.Duration("timeout", 5*time.Minute, "timeout per judge call")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *all == (fs.NArg() > 0) {
		fmt.Fprintln(os.Stderr, "usage: flow-eval regrade [flags] <run-id>... | --all")
		return 2
	}
	current, invalid, err := cases.LoadAll(*root, cases.KindAll, "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval regrade: %v\n", err)
		return 2
	}
	if len(invalid) > 0 {
		fmt.Fprintf(os.Stderr, "flow-eval regrade: invalid cases:\n%v\n", errors.Join(invalid...))
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval regrade: %v\n", err)
		return 2
	}
	defer func() { _ = st.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runs, err := judgedRuns(ctx, st, fs.Args())
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval regrade: %v\n", err)
		return 2
	}
	code := 0
	for _, r := range runs {
		cfg := run.RegradeConfig{
			Store: st, Cases: current, Parallel: *parallel, Timeout: *timeout,
			NewJudge: func(id grade.JudgeIdentity) (grade.Judge, error) {
				h, err := harness.New(id.Harness)
				if err != nil {
					return nil, err
				}
				return grade.HarnessJudge{Harness: h, Model: id.Model, Effort: id.Effort}, nil
			},
			OnTrial: func(t store.Trial, err error) {
				if err != nil {
					fmt.Fprintf(os.Stderr, "[%s] %s #%d: kept the old grade: %v\n", r.ID, t.CaseID, t.TrialNum, err)
					return
				}
				status := "FAIL"
				if t.Passed {
					status = "PASS"
				}
				fmt.Fprintf(os.Stderr, "[%s] %s #%d: %s (%.1f)\n", r.ID, t.CaseID, t.TrialNum, status, t.Score)
			},
		}
		res, err := run.Regrade(ctx, cfg, r)
		fmt.Printf("%s: %d regraded, %d kept the old grade, %d unscored left alone\n", r.ID, res.Regraded, res.Failed, res.Skipped)
		if err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval regrade: %v\n", err)
			return 2
		}
		if res.Failed > 0 {
			code = 1
		}
	}
	return code
}

// judgedRuns returns the runs named by ids, each once, or every review and visual run without ids. It
// fails on an id that is not such a run, so that nothing is paid for a mistyped command.
func judgedRuns(ctx context.Context, st *store.Store, ids []string) ([]store.Run, error) {
	stored, err := st.ListRuns(ctx, store.RunFilter{Limit: math.MaxInt})
	if err != nil {
		return nil, err
	}
	var out []store.Run
	missing := slices.Clone(ids)
	for _, s := range stored {
		if len(ids) > 0 && !slices.Contains(ids, s.ID) {
			continue
		}
		missing = slices.DeleteFunc(missing, func(id string) bool { return id == s.ID })
		if s.Role == "review" || s.Role == "visual" {
			out = append(out, s.Run)
		} else if len(ids) > 0 {
			return nil, fmt.Errorf("run %s is an %s run: only review and visual runs have a judge", s.ID, s.Role)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("run %s: %w", strings.Join(missing, ", "), store.ErrNotFound)
	}
	return out, nil
}

func listCmd(args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	kind := fs.String("cases-kind", cases.KindAll, "filter by case kind: all, generic, or prod")
	role := fs.String("role", "", "filter by role")
	limit := fs.Int("limit", 50, "max runs to show")
	asJSON := fs.Bool("json", false, "output JSON")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	switch *kind {
	case cases.KindAll:
		*kind = ""
	case cases.KindGeneric, cases.KindProd:
	default:
		fmt.Fprintf(os.Stderr, "flow-eval list: unknown --cases-kind %q: want all, generic, or prod\n", *kind)
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval list: %v\n", err)
		return 2
	}
	defer func() { _ = st.Close() }()

	runs, err := st.ListRuns(context.Background(), store.RunFilter{Kind: *kind, Role: *role, Limit: *limit})
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval list: %v\n", err)
		return 2
	}
	if *asJSON {
		if err := report.WriteJSON(os.Stdout, runs); err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval list: %v\n", err)
			return 2
		}
		return 0
	}
	if err := report.WriteRunList(os.Stdout, runs); err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval list: %v\n", err)
		return 2
	}
	return 0
}

func showCmd(args []string) int {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: flow-eval show [--json] <run-id>")
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval show: %v\n", err)
		return 2
	}
	defer func() { _ = st.Close() }()

	detail, err := st.GetRun(context.Background(), fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval show: %v\n", err)
		return 2
	}
	if *asJSON {
		if err := report.WriteJSON(os.Stdout, detail); err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval show: %v\n", err)
			return 2
		}
		return 0
	}
	if err := report.WriteRunDetail(os.Stdout, detail); err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval show: %v\n", err)
		return 2
	}
	return 0
}

func diffCmd(args []string) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	margin := fs.Float64("margin", store.DefaultDiffMargin, "score delta threshold in points")
	strict := fs.Bool("strict", false, "fail if the two runs have different case sets")
	asJSON := fs.Bool("json", false, "output JSON")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(os.Stderr, "usage: flow-eval diff [--margin 2.0] [--strict] [--json] <base-id> <cand-id>")
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval diff: %v\n", err)
		return 2
	}
	defer func() { _ = st.Close() }()

	diff, err := st.DiffRuns(context.Background(), fs.Arg(0), fs.Arg(1), *margin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval diff: %v\n", err)
		return 2
	}
	if *strict && (len(diff.OnlyInBase) > 0 || len(diff.OnlyInCand) > 0) {
		fmt.Fprintf(os.Stderr, "flow-eval diff: case sets differ (only in base: %v, only in cand: %v)\n",
			diff.OnlyInBase, diff.OnlyInCand)
		return 2
	}
	if *asJSON {
		if err := report.WriteJSON(os.Stdout, diff); err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval diff: %v\n", err)
			return 2
		}
	} else {
		if err := report.WriteRunDiff(os.Stdout, diff); err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval diff: %v\n", err)
			return 2
		}
	}
	switch diff.Verdict {
	case "regressed":
		return 1
	case store.VerdictNoSharedCases, store.VerdictNotScored:
		fmt.Fprintf(os.Stderr, "flow-eval diff: nothing to compare: %s\n", diff.Verdict)
		return 2
	default:
		return 0
	}
}

func deleteCmd(args []string) int {
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: flow-eval delete <run-id>")
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval delete: %v\n", err)
		return 2
	}
	defer func() { _ = st.Close() }()

	if err := st.DeleteRun(context.Background(), fs.Arg(0)); err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval delete: %v\n", err)
		return 2
	}
	fmt.Printf("deleted run %s\n", fs.Arg(0))
	return 0
}

func serveCmd(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8787", "listen address")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	root := fs.String("root", "cases", "cases root directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if _, _, err := cases.LoadAll(*root, cases.KindAll, ""); err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval serve: %v\n", err)
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval serve: %v\n", err)
		return 2
	}
	defer func() { _ = st.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Printf("flow-eval dashboard listening on http://%s (db: %s)\n", *addr, *dbPath)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           report.NewHandler(st, *root),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return 0
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "flow-eval serve: %v\n", err)
			return 2
		}
		return 0
	}
}

func casesCmd(args []string) int {
	fs := flag.NewFlagSet("cases", flag.ContinueOnError)
	kind := fs.String("cases-kind", cases.KindAll, "filter by case kind: all, generic, or prod")
	role := fs.String("role", "", "filter by role")
	root := fs.String("root", "cases", "cases directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	valid, invalid, err := cases.LoadAll(*root, *kind, *role)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval cases: %v\n", err)
		return 2
	}
	if *asJSON {
		if err := report.WriteJSON(os.Stdout, valid); err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval cases: %v\n", err)
			return 2
		}
	} else {
		var rows strings.Builder
		rows.WriteString("KIND\tROLE\tID\tTITLE\tTAGS\n")
		for _, c := range valid {
			fmt.Fprintf(&rows, "%s\t%s\t%s\t%s\t%s\n", c.Kind, c.Role, c.ID, c.Title, strings.Join(c.Tags, ","))
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		_, err := io.WriteString(tw, rows.String())
		if err := errors.Join(err, tw.Flush()); err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval cases: %v\n", err)
			return 2
		}
	}
	if len(invalid) > 0 {
		for _, e := range invalid {
			fmt.Fprintf(os.Stderr, "INVALID: %v\n", e)
		}
		return 1
	}
	return 0
}
