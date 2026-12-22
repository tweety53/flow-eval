package jsonmerge

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMergeBasic(t *testing.T) {
	got, err := MergePatch([]byte(`{"a":"b"}`), []byte(`{"a":"c"}`))
	if err != nil {
		t.Fatalf("MergePatch: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(m, map[string]any{"a": "c"}) {
		t.Fatalf("got %v, want {a: c}", m)
	}
}
