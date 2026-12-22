package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveBasicAndFlow(t *testing.T) {
	pDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pDir, "review.md"), []byte("basic {{.Diff}}"), 0o644)

	basic, err := Resolve("review", "", "", pDir, "")
	if err != nil {
		t.Fatalf("Resolve basic: %v", err)
	}
	if basic.Text != "basic {{.Diff}}" || basic.Hash == "" {
		t.Fatalf("unexpected basic: %+v", basic)
	}

	aDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(aDir, "skills", "flow"), 0o755)
	_ = os.WriteFile(filepath.Join(aDir, "skills", "flow", "reviewers.md"), []byte("# Real Flow Reviewers\n"), 0o644)

	fl, err := Resolve("review", "review-primary", "", pDir, aDir)
	if err != nil {
		t.Fatalf("Resolve flow: %v", err)
	}
	if !strings.Contains(fl.Name, "skills/flow/reviewers.md#primary") {
		t.Fatalf("unexpected flow name: %q", fl.Name)
	}
	if !strings.Contains(fl.Text, "# Real Flow Reviewers") || !strings.Contains(fl.Text, "SLOT: primary") {
		t.Fatalf("flow text missing upstream content or slot: %q", fl.Text)
	}
}
