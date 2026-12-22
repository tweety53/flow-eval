package cases

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRepoCases(t *testing.T) {
	root := filepath.Join("..", "..", "cases")
	valid, invalid, err := LoadAll(root, KindGeneric, "")
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(invalid) > 0 {
		t.Fatalf("invalid cases found: %v", invalid)
	}
	if len(valid) != 14 {
		t.Fatalf("loaded %d cases, want 14", len(valid))
	}
	byRole := map[string]int{}
	for _, c := range valid {
		byRole[c.Role]++
	}
	if byRole["impl"] != 5 || byRole["review"] != 5 || byRole["visual"] != 4 {
		t.Fatalf("unexpected role counts: %v", byRole)
	}
}

func TestLoadRepoProdCases(t *testing.T) {
	valid, invalid, err := LoadAll(filepath.Join("..", "..", "cases"), KindProd, "")
	if err != nil || len(invalid) > 0 {
		t.Fatalf("LoadAll: err=%v invalid=%v", err, invalid)
	}
	byRole := map[string]int{}
	for _, c := range valid {
		byRole[c.Role]++
		if c.Source.Repo == "" {
			t.Errorf("prod case %s names no source repository", c.ID)
		}
	}
	if want := map[string]int{"impl": 1, "review": 2, "visual": 3}; !maps.Equal(byRole, want) {
		t.Errorf("prod cases by role = %v, want %v", byRole, want)
	}
}

func TestFilterCases(t *testing.T) {
	cs := []Case{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	got, err := Filter(cs, "c, a")
	if err != nil {
		t.Fatalf("Filter: %v", err)
	}
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "c" {
		t.Fatalf("got %+v", got)
	}
	if _, err := Filter(cs, "missing"); err == nil {
		t.Fatal("expected error for unknown case id")
	}
}

// writeVisual writes a visual case directory.
func writeVisual(t *testing.T, root, kind, id, caseJSON string) {
	t.Helper()
	dir := filepath.Join(root, kind, "visual", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"case.json":   caseJSON,
		"mockup.png":  "png",
		"capture.png": "png",
		"labels.json": `{"verdict":"mismatch","defects":[{"summary":"row pitch"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadAll_SplitsKindsByFolder(t *testing.T) {
	root := t.TempDir()
	writeVisual(t, root, "generic", "g1", `{"id":"g1","role":"visual","title":"G"}`)
	writeVisual(t, root, "prod", "p1", `{"id":"p1","role":"visual","title":"P","source":{"repo":"gymie","change":"kan-1"}}`)
	for _, tc := range []struct {
		kind string
		want string
	}{
		{"generic", "generic/g1"},
		{"prod", "prod/p1"},
		{"all", "generic/g1 prod/p1"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			valid, invalid, err := LoadAll(root, tc.kind, "")
			if err != nil || len(invalid) > 0 {
				t.Fatalf("LoadAll: err=%v invalid=%v", err, invalid)
			}
			var got []string
			for _, c := range valid {
				got = append(got, c.Kind+"/"+c.ID)
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("got %q, want %q", s, tc.want)
			}
		})
	}
	if _, _, err := LoadAll(root, "basic", ""); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

func TestLoadAll_RejectsAnIDUsedByBothKinds(t *testing.T) {
	root := t.TempDir()
	writeVisual(t, root, "generic", "same", `{"id":"same","role":"visual","title":"G"}`)
	writeVisual(t, root, "prod", "same", `{"id":"same","role":"visual","title":"P"}`)
	for _, kind := range []string{"generic", "prod", "all"} {
		_, invalid, err := LoadAll(root, kind, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(invalid) != 1 || !strings.Contains(invalid[0].Error(), "already used") {
			t.Errorf("kind %s: invalid = %v, want one duplicate id", kind, invalid)
		}
	}
}

func TestRepoReviewPatchesParse(t *testing.T) {
	patches, err := filepath.Glob(filepath.Join("..", "..", "cases", "*", "review", "*", "diff.patch"))
	if err != nil || len(patches) == 0 {
		t.Fatalf("no review patches found: %v", err)
	}
	for _, patch := range patches {
		t.Run(filepath.Base(filepath.Dir(patch)), func(t *testing.T) {
			abs, err := filepath.Abs(patch)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "git", "apply", "--numstat", abs)
			// Inside a repository git skips paths outside the working directory.
			cmd.Dir = t.TempDir()
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git apply --numstat: %v: %s", err, out)
			}
			// A hunk header that undercounts still parses: git drops the lines past the count.
			var added, deleted int
			for line := range strings.Lines(string(out)) {
				var a, d int
				if _, err := fmt.Sscan(line, &a, &d); err != nil {
					t.Fatalf("numstat line %q: %v", line, err)
				}
				added, deleted = added+a, deleted+d
			}
			body, err := os.ReadFile(patch)
			if err != nil {
				t.Fatal(err)
			}
			var wantAdded, wantDeleted int
			inHunk := false
			for line := range strings.Lines(string(body)) {
				switch {
				case strings.HasPrefix(line, "diff "):
					inHunk = false
				case strings.HasPrefix(line, "@@"):
					inHunk = true
				case inHunk && line[0] == '+':
					wantAdded++
				case inHunk && line[0] == '-':
					wantDeleted++
				}
			}
			if added != wantAdded || deleted != wantDeleted {
				t.Errorf("git reads +%d -%d, patch holds +%d -%d: wrong hunk header", added, deleted, wantAdded, wantDeleted)
			}
		})
	}
}

func TestLoadAll_RejectsAVisualDefectWithoutASummary(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, KindGeneric, "visual", "v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"case.json": `{"id":"v","role":"visual","title":"V"}`, "mockup.png": "m", "capture.png": "c",
		"labels.json": `{"verdict":"mismatch","defects":[{"summary":"a"},{"summary":" "}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, invalid, err := LoadAll(root, KindGeneric, "visual")
	if err != nil || len(invalid) != 1 || !strings.Contains(invalid[0].Error(), "every defect needs a summary") {
		t.Errorf("invalid = %v, %v, want the blank defect named", invalid, err)
	}
}
