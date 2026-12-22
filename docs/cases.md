# Authoring Eval Cases

Every case is a self-contained directory under `cases/<kind>/<role>/<id>/` with zero external repo dependencies.

`<kind>` is decided by the folder:

- `generic`: invented cases that check a basic skill.
- `prod`: cases taken from real flow runs. See [Prod cases](#prod-cases).

An id must be unique across both kinds; the loader rejects a prod case that reuses a generic id.

## `impl` case

```text
cases/<kind>/impl/<id>/
  case.json     # id, role ("impl"), title, description, tags, verify ([]string), files ([]string)
  task.md       # concise engineering specification
  fixture/      # minimal project copied into a fresh git-initialized temp dir
  testdata/heldout/  # optional test files copied in during grading so the agent cannot weaken checks
```

## `review` case

```text
cases/<kind>/review/<id>/
  case.json     # id, role ("review"), title, description, tags
  diff.patch    # focused unified diff (40–100 lines)
  labels.json   # {"defects": [{"id": "D1", "file": "...", "line": 42, "severity": "critical|important", "summary": "..."}]}
```

Use `"defects": []` for clean-diff control cases to measure false-positive rate.

A judge model compares the review with these labels. The run page shows each defect's `id`, `summary`, `file`, `line` and `severity`
as found or missed, so write `summary` to be read on its own.

An accurate finding that only reports missing tests counts neither as a match nor as a false positive, unless a label is itself about
missing tests. One claiming tests are missing when the diff has them is a false positive.

## `visual` case

```text
cases/<kind>/visual/<id>/
  case.json     # id, role ("visual"), title, description, tags
  mockup.png    # reference design
  capture.png   # rendered capture
  labels.json   # {"verdict": "match"|"mismatch", "defects": [{"summary": "..."}]}
```

A `match` case lists no defects; a `mismatch` case lists at least one, each with a `summary`.

When a trial rightly says `mismatch`, a judge model compares the defects it named with these labels. The trial passes with at least
half of them matched and a precision of at least 0.5. The judge does not see the images, so:

- Write each `summary` to be understood on its own: which element, where, and how it departs from the mockup.
- Put one departure in each defect. One that joins several is matched when any of them is named.
- Name every difference that is test data or state in the `description` of `case.json`, and say that it is not a defect. The judge
  reads it, and does not count such a finding as a false positive. Any other finding that no label covers is one.
- Add new defects at the end. They are numbered D1, D2 and so on by their place, and stored results refer to those numbers.

## Prod cases

An agent writes a prod case by hand, and only when the operator asks for one and has approved that
case first. Nothing is collected or added automatically.

1. Show the operator the material (for a visual case, both images), the verdict, and the defects. Wait for approval.
2. Create `cases/prod/<role>/<id>/` with the files its role needs, listed above.
3. In `case.json`, set `id` (the directory name), `role`, `title`, and `source`:
   `{"repo": "<repository>", "change": "<Jira key, change name, or the fix commit when there is neither>"}`. The Prod page shows `source.repo`.
   Put the branch, the commit, and any difference that is test data rather than a defect in `description`; the judge of a visual case reads it.
4. In `labels.json`, list only the approved defects.
5. Validate, then commit. Do not run an eval on the case unless the operator asks for it.

[`kan-1290-ca5-change-days`](../cases/prod/visual/kan-1290-ca5-change-days/case.json) is an example.

## Validate

Validate all cases with:

```bash
go run ./cmd/flow-eval cases
```
