package cases

import (
	"path/filepath"
	"testing"
)

func TestLoadRepoCases(t *testing.T) {
	root := filepath.Join("..", "..", "cases")
	valid, invalid, err := LoadAll(root, "")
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
