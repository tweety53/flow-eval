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
	_ = os.MkdirAll(filepath.Join(aDir, "skills", "flow", "implementers"), 0o755)
	_ = os.MkdirAll(filepath.Join(aDir, "skills", "flow", "visual"), 0o755)
	_ = os.WriteFile(filepath.Join(aDir, "skills", "flow", "reviewers", "common.md"), []byte("# Common Rules\n"), 0o644)
	_ = os.WriteFile(filepath.Join(aDir, "skills", "flow", "reviewers", "primary.md"), []byte("# Primary Lens\n"), 0o644)
	_ = os.WriteFile(filepath.Join(aDir, "skills", "flow", "visual", "verifier.md"), []byte("# Visual Lens\n"), 0o644)
	_ = os.WriteFile(filepath.Join(aDir, "skills", "flow", "implementers", "implement.md"), []byte("# Pure Implementer\n"), 0o644)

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

	implP, err := Resolve("impl", "implementer", "", pDir, aDir)
	if err != nil || !strings.Contains(implP.Text, "# Pure Implementer") {
		t.Fatalf("Resolve impl: %+v err=%v", implP, err)
	}
	visP, err := Resolve("visual", "visual-verify", "", pDir, aDir)
	if err != nil || !strings.Contains(visP.Text, "# Visual Lens") {
		t.Fatalf("Resolve visual: %+v err=%v", visP, err)
	}
}

// A flow review role reads its prompt from the agents checkout, so every reviewer
// that checkout ships must resolve and a deleted one must be refused by name.
func TestResolveReviewRoles(t *testing.T) {
	aDir := t.TempDir()
	dir := filepath.Join(aDir, "skills", "flow", "reviewers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"common", "primary", "test-proof"} {
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		role    string
		want    string
		wantErr string
	}{
		{role: "review-primary", want: "# primary\n"},
		{role: "review-test-proof", want: "# test-proof\n"},
		{role: "review-mutation", wantErr: `unknown --flow-role "review-mutation"`},
	}
	for _, tt := range tests {
		t.Run(tt.role, func(t *testing.T) {
			got, err := Resolve("review", tt.role, "", "", aDir)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Resolve(%s) error = %v, want %q", tt.role, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve(%s): %v", tt.role, err)
			}
			if !strings.HasPrefix(got.Text, "# common\n") || !strings.Contains(got.Text, tt.want) {
				t.Errorf("Resolve(%s) text = %q, want common then %q", tt.role, got.Text, tt.want)
			}
		})
	}
}

func TestIsCustom(t *testing.T) {
	for name, want := range map[string]bool{
		"":                  false,
		"prompts/review.md": false,
		"agents@29c1a0a5f:skills/flow/reviewers/primary.md": false,
		"prompts/visual.md":  true, // another role's prompt
		"/tmp/experiment.md": true,
	} {
		if got := IsCustom("review", name); got != want {
			t.Errorf("IsCustom(%q) = %v, want %v", name, got, want)
		}
	}
}
