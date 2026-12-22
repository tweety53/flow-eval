package trace

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSum_TellsUnknownFromZero(t *testing.T) {
	zero, two, three := new(int64(0)), new(int64(2)), new(int64(3))
	for _, tc := range []struct {
		name string
		all  []Totals
		want Totals
	}{
		{"nothing", nil, Totals{}},
		{"none recorded", []Totals{{}, {}}, Totals{}},
		{"a known zero", []Totals{{Turns: zero}}, Totals{Turns: zero}},
		{"all recorded", []Totals{{Turns: two, ToolMS: two}, {Turns: three, ToolMS: zero}}, Totals{Turns: new(int64(5)), ToolMS: two}},
		{"one not recorded", []Totals{{Turns: two}, {}}, Totals{Turns: two, Incomplete: true}},
		{"a sum with a gap", []Totals{{Turns: two, Incomplete: true}, {Turns: three}}, Totals{Turns: new(int64(5)), Incomplete: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Sum(tc.all)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("sum = %+v, want %+v", got, tc.want)
			}
			if got.Recorded() != (tc.want != Totals{}) {
				t.Errorf("recorded = %v", got.Recorded())
			}
		})
	}
}

func TestBound_CutsBetweenCharacters(t *testing.T) {
	if s := strings.Repeat("a", MaxText); Bound(s) != s {
		t.Error("a text of the greatest length is cut")
	}
	got := Bound("a" + strings.Repeat("ж", MaxText))
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "\n… cut, 8193 bytes in all") {
		t.Errorf("cut text ends in %q", got[len(got)-40:])
	}
}
