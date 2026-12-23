# flow-eval

Lightweight, self-contained evaluation runner for coding, code review, and visual-diff agents.
All runs, trials, and grades are stored in a local SQLite database (`data/eval.db`), with structured CLI output (`--json` supported) and a local web UI (`flow-eval serve`) for side-by-side diffs.

## Quick start

```bash
go build -o flow-eval ./cmd/flow-eval

# Inspect the self-contained eval cases
./flow-eval cases

# Run every generic suite, without and with flow, as one launch
./flow-eval run --model sonnet --effort low

# Run the prod cases, or both kinds
./flow-eval run --model sonnet --cases-kind prod
./flow-eval run --model sonnet --cases-kind all

# Run one suite, one side, or some cases
./flow-eval run --model haiku --role review
./flow-eval run --model haiku --flow          # only with flow; --flow=false: only without
./flow-eval run --model haiku --cases race-shared-map,lru-cache-eviction

# Browse runs and compare any two runs side by side
./flow-eval list
./flow-eval show <run-id>
./flow-eval diff <base-id> <cand-id>    # compares any two runs of the same case kind and role

# Judge the stored outputs again after a change to the labels or the judge's prompt
./flow-eval regrade <run-id>
./flow-eval regrade --all

# Launch the local SQLite-backed web dashboard & diff viewer
./flow-eval serve --addr 127.0.0.1:8787
```

## Commands

| Command | Purpose |
|---|---|
| `run` | Execute the cases of `--cases-kind generic\|prod\|all` (default `generic`) against `--harness claude\|agy` and store results + runtime prompt snapshots in SQLite. One command is one launch: it records every suite, first without flow (the basic prompts) and then with flow (`review-primary`, `implementer`, `visual-verify`). `--role impl\|review\|visual` narrows it to one suite, `--cases` to some cases, `--flow` to the flow side, and `--flow=false` to the basic side. `--flow-role <name>` (`implementer`, `review-primary`, `review-test-proof` or `visual-verify`) and `--prompt <path>` run one side of the suite named by `--role`. `/flow` prompts are captured live from `--agents ../agents` at run time: `skills/flow/worker-brief.md` (`implementer`), `review-primary.md`, `review-test-proof.md` or `visual-verifier.md` (`visual-verify`), each up to its `## In /flow` line, saved verbatim with the eval's input and output envelope. A file without that line fails the run. Review cases, and the defects named in visual ones, are graded by a judge model (`--judge-harness`, `--judge-model`, `--judge-effort`; default `claude`, `sonnet`, `low`), stored with the run. A cancelled launch keeps what it scored and is marked interrupted. |
| `regrade <run-id>...` | Judge the stored outputs of review and visual runs again, against the current labels, case descriptions and judge prompt, without running the tested models. `--all` takes every such run. See [Regrading](#regrading). Exits `0`, `1` when some trial kept its old grade, or `2` (error; nothing is judged when a run is unknown or an impl one). |
| `list` | List recorded runs with case kind, pass rate, mean score, model cost, judge cost, and average wall time. Supports `--cases-kind`, `--role` and `--json`. |
| `show <run-id>` | Print structured run summary, the judge and its cost, and per-case results, with the run's turns, tool calls, cached and thinking tokens, time split and exact model. Supports `--json`, which holds every trial's tool calls. |
| `diff <base> <cand>` | Side-by-side comparison across intersecting cases with score/pass/cost/wall deltas and case-level drill-down. Refuses runs of different roles or case kinds. Exits `0` (same/improved), `1` (regressed), or `2` (error, no shared or no scored cases, or `--strict` case mismatch). |
| `delete <run-id>` | Delete a run and its trials from SQLite. |
| `serve` | Serve the local web UI (`/` for the generic summary, `/prod/summary` for the prod one, `/history` for generic runs, `/prod` for prod runs, `/cases`, `/cases/{kind}/{suite}/{id}`, `/runs/{id}`, `/diff`, `/api/runs`, `/api/diff`) from SQLite and the cases under `--root`. |
| `cases` | List and validate all cases under `cases/`. Supports `--cases-kind`, `--role` and `--json`. |

## Web UI

Every page has the same header (Summary, History, Cases, Compare) and a title that says what the page answers. The first numbers are the ones that decide; the rest is folded and opens on a click. A dotted underline marks a shortened text that opens in full. From a page about prod cases, Summary, History and Compare lead to the prod ones.

### Summary

The Generic (`/`, the front page) and Prod (`/prod/summary`) pages answer which model to use, for each role on its own. Each covers only its own kind's cases, links only to those, and leaves out a role that has none; the two are never summed. They take each case's latest scored result per model (with its effort) and side, as health does.

- **Verdict**: of the models that pass the most cases with flow, the cheapest, with its price margin over the others that pass as many. When they all tie it says that quality cannot separate them. Only models with a flow result for every case that any model has run with flow are compared; the others are named with what they miss. There is no verdict with fewer than two such models, or when models tie and not every price of theirs is recorded.
- **Table**: a "no flow" and a "flow" row per model, cheapest with flow first: cases passed, cases better or worse than without flow, and the average model price (without the judge's) and time per case. Time and price differences are shown from 20% up, and only differences of 20% or more are coloured. Flow is compared with no flow over the cases that have a result on both sides; the row says so when that leaves some out.
- **Cases worth opening**: the cases some model or side did not pass with a full score, with the reason for the lowest one, linked to the case's page. For a review or a visual case the reason is what was counted against the defects it named, such as "1 false positive"; its full words open on a click.

On a phone each model's rows stack, so that price and time stay on screen.

One run per case is an early signal, not proof; the page says so. With a single case, as for impl in prod today, the verdict names it as the only one instead of counting.

### History

The Generic (`/history`) and Prod (`/prod`) pages show the same thing for their own cases, and are never summed:

- **Health**, the page's title: the share of cases passing, by each case's latest scored result per model and flow side. A partial run updates only the cases it ran. With `-k` above 1 a case passes when more than half of its scored trials pass. Every version of a model counts as that model, however it was passed: `sonnet` and `claude-sonnet-5-6` are one, `sonnet` at another effort is not. A model drops out when it has not run in the 30 days before the latest counted run, and a deleted case no longer counts.
- **Chart**: health after each run, in total or per suite and model. A suite's tab also charts each model's price and time per case: the average of one trial of each case, by the same latest results as health. Charts need a trend: until one line covers two different days, a role's tab lists each model's latest numbers instead, and the total shows none.
- **Runs**: one row per launch, without and with flow side by side, compared with the previous scored result of the same case, model and side. Each side of a row shows the average time and model price per case (one trial of each scored case, without the judge's price or trials lost to an infra error). Inside an expanded run, each suite has an **Open run** link per side to that run's page (`/runs/{id}`). Total prices, turns and tokens are folded under each suite and under the whole run. Time and price changes are named from 20% up. A run of a custom `--prompt` or of `review-test-proof` is listed with a note naming it, compared only with earlier runs of the same prompt or role, and left out of health and the charts.

**Cases** (`/cases`) opens the first case's page; its selector reaches every case, generic and prod. A case's name in an expanded run opens that case's page.

### One case

`/cases/{kind}/{suite}/{id}` shows one case over time. Two selectors pick the case and the model with its effort; `?model=sonnet-5.6&effort=low` in the address does the same, on `/cases` too.

- **Models**: `sonnet · low` holds every sonnet run, whether it was passed as `sonnet` or as an exact id. `sonnet-5.6 · low` holds the runs with a trial that reported 5.6, passed either way, and those passed as 5.6 that reported no model. A run passed as `sonnet` that recorded no exact version counts only for `sonnet`. `agy` never reports one, so its models have no exact choice. A model that has not run the case is marked "not run yet".
- **What the case asks for**, folded under the title, also says what is expected: the diff and its labelled defects, the task and its checks, or the two images, the verdict and the labelled defects.
- **Charts**, shown as on the history page once there is a trend: passing is the share of a model's last 5 scored trials on that side; price and time are each run's own average per trial. With a model picked, each exact version of it has a dashed line. Runs of a custom prompt or another flow role are listed but not charted.
- **Runs**: each result is compared with the previous one of the same model, however it was passed. Expanding a run shows each trial's outcome, output and tool calls, then, folded, its time, price, judge price, turns, tool calls, tokens and reported model per side, averaged over its trials.

### One run

`/runs/{id}` says how many of the cases it tried the run passed, and how many were not scored, with its average score, time per trial and model price. Each case has a line with the reason for its score and opens to its trials: the judge's verdict, what the agent did, output, patch and log. The judge's price, tokens, turns, exact model and prompt are folded under **Details**.

### Compare

**Compare** (`/diff`) says whether run B, the candidate, did better or worse than run A, the baseline, and on how many cases; when it did both, the title says "Mixed" and the line below it which run scores higher on average. Its numbers cover only the cases scored in both runs. Time, price and tokens are coloured from a 20% difference, the average score from more than 2 points. Every case opens to both runs' trials and, folded, its numbers side by side; the ones that are not the same are open. It compares any two runs of the same case kind and role, picked from two lists. It opens on the two newest; opened from a run's page, it has that run as run B and waits for you to pick run A.

A page shows the latest 200 launches.

### Judge

Review and visual cases use a judge, a model that matches the defects a trial named with the labelled ones. Its verdict, model, effort and price are kept with the run. The score is the F1 of the matched defects: it falls with each missed one and each false positive.

| Case | Passes when |
|---|---|
| Review with defects | none is missed and at least half of what it named is right (precision 0.5) |
| Review of a clean diff | nothing is named; each false positive takes 40 points |
| Visual, `mismatch` | the verdict is right, at least half of the labelled defects are matched, and precision is at least 0.5 |
| Visual, `match` | the verdict is right and no defect is named; each one named takes 40 points |

A visual case passes with some defects missed because it can have many small ones. A wrong visual verdict scores 0. The judge is called, and paid, only for a visual trial that rightly says `mismatch` and names something.

**Visual results from before this grading** counted the verdict alone, so naming none of the right defects still scored 100. They stay as they were unless regraded, and are not comparable with newer ones. The history and case pages never mark a result better or worse than one graded the other way. The summary, history, case, run and compare pages and `diff` say so where they show such results, but health, the charts, the summary's verdict and the deltas of `diff` still count them until the cases are run again or the results [regraded](#regrading). An old result is not affected when its verdict was wrong, or when it rightly said `match` and named nothing.


- **Prices**: a cost is the model's own, on the charts and in every comparison too. The judge's is shown beside it, on the history rows, in an expanded run of a case, on the run page, and in `list` and `show`.
- **Failed judge calls**: a trial whose judge call fails, or gives an answer without the matched defects and false positives, is not scored. A call that fails without reporting its price is "not recorded", never $0; a total with one shows the known part.
- **Missing tests**: an accurate finding that only reports missing tests counts neither as a match nor as a false positive, unless an expected label is itself about missing tests. One claiming tests are missing when the diff has them is a false positive.
- **Visual differences that are not defects**: the judge does not see the images. It gets the labels and the case's description; what the description calls test data or state counts neither as a match nor as a false positive. A finding that only restates the result (side effect) of a labelled defect, or of a difference the description says is not a defect, is not a false positive either.
- **Verdict**: on the run page, each graded trial lists the defects it found and missed, its false positives, and the judge's summary. Defects are described from the case's current `labels.json`; one no longer there shows only its id. Visual defects are numbered D1, D2 and so on by their place in that file.

In `--json` and the API, `cost_usd` and `total_cost_usd` are the model's cost and `judge_cost_usd` the judge's. `judge_cost_unknown: true` marks a failed judge call without a price; `judge_cost_usd` then holds only the known part.

### Regrading

After a change to a case's labels or description, or to the judge's prompt, `regrade` brings stored results up to date. It replaces each trial's pass, score, summary, verdict and judge's price in place; the old grade is not kept, and nothing the tested model did changes.

- **Judge**: each run keeps the judge it names. A visual run from before defects were graded names none; it gets the default one (`claude`, `sonnet`, `low`), and its results are then comparable with newer ones.
- **Left alone**: trials that were not scored, and impl runs. A trial whose judge call fails, or whose case no longer exists, keeps its old grade and is reported.
- **Paid**: every judge call is, up to one per scored trial. The run shows the price of the calls behind its present grades only.
- **Comparable runs**: results do not record which labels they were graded with. Regrade every run of a changed case (`--all`), or the others stay graded by the old labels. A case whose diff or images changed needs a new run instead: its stored outputs are about the old ones.

### What the agent did

Each trial keeps what its CLI reported while it ran, for both harnesses. The run page shows it per trial, with the list of tool calls collapsed, and in total; an expanded run on the history page has the totals per suite and for the whole run, folded.

- **Turns**: replies of the model, not user prompts. A subagent's own replies and tool calls are left out for `claude`; the call that started it is listed.
- **Tool calls**: name, input, output and duration, in order. At most 4 KB of each input and output is kept, with the full size noted.
- **Tokens**: cached tokens are part of the input tokens, thinking tokens part of the output tokens.
- **Time**: waiting on the model, and running tools. Tool calls made at once each count in full, so the two can add up to more than the wall time.
- **Model**: a run keeps the model name it was asked for (`model`), and each trial the one the CLI reported (`reported_model`). `claude` reports the exact id, such as `claude-sonnet-5-6`; `agy` only repeats the requested alias, and is labelled so.

What was not reported is "not recorded", never 0: the tokens, the model time and, when a tool call did not finish, the tool time of a trial cut short, which still keeps its turns and tool calls; and everything of a trial whose CLI printed nothing. A total covers the trials that have the value and says when some do not. `--json` and the API leave such fields out, and mark such a total `totals_incomplete: true`.

`agy` counts thinking tokens within its output tokens.

## Cases

Cases live in `cases/generic/` (invented) and `cases/prod/` (taken from real flow runs, each added by hand after approval).

### Generic (14 cases)

- **impl (5 cases):** `rate-limiter-burst`, `lru-cache-eviction`, `retry-backoff-context`, `json-patch-merge`, `csv-stream-filter` — tiny pure-Go fixtures with held-out tests, verified in <1s with `go vet` and `go test -race`.
- **review (5 cases):** `sql-injection-search`, `race-shared-map`, `partial-state-reset`, `auth-idor-bypass`, and `clean-pagination-refactor` (0-defect control case to catch false positives).
- **visual (4 cases):** `card-exact-match`, `button-bar-exact-match` (match controls), `header-wrong-color-and-spacing`, `chip-missing-border-and-shift` (mismatch cases).

### Prod (6 cases)

- **impl (1 case):** `race-plan-missing-runs-kotlin` — a Kotlin fixture graded by held-out checks and by the agent's own tests, each a plain `main()`. It needs `kotlinc` (`brew install kotlin`) and `java` on the `PATH`.
- **review (2 cases):** `kan-1264-cardio-kinds-shift`, `kan-1174-finish-no-shows` (one critical defect each).
- **visual (3 cases):** `kan-1290-ca5-change-days`, `kan-1293-cc71-cardio-builder`, `kan-1294-fv14-pick-template` (mismatch cases).

See [docs/cases.md](docs/cases.md) for how to write a case.

## Storage

Results live in `data/eval.db` (gitignored, configurable via `--db`). Nothing from runs is committed to git. The file is created when missing; one made by another version of flow-eval is refused.
