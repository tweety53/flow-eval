// Command flow-eval runs lightweight, self-contained agent evals, stores structured results in
// SQLite, and renders clean terminal diffs and a local web viewer.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/harness"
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
	{"run", "run eval cases for a role and store results in SQLite", runCmd},
	{"list", "list recorded runs with pass rate, score, cost, and baseline", listCmd},
	{"show", "show structured summary and per-case results for a run", showCmd},
	{"diff", "compare two runs (or a run against its role baseline)", diffCmd},
	{"baseline", "baseline set <run-id>: mark a run as its role's baseline", baselineCmd},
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
	fmt.Fprintln(w, "usage: flow-eval <command> [flags]")
	fmt.Fprintln(w, "\ncommands:")
	for _, c := range commands {
		fmt.Fprintf(w, "  %-10s %s\n", c.name, c.summary)
	}
}

func runCmd(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	role := fs.String("role", "", "role: impl, review, or visual")
	useFlow := fs.Bool("flow", false, "use the default /flow prompt for --role (implementer, review-primary, or visual-verify)")
	flowRole := fs.String("flow-role", "", "specific /flow role prompt (implementer, review-primary, review-principles, review-failure-modes, visual-verify)")
	harnessName := fs.String("harness", "claude", "harness: claude or agy")
	model := fs.String("model", "", "model name (e.g. sonnet, haiku, opus)")
	effort := fs.String("effort", "low", "effort level")
	k := fs.Int("k", 1, "trials per case")
	parallel := fs.Int("parallel", 2, "concurrent trials")
	only := fs.String("cases", "", "comma-separated case IDs (default: all for role)")
	root := fs.String("root", "cases", "cases root directory")
	promptPath := fs.String("prompt", "", "custom prompt template path (default: prompts/<role>.md)")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	judgeHarnessName := fs.String("judge-harness", "claude", "harness used by the review judge: claude or agy")
	judgeModel := fs.String("judge-model", "sonnet", "model used by the review judge")
	judgeEffort := fs.String("judge-effort", "low", "effort used by the review judge")
	notes := fs.String("notes", "", "optional run note")
	timeout := fs.Duration("timeout", 5*time.Minute, "per-trial timeout")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *role == "" || *model == "" {
		fmt.Fprintln(os.Stderr, "flow-eval run: --role and --model are required")
		fs.Usage()
		return 2
	}
	h, err := harness.New(*harnessName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	loaded, invalid, err := cases.LoadAll(*root, *role)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	if len(invalid) > 0 {
		for _, e := range invalid {
			fmt.Fprintf(os.Stderr, "invalid case: %v\n", e)
		}
		return 2
	}
	selected, err := cases.Filter(loaded, *only)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	if len(selected) == 0 {
		fmt.Fprintf(os.Stderr, "flow-eval run: no cases found for role %q in %s\n", *role, *root)
		return 2
	}
	resolvedFlowRole := strings.TrimSpace(*flowRole)
	if *useFlow && resolvedFlowRole == "" {
		resolvedFlowRole = defaultFlowRole(*role)
	}
	pPath := *promptPath
	if pPath == "" {
		if resolvedFlowRole != "" {
			pPath = filepath.Join("prompts", "flow", resolvedFlowRole+".md")
		} else {
			pPath = filepath.Join("prompts", *role+".md")
		}
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	defer st.Close()

	var judge grade.Judge
	if *role == "review" {
		jh, err := harness.New(*judgeHarnessName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval run: invalid --judge-harness: %v\n", err)
			return 2
		}
		judge = grade.HarnessJudge{
			Harness: jh,
			Model:   *judgeModel,
			Effort:  *judgeEffort,
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	id, err := run.Execute(ctx, run.Config{
		Role:       *role,
		FlowRole:   resolvedFlowRole,
		Harness:    h,
		Model:      *model,
		Effort:     *effort,
		PromptPath: pPath,
		K:          *k,
		Parallel:   *parallel,
		Timeout:    *timeout,
		Cases:      selected,
		Store:      st,
		Judge:      judge,
		Notes:      *notes,
		OnProgress: func(done, total int, t store.Trial) {
			status := "PASS"
			if t.InfraError {
				status = "INFRA"
			} else if !t.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(os.Stderr, "[%d/%d] %s #%d: %s (%.1f, %.1fs)\n",
				done, total, t.CaseID, t.TrialNum, status, t.Score, float64(t.WallMS)/1000)
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	detail, err := st.GetRun(context.Background(), id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval run: %v\n", err)
		return 2
	}
	fmt.Println()
	report.WriteRunDetail(os.Stdout, detail)
	return 0
}

func defaultFlowRole(role string) string {
	switch role {
	case "impl":
		return "implementer"
	case "review":
		return "review-primary"
	case "visual":
		return "visual-verify"
	default:
		return ""
	}
}

func listCmd(args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	role := fs.String("role", "", "filter by role")
	limit := fs.Int("limit", 50, "max runs to show")
	asJSON := fs.Bool("json", false, "output JSON")
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval list: %v\n", err)
		return 2
	}
	defer st.Close()

	runs, err := st.ListRuns(context.Background(), *role, *limit)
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
	report.WriteRunList(os.Stdout, runs)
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
	defer st.Close()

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
	report.WriteRunDetail(os.Stdout, detail)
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
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fmt.Fprintln(os.Stderr, "usage: flow-eval diff [--margin 2.0] [--strict] [--json] [<base-id>] <cand-id>")
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval diff: %v\n", err)
		return 2
	}
	defer st.Close()

	ctx := context.Background()
	var baseID, candID string
	if fs.NArg() == 1 {
		candID = fs.Arg(0)
		detail, err := st.GetRun(ctx, candID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval diff: %v\n", err)
			return 2
		}
		baseID, err = st.GetBaseline(ctx, detail.Summary.Role)
		if err != nil {
			fmt.Fprintf(os.Stderr, "flow-eval diff: %v (pass both <base-id> and <cand-id>)\n", err)
			return 2
		}
	} else {
		baseID, candID = fs.Arg(0), fs.Arg(1)
	}

	diff, err := st.DiffRuns(ctx, baseID, candID, *margin)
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
		report.WriteRunDiff(os.Stdout, diff)
	}
	if diff.Verdict == "regressed" {
		return 1
	}
	return 0
}

func baselineCmd(args []string) int {
	fs := flag.NewFlagSet("baseline", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB, "SQLite database path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 2 || fs.Arg(0) != "set" {
		fmt.Fprintln(os.Stderr, "usage: flow-eval baseline set <run-id>")
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval baseline: %v\n", err)
		return 2
	}
	defer st.Close()

	role, err := st.SetBaseline(context.Background(), fs.Arg(1), time.Now())
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval baseline: %v\n", err)
		return 2
	}
	fmt.Printf("baseline for %s set to %s\n", role, fs.Arg(1))
	return 0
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
	defer st.Close()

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
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "flow-eval serve: %v\n", err)
		return 2
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Printf("flow-eval dashboard listening on http://%s (db: %s)\n", *addr, *dbPath)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           report.NewHandler(st),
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
	role := fs.String("role", "", "filter by role")
	root := fs.String("root", "cases", "cases directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	valid, invalid, err := cases.LoadAll(*root, *role)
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
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ROLE\tID\tTITLE\tTAGS")
		for _, c := range valid {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.Role, c.ID, c.Title, strings.Join(c.Tags, ","))
		}
		tw.Flush()
	}
	if len(invalid) > 0 {
		for _, e := range invalid {
			fmt.Fprintf(os.Stderr, "INVALID: %v\n", e)
		}
		return 1
	}
	return 0
}
