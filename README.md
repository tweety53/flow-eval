# flow-eval

Lightweight, self-contained evaluation runner for coding, code review, and visual-diff agents.
All runs, trials, grades, and baselines are stored in a local SQLite database (`data/eval.db`), with structured CLI output (`--json` supported) and a local web UI (`flow-eval serve`) for side-by-side diffs.

## Quick start

```bash
go build -o flow-eval ./cmd/flow-eval

# Inspect the 14 built-in self-contained eval cases
./flow-eval cases

# Run an eval suite (impl, review, or visual)
./flow-eval run --role impl --model sonnet --effort low -k 1
./flow-eval run --role review --model haiku --effort low -k 1
./flow-eval run --role visual --model sonnet --effort low -k 1

# Browse runs and compare any two runs side by side
./flow-eval list
./flow-eval show <run-id>
./flow-eval baseline set <run-id>
./flow-eval diff <cand-id>              # compares against the role's baseline
./flow-eval diff <base-id> <cand-id>    # compares any two runs of the same role

# Launch the local SQLite-backed web dashboard & diff viewer
./flow-eval serve --addr 127.0.0.1:8787
```

## Commands

| Command | Purpose |
|---|---|
| `run` | Execute cases for `--role impl\|review\|visual` against `--harness claude\|agy` and store results + runtime prompt snapshot in SQLite. Pass `--flow` (or `--flow-role <name>`: `implementer`, `review-primary`, `review-test-proof` or `visual-verify`) to capture the live `/flow` prompt directly from `--agents ../agents` at run time and save it verbatim to the store. |
| `list` | List recorded runs with pass rate, mean score, total cost, average wall time, and baseline badge. Supports `--role` and `--json`. |
| `show <run-id>` | Print structured run summary and per-case results. Supports `--json`. |
| `diff [<base>] <cand>` | Side-by-side comparison across intersecting cases with score/pass/cost/wall deltas and case-level drill-down. Exits `0` (same/improved), `1` (regressed), or `2` (error / `--strict` case mismatch). |
| `baseline set <run-id>` | Mark a run as the baseline for its role. |
| `delete <run-id>` | Delete a run and its trials from SQLite. |
| `serve` | Serve the local web UI (`/`, `/runs/{id}`, `/diff`, `/api/runs`, `/api/diff`) directly from SQLite. |
| `cases` | List and validate all cases under `cases/`. |

## Built-in eval suite (14 self-contained cases)

- **impl (5 cases):** `rate-limiter-burst`, `lru-cache-eviction`, `retry-backoff-context`, `json-patch-merge`, `csv-stream-filter` — tiny pure-Go fixtures with held-out tests, verified in <1s with `go vet` and `go test -race`.
- **review (5 cases):** `sql-injection-search`, `race-shared-map`, `partial-state-reset`, `auth-idor-bypass`, and `clean-pagination-refactor` (0-defect control case to catch false positives).
- **visual (4 cases):** `card-exact-match`, `button-bar-exact-match` (match controls), `header-wrong-color-and-spacing`, `chip-missing-border-and-shift` (mismatch cases).

See [docs/cases.md](docs/cases.md) for how to add a new case in under 2 minutes.

## Storage

Results live in `data/eval.db` (gitignored, configurable via `--db`). Nothing from runs is committed to git.
