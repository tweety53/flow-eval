package cases

import (
	"os"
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
	for _, c := range valid {
		if c.Source.Repo == "" {
			t.Errorf("prod case %s names no source repository", c.ID)
		}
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
