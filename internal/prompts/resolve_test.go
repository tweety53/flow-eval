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

	aDir := writeFlowPrompts(t, map[string]string{
		"worker-brief.md":    "# Implementer\n",
		"review-primary.md":  "# Primary Lens\n",
		"visual-verifier.md": "# Visual Lens\n",
	})
	for _, tt := range []struct{ role, flowRole, file, want string }{
		{"impl", "implementer", "skills/flow/worker-brief.md", "# Implementer\n"},
		{"review", "review-primary", "skills/flow/review-primary.md", "# Primary Lens\n"},
		{"visual", "visual-verify", "skills/flow/visual-verifier.md", "# Visual Lens\n"},
	} {
		got, err := Resolve(tt.role, tt.flowRole, "", pDir, aDir)
		if err != nil {
			t.Fatalf("Resolve(%s): %v", tt.flowRole, err)
		}
		if !strings.HasSuffix(got.Name, ":"+tt.file) {
			t.Errorf("Resolve(%s) name = %q, want %s", tt.flowRole, got.Name, tt.file)
		}
		if !strings.HasPrefix(got.Text, tt.want+"---\n") || strings.Contains(got.Text, "pipeline rules") {
			t.Errorf("Resolve(%s) text = %q, want only %q above the envelope", tt.flowRole, got.Text, tt.want)
		}
	}
}

// writeFlowPrompts creates an agents checkout whose /flow prompts hold the given text above the
// pipeline rules.
func writeFlowPrompts(t *testing.T, files map[string]string) string {
	t.Helper()
	aDir := t.TempDir()
	dir := filepath.Join(aDir, "skills", "flow")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"## In /flow\n\npipeline rules\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return aDir
}

// A renamed heading must not feed the pipeline rules into an eval.
func TestResolveFlowPromptWithoutHeading(t *testing.T) {
	aDir := writeFlowPrompts(t, nil)
	p := filepath.Join(aDir, "skills", "flow", "review-primary.md")
	if err := os.WriteFile(p, []byte("# Primary\n\n## In /flow runs\n\npipeline rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve("review", "review-primary", "", "", aDir)
	if err == nil || !strings.Contains(err.Error(), "skills/flow/review-primary.md") || !strings.Contains(err.Error(), "## In /flow") {
		t.Fatalf("Resolve error = %v, want the file and the missing heading named", err)
	}
}

// A flow review role reads its prompt from the agents checkout, so every reviewer
// that checkout ships must resolve and a deleted one must be refused by name.
func TestResolveReviewRoles(t *testing.T) {
	aDir := writeFlowPrompts(t, map[string]string{"review-primary.md": "# primary\n", "review-test-proof.md": "# test-proof\n"})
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
			if !strings.HasPrefix(got.Text, tt.want) {
				t.Errorf("Resolve(%s) text = %q, want it to start with %q", tt.role, got.Text, tt.want)
			}
		})
	}
}

func TestIsCustom(t *testing.T) {
	for name, want := range map[string]bool{
		"prompts/review.md": false,
		"agents@29c1a0a5f:skills/flow/review-primary.md": false,
		"prompts/visual.md":  true, // another role's prompt
		"/tmp/experiment.md": true,
	} {
		if got := IsCustom("review", name); got != want {
			t.Errorf("IsCustom(%q) = %v, want %v", name, got, want)
		}
	}
}
