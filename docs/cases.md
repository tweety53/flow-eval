# Authoring Eval Cases

Every case is a self-contained directory under `cases/<role>/<id>/` with zero external repo dependencies.

## `impl` case

```text
cases/impl/<id>/
  case.json     # id, role ("impl"), title, description, tags, verify ([]string), files ([]string)
  task.md       # concise engineering specification
  fixture/      # minimal project copied into a fresh git-initialized temp dir
  testdata/heldout/  # optional test files copied in during grading so the agent cannot weaken checks
```

## `review` case

```text
cases/review/<id>/
  case.json     # id, role ("review"), title, description, tags
  diff.patch    # focused unified diff (40–100 lines)
  labels.json   # {"defects": [{"id": "D1", "file": "...", "line": 42, "severity": "critical|important", "summary": "..."}]}
```

Use `"defects": []` for clean-diff control cases to measure false-positive rate.

## `visual` case

```text
cases/visual/<id>/
  case.json     # id, role ("visual"), title, description, tags
  mockup.png    # reference design
  capture.png   # rendered capture
  labels.json   # {"verdict": "match"|"mismatch", "defects": [{"summary": "..."}]}
```

Validate all cases with:

```bash
go run ./cmd/flow-eval cases
```
