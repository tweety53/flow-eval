package jsonmerge

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestHeldoutRFC7396Cases(t *testing.T) {
	tests := []struct {
		name   string
		target string
		patch  string
		want   string
	}{
		{"null deletes key", `{"a":"b","c":"d"}`, `{"c":null}`, `{"a":"b"}`},
		{"nested merge", `{"a":{"b":"c","d":"e"}}`, `{"a":{"b":"x","d":null}}`, `{"a":{"b":"x"}}`},
		{"array replaces", `{"a":["b","c"]}`, `{"a":["x"]}`, `{"a":["x"]}`},
		{"non-object patch replaces", `{"a":"b"}`, `["c"]`, `["c"]`},
		{"non-object target becomes object", `["a","b"]`, `{"c":"d"}`, `{"c":"d"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotBytes, err := MergePatch([]byte(tc.target), []byte(tc.patch))
			if err != nil {
				t.Fatalf("MergePatch: %v", err)
			}
			var got, want any
			if err := json.Unmarshal(gotBytes, &got); err != nil {
				t.Fatalf("unmarshal got: %v", err)
			}
			_ = json.Unmarshal([]byte(tc.want), &want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %s, want %s", gotBytes, tc.want)
			}
		})
	}
	if _, err := MergePatch([]byte(`{invalid`), []byte(`{}`)); err == nil {
		t.Fatal("expected error for invalid target JSON")
	}
}
