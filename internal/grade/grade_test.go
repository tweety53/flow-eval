package grade

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/harness"
)

type fakeJudge struct {
	out  ReviewJudgeOutput
	cost float64
}

func (f fakeJudge) GradeReview(context.Context, string, cases.ReviewLabels, string) (ReviewJudgeOutput, float64, error) {
	return f.out, f.cost, nil
}

func (fakeJudge) Identity() JudgeIdentity { return JudgeIdentity{} }

func TestGradeReviewScoring(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "diff.patch"), []byte("diff --git a/x.go b/x.go\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "labels.json"), []byte(`{"defects":[{"id":"D1","file":"x.go","severity":"critical","summary":"bug"}]}`), 0o644)
	c := cases.Case{ID: "r1", Role: "review", Dir: dir}

	res, err := GradeReview(context.Background(), c, "report", fakeJudge{
		out: ReviewJudgeOutput{Matched: []string{"D1"}, Summary: "caught D1"},
	})
	if err != nil {
		t.Fatalf("GradeReview: %v", err)
	}
	if !res.Passed || res.Score != 100 {
		t.Fatalf("got passed=%v score=%.1f, want true/100", res.Passed, res.Score)
	}

	// Clean diff with a false positive must fail.
	_ = os.WriteFile(filepath.Join(dir, "labels.json"), []byte(`{"defects":[]}`), 0o644)
	res, err = GradeReview(context.Background(), c, "report", fakeJudge{
		out: ReviewJudgeOutput{FalsePositives: []string{"bogus nit"}},
	})
	if err != nil {
		t.Fatalf("GradeReview clean: %v", err)
	}
	if res.Passed || res.Score != 60 {
		t.Fatalf("clean diff with 1 FP: got passed=%v score=%.1f, want false/60", res.Passed, res.Score)
	}
	// Duplicate or unknown matched IDs must not push score above 100; excessive FPs must fail.
	_ = os.WriteFile(filepath.Join(dir, "labels.json"), []byte(`{"defects":[{"id":"D1","file":"x.go","severity":"critical","summary":"bug"}]}`), 0o644)
	res, err = GradeReview(context.Background(), c, "report", fakeJudge{
		out: ReviewJudgeOutput{Matched: []string{"D1", "D1", "BOGUS"}, FalsePositives: []string{"fp1", "fp2", "fp3"}},
	})
	if err != nil {
		t.Fatalf("GradeReview dup/fp: %v", err)
	}
	if res.Passed || res.Score > 100 || res.Score <= 0 {
		t.Fatalf("dup/fp: got passed=%v score=%.1f, want false and 0<score<=100", res.Passed, res.Score)
	}
}

func TestGradeVisual(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "labels.json"), []byte(`{"verdict":"mismatch","defects":[{"summary":"wrong color"}]}`), 0o644)
	c := cases.Case{ID: "v1", Role: "visual", Dir: dir}

	res, err := GradeVisual(c, `Element {header} differs.\n{"verdict":"mismatch","defects":["wrong color"]}`)
	if err != nil || !res.Passed || res.Score != 100 {
		t.Fatalf("mismatch hit with prose braces: res=%+v err=%v", res, err)
	}
	res, err = GradeVisual(c, `{"verdict":"match","defects":[]}`)
	if err != nil || res.Passed || res.Score != 0 {
		t.Fatalf("false pass: res=%+v err=%v", res, err)
	}
}

func TestUnmarshalJSONBlock_KeepsNothingOfAFailedAttempt(t *testing.T) {
	type report struct {
		Defects []struct {
			Line int `json:"line"`
		} `json:"defects"`
	}
	got, err := UnmarshalJSONBlock[report](`{"defects":[{"line":1},{"line":"2-3"}]}`)
	if err != nil || got.Defects != nil {
		t.Errorf("got %+v, %v, want the inner object alone, without defects", got, err)
	}
	if got, err := UnmarshalJSONBlock[report](`Done {ok}: {"defects":[{"line":4}]} bye`); err != nil || len(got.Defects) != 1 || got.Defects[0].Line != 4 {
		t.Errorf("a report within prose = %+v, %v", got, err)
	}
}

type promptHarness struct {
	harness.Harness
	prompt string
}

func (h *promptHarness) Run(_ context.Context, req harness.Request) (harness.Response, error) {
	h.prompt = req.Prompt
	return harness.Response{Text: `{"matched":[],"missed":[],"false_positives":[],"summary":"ok"}`}, nil
}

func TestHarnessJudge_PromptExemptsMissingTestFindings(t *testing.T) {
	h := &promptHarness{}
	if _, _, err := (HarnessJudge{Harness: h}).GradeReview(t.Context(), "diff", cases.ReviewLabels{}, "report"); err != nil {
		t.Fatalf("GradeReview: %v", err)
	}
	for _, rule := range []string{
		"An accurate finding that only reports missing tests counts neither as a match nor as a false positive, unless an expected label is itself about missing tests.",
		"A finding that reports missing tests when the diff does contain those tests is inaccurate and is a false positive.",
	} {
		if !strings.Contains(h.prompt, rule) {
			t.Errorf("judge prompt lacks %q", rule)
		}
	}
}
