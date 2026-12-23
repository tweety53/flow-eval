package report

import (
	"cmp"
	json "encoding/json/v2"
	"fmt"
	"log/slog"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/store"
)

const (
	_judgeNote       = "Price leaves out the judge."
	_verdictOnlyNote = "Some visual results count the verdict alone, from before the defects named were graded: they are not comparable with newer ones."
)

// judged reports whether a judge graded r. Visual runs from before their defects were graded name none.
func judged(r store.Run) bool {
	return r.Role == "review" || r.Role == "visual" && (r.JudgeHarness != "" || r.JudgeModel != "")
}

// verdictOnly reports whether t is a visual trial that passed on its verdict, with the defects it
// named left ungraded.
func verdictOnly(t store.Trial) bool {
	if !t.Passed || t.DetailsJSON == "" {
		return false
	}
	var d grade.VisualDetails
	return json.Unmarshal([]byte(t.DetailsJSON), &d) == nil && d.VerdictOnly()
}

// judgeLine is the judge's price as the history shows it, "" when no judge was paid.
func judgeLine(c store.Cost) string {
	if c.JudgeCostUSD > 0 || c.JudgeCostUnknown {
		return "judge " + knownPart(c, price)
	}
	return ""
}

// judgeCost is the judge's price in full, "" for a run without a judge.
func judgeCost(r store.Run, c store.Cost) string {
	if !judged(r) {
		return ""
	}
	return knownPart(c, money)
}

// knownPart formats the judge's price, saying so where all or some of it is unknown.
func knownPart(c store.Cost, format func(float64) string) string {
	switch {
	case !c.JudgeCostUnknown:
		return format(c.JudgeCostUSD)
	case c.JudgeCostUSD == 0:
		return _notRecorded
	default:
		return format(c.JudgeCostUSD) + ", some " + _notRecorded
	}
}

// judgeName is the model and effort of the judge that graded r.
func judgeName(r store.Run) string {
	return cmp.Or(modelLabel(r.JudgeModel, r.JudgeEffort), "default model")
}

func money(v float64) string { return fmt.Sprintf("$%.4f", v) }

// verdictView is how the defects one trial reported were graded.
type verdictView struct {
	Found, Missed  []cases.ReviewDefect
	FalsePositives []string
}

// loadDefects reads the labelled defects of a kind's cases in a role that has them. What cannot be read is left out,
// so a deleted or broken case shows its defect ids alone.
func loadDefects(casesRoot, kind, role string) map[caseKey]cases.ReviewDefect {
	all, invalid, err := cases.LoadAll(casesRoot, kind, role)
	if err != nil {
		slog.Warn("defect labels not loaded", "err", err)
		return nil
	}
	for _, problem := range invalid {
		slog.Warn("defect labels not loaded", "err", problem)
	}
	return readDefects(all)
}

func readDefects(all []cases.Case) map[caseKey]cases.ReviewDefect {
	out := map[caseKey]cases.ReviewDefect{}
	for _, c := range all {
		labels, err := labelsOf(c)
		if err != nil {
			slog.Warn("defect labels not loaded", "case", c.ID, "err", err)
			continue
		}
		for _, defect := range labels.Defects {
			out[caseKey{c.ID, defect.ID}] = defect
		}
	}
	return out
}

// labelsOf reads the labelled defects of a review or visual case.
func labelsOf(c cases.Case) (cases.ReviewLabels, error) {
	if c.Role != "visual" {
		return cases.LoadReviewLabels(c.Dir)
	}
	labels, err := cases.LoadVisualLabels(c.Dir)
	return labels.Numbered(), err
}

// newVerdict reads how t's defects were graded, nil when they were not.
func newVerdict(t store.Trial, labels map[caseKey]cases.ReviewDefect) *verdictView {
	if t.DetailsJSON == "" {
		return nil
	}
	var out grade.VisualDetails // holds a review's grade too
	if err := json.Unmarshal([]byte(t.DetailsJSON), &out); err != nil {
		slog.Warn("judge verdict not readable", "run", t.RunID, "case", t.CaseID, "err", err)
		return nil
	}
	if out.ReviewJudgeOutput == nil {
		return nil
	}
	named := func(ids []string) []cases.ReviewDefect {
		var defects []cases.ReviewDefect
		for _, id := range ids {
			defect := labels[caseKey{t.CaseID, id}]
			defect.ID = id
			defects = append(defects, defect)
		}
		return defects
	}
	return &verdictView{Found: named(out.Matched), Missed: named(out.Missed), FalsePositives: out.FalsePositives}
}
