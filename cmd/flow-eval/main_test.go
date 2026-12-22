package main

import (
	"path/filepath"
	"testing"
)

func TestDispatchCasesAndHelp(t *testing.T) {
	if code := dispatch([]string{"--help"}); code != 0 {
		t.Fatalf("--help exited %d, want 0", code)
	}
	root := filepath.Join("..", "..", "cases")
	if code := dispatch([]string{"cases", "--root", root}); code != 0 {
		t.Fatalf("cases exited %d, want 0", code)
	}
	if code := dispatch([]string{"unknown"}); code != 2 {
		t.Fatalf("unknown command exited %d, want 2", code)
	}
}
