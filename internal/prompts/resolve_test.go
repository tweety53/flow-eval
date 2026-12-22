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
	_ = os.MkdirAll(filepath.Join(aDir, "skills", "flow", "reviewers"), 0o755)
	_ = os.WriteFile(filepath.Join(aDir, "skills", "flow", "reviewers", "common.md"), []byte("# Common Rules\n"), 0o644)
	_ = os.WriteFile(filepath.Join(aDir, "skills", "flow", "reviewers", "primary.md"), []byte("# Primary Lens\n"), 0o644)

	fl, err := Resolve("review", "review-primary", "", pDir, aDir)
	if err != nil {
		t.Fatalf("Resolve flow: %v", err)
	}
	if !strings.Contains(fl.Name, "skills/flow/reviewers/primary.md") {
		t.Fatalf("unexpected flow name: %q", fl.Name)
	}
	if !strings.Contains(fl.Text, "# Common Rules") || !strings.Contains(fl.Text, "# Primary Lens") {
		t.Fatalf("flow text missing common or lens content: %q", fl.Text)
	}
}
