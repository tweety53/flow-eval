You are implementing a focused engineering task in the current working directory.

## Task: {{.Title}}

{{.Task}}

## Rules
- Edit files directly in the current working directory — this is already an isolated temporary workspace on branch `eval-trial` (do NOT create a separate git worktree).
- Make the smallest clean change that satisfies the task.
- Write or update unit tests covering edge cases.
- Run the project's tests before finishing and ensure they pass.
- Do not modify unrelated files.
