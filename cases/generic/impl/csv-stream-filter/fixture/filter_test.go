package csvfilter

import (
	"bytes"
	"strings"
	"testing"
)

func TestFilterBasic(t *testing.T) {
	in := "name,role\nalice,admin\nbob,user\n"
	var out bytes.Buffer
	if err := FilterCSV(strings.NewReader(in), &out, "role", func(v string) bool { return v == "admin" }); err != nil {
		t.Fatalf("FilterCSV: %v", err)
	}
	want := "name,role\nalice,admin\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}
