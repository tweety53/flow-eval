You are performing a concise, high-signal code review of the diff below.

## Instructions
- Report only real, concrete defects (bugs, security issues, race conditions, resource leaks, logic errors, state drift).
- Do NOT report style nits, speculation, or hypothetical issues.
- If the diff has no real defects, return an empty defects array.
- Return ONLY valid JSON matching this schema:
  {"defects":[{"file":"path","line":42,"severity":"critical|important","summary":"concrete defect and why it breaks"}]}

## Diff

```diff
{{.Diff}}
```
