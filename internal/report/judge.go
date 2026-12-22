package report

import (
	json "encoding/json/v2"
	"fmt"
	"log/slog"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/store"
)

const (
	_judgeRole = "review" // the only role graded by a judge
	_inclJudge = " incl. judge"
)

// judgeLine is the judge's price as the history shows it: included when the model's price holds it,
// and "" when no judge was paid.
func judgeLine(c store.Cost, included string) string {
	switch {
	case c.CostIncludesJudge:
		return included
	case c.JudgeCostUSD > 0 || c.JudgeCostUnknown:
		return "judge " + knownPart(c, price)
	default:
		return ""
	}
}

// judgeCost is the judge's price in full, "" for a role without a judge.
func judgeCost(role string, c store.Cost) string {
	switch {
	case role != _judgeRole:
		return ""
	case c.CostIncludesJudge:
		return _notRecorded
	default:
		return knownPart(c, money)
	}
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

// inclJudge follows a price that holds the judge's as well.
func inclJudge(includes bool) string {
	if includes {
		return _inclJudge
	}
	return ""
}

// judgeName is the model and effort of the judge that graded r.
func judgeName(r store.Run) string {
	if r.JudgeModel == "" {
		return "model " + _notRecorded
	}
	return modelLabel(r.JudgeModel, r.JudgeEffort)
}

// runCosts shows what two runs cost, on the same footing.
func runCosts(base, cand store.RunSummary) string {
	b, c, withJudge := store.ComparableCosts(base.TotalCostUSD, base.Cost, cand.TotalCostUSD, cand.Cost)
	return money(b) + " → " + money(c) + inclJudge(withJudge)
}

func money(v float64) string { return fmt.Sprintf("$%.4f", v) }

// runPage is the run detail page's data.
type runPage struct {
	store.RunDetail
	Trials        []trialView // shadows the stored ones
	Judged        bool
	RoleBaseline  string
	ReportedModel string
}

type trialView struct {
	store.Trial
	Verdict *verdictView // nil when no judge graded the trial
}

// verdictView is a judge's verdict on one review.
type verdictView struct {
	Found, Missed  []cases.ReviewDefect
	FalsePositives []string
}

// newRunPage prepares d for display. Defects are named from the case's current labels.
func newRunPage(d store.RunDetail, baseline, casesRoot string) runPage {
	page := runPage{
		RunDetail: d, Judged: d.Summary.Role == _judgeRole, RoleBaseline: baseline,
		ReportedModel: reportedModel(d.Summary.Harness, d.Trials),
	}
	labels := map[caseKey]cases.ReviewDefect{} // by case and defect id
	if page.Judged {
		labels = loadDefects(casesRoot, d.Summary.CaseKind)
	}
	for _, t := range d.Trials {
		view := trialView{Trial: t}
		if page.Judged {
			view.Verdict = newVerdict(t, labels)
		}
		page.Trials = append(page.Trials, view)
	}
	return page
}

// loadDefects reads the labelled defects of a kind's review cases. What cannot be read is left out,
// so a deleted or broken case shows its defect ids alone.
func loadDefects(casesRoot, kind string) map[caseKey]cases.ReviewDefect {
	all, invalid, err := cases.LoadAll(casesRoot, kind, _judgeRole)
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
		labels, err := cases.LoadReviewLabels(c.Dir)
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

func newVerdict(t store.Trial, labels map[caseKey]cases.ReviewDefect) *verdictView {
	if t.DetailsJSON == "" {
		return nil
	}
	var out grade.ReviewJudgeOutput
	if err := json.Unmarshal([]byte(t.DetailsJSON), &out); err != nil {
		slog.Warn("judge verdict not readable", "run", t.RunID, "case", t.CaseID, "err", err)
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
