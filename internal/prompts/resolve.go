// Package prompts resolves basic, custom, or live /flow prompts from the agents checkout at run
// time so every run stores an exact, verbatim prompt snapshot in SQLite.
package prompts

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Resolved is the runtime-captured prompt snapshot for a run.
type Resolved struct {
	Name string // human-readable source, e.g. "prompts/review.md" or "agents@5b6f316c0:skills/flow/reviewers.md#primary"
	Hash string // hex SHA256 of Text
	Text string // exact prompt template text stored in SQLite
}

// DefaultFlowRole returns the default /flow role name for a given eval role.
func DefaultFlowRole(role string) string {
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

// _flowPrefix starts the name of every prompt captured from the agents checkout.
const _flowPrefix = "agents@"

// IsCustom reports whether name, a Resolved.Name stored for a run of role, came from a custom path
// rather than the basic or a /flow prompt. A run stored without a name is not custom.
func IsCustom(role, name string) bool {
	return name != "" && !strings.HasPrefix(name, _flowPrefix) && name != filepath.Join("prompts", role+".md")
}

// Resolve captures the prompt text at run time:
//   - If customPath is set, reads customPath verbatim.
//   - Else if flowRole is set, reads the live /flow prompt file(s) from agentsDir, stamps the
//     agents git commit SHA (plus -dirty if modified), and appends the eval input/output envelope.
//   - Else reads the basic prompt at filepath.Join(promptsDir, role+".md").
func Resolve(role, flowRole, customPath, promptsDir, agentsDir string) (Resolved, error) {
	if customPath != "" {
		raw, err := os.ReadFile(customPath)
		if err != nil {
			return Resolved{}, fmt.Errorf("read prompt %s: %w", customPath, err)
		}
		return wrap(customPath, string(raw)), nil
	}
	if flowRole == "" {
		p := filepath.Join(promptsDir, role+".md")
		raw, err := os.ReadFile(p)
		if err != nil {
			return Resolved{}, fmt.Errorf("read basic prompt %s: %w", p, err)
		}
		return wrap(p, string(raw)), nil
	}
	return resolveFlow(role, flowRole, agentsDir)
}

func resolveFlow(role, flowRole, agentsDir string) (Resolved, error) {
	if agentsDir == "" {
		agentsDir = "../agents"
	}
	sha := gitStamp(agentsDir)

	var files []string
	var suffix string
	var label string

	switch flowRole {
	case "implementer":
		files = []string{"skills/flow/implementers/implement.md"}
		label = "skills/flow/implementers/implement.md"
		suffix = `
---
## Task: {{.Title}}

{{.Task}}

Edit files directly in the current working directory (already an isolated workspace on branch ` + "`eval-trial`" + `; do NOT create a separate git worktree) and run the project's tests before finishing.
`
	case "review-primary", "review-test-proof":
		lens := strings.TrimPrefix(flowRole, "review-")
		files = []string{"skills/flow/reviewers/common.md", "skills/flow/reviewers/" + lens + ".md"}
		label = "skills/flow/reviewers/" + lens + ".md"
		suffix = `
---
## Eval Output Format
Return ONLY valid JSON matching this schema:
{"defects":[{"file":"path","line":42,"severity":"critical|important","summary":"concrete defect and why it breaks"}]}

## Diff

` + "```diff\n{{.Diff}}\n```" + `
`
	case "visual-verify":
		files = []string{"skills/flow/visual/verifier.md"}
		label = "skills/flow/visual/verifier.md"
		suffix = `
---
## Pair to Compare
- Mockup: {{.Mockup}}
- Capture: {{.Capture}}

Return ONLY valid JSON matching this schema:
{"verdict":"match|mismatch","defects":["short description of each visual difference"]}
`
	default:
		return Resolved{}, fmt.Errorf("unknown --flow-role %q for role %q", flowRole, role)
	}

	var b strings.Builder
	for i, rel := range files {
		raw, err := os.ReadFile(filepath.Join(agentsDir, filepath.FromSlash(rel)))
		if err != nil {
			return Resolved{}, fmt.Errorf("capture flow prompt %s from %s: %w", rel, agentsDir, err)
		}
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.Write(raw)
	}
	b.WriteString(suffix)

	name := fmt.Sprintf(_flowPrefix+"%s:%s", sha, label)
	return wrap(name, b.String()), nil
}

func wrap(name, text string) Resolved {
	sum := sha256.Sum256([]byte(text))
	return Resolved{
		Name: name,
		Hash: hex.EncodeToString(sum[:]),
		Text: text,
	}
}

func gitStamp(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	sha := strings.TrimSpace(string(out))
	if st, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output(); err == nil && len(strings.TrimSpace(string(st))) > 0 {
		sha += "-dirty"
	}
	return sha
}
