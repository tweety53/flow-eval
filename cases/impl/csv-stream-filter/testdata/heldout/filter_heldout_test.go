package csvfilter

import (
	"bytes"
	"strings"
	"testing"
)

func TestHeldoutQuotedAndErrors(t *testing.T) {
	in := "name,city,status\n\"Doe, Jane\",\"Athens, GR\",active\nBob,Rome,inactive\n"
	var out bytes.Buffer
	err := FilterCSV(strings.NewReader(in), &out, "status", func(v string) bool { return v == "active" })
	if err != nil {
		t.Fatalf("FilterCSV: %v", err)
	}
	want := "name,city,status\n\"Doe, Jane\",\"Athens, GR\",active\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}

	out.Reset()
	if err := FilterCSV(strings.NewReader("a,b\n1,2\n"), &out, "missing", func(string) bool { return true }); err == nil {
		t.Fatal("expected error for missing column")
	}

	out.Reset()
	if err := FilterCSV(strings.NewReader(""), &out, "a", func(string) bool { return true }); err != nil {
		t.Fatalf("empty input returned error: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("empty input wrote %q", out.String())
	}
}
