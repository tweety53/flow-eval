package report

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
)

const _compareRuns = 200 // runs of a role the compare page lists, besides the picked ones

// diffPage is the compare page's data.
type diffPage struct {
	Kind     string
	Role     string
	LaunchID string // set when the page compares the two sides of one launch
	Roles    []string
	RoleRuns []store.RunSummary
	BaseID   string
	CandID   string
	Diff     *compareView
	Error    string
}

// diffHandler compares two runs picked by ?base= and ?cand=, the two sides of ?launch=, or, with
// neither, the two newest runs of a role. With only one picked, the page offers the other.
func diffHandler(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page := diffPage{
			Kind:     strings.TrimSpace(q.Get("kind")),
			Role:     strings.TrimSpace(q.Get("role")),
			LaunchID: strings.TrimSpace(q.Get("launch")),
			Roles:    cases.Roles,
			BaseID:   strings.TrimSpace(q.Get("base")),
			CandID:   strings.TrimSpace(q.Get("cand")),
		}
		if err := page.fill(r.Context(), st); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderHTML(w, compareTmpl, page)
	}
}

func (p *diffPage) fill(ctx context.Context, st *store.Store) error {
	if p.LaunchID != "" {
		p.BaseID, p.CandID = "", "" // the launch decides them
	}
	// A picked run decides the kind and role, the candidate before the base.
	var picked []store.RunSummary
	for _, id := range []string{p.BaseID, p.CandID} {
		if id == "" {
			continue
		}
		detail, err := st.GetRun(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			p.Error = err.Error()
			continue
		}
		if err != nil {
			return err
		}
		p.Kind, p.Role = detail.Summary.CaseKind, detail.Summary.Role
		picked = append(picked, detail.Summary)
	}
	p.Kind = cmp.Or(p.Kind, cases.KindGeneric)
	if p.Error != "" {
		return nil
	}

	filter := store.RunFilter{Kind: p.Kind, LaunchID: p.LaunchID, Limit: _compareRuns}
	if p.LaunchID == "" {
		filter.Role = p.Role
	}
	runs, err := st.ListRuns(ctx, filter)
	if err != nil {
		return err
	}
	if p.LaunchID != "" {
		p.pickLaunchSides(runs)
		if p.Error != "" {
			return nil
		}
	}
	byRole := map[string][]store.RunSummary{}
	for _, rn := range runs {
		byRole[rn.Role] = append(byRole[rn.Role], rn)
	}
	if p.Role == "" {
		for _, role := range cases.Roles {
			if len(byRole[role]) >= 2 {
				p.Role = role
				break
			}
		}
		if p.Role == "" && len(runs) > 0 {
			p.Role = runs[0].Role
		}
	}
	p.RoleRuns = byRole[p.Role]
	for _, rn := range picked { // one older than the listed runs
		if !slices.ContainsFunc(p.RoleRuns, func(r store.RunSummary) bool { return r.ID == rn.ID }) {
			p.RoleRuns = append(p.RoleRuns, rn)
		}
	}
	slices.SortStableFunc(p.RoleRuns, func(a, b store.RunSummary) int { return b.StartedAt.Compare(a.StartedAt) })

	if p.BaseID == "" && p.CandID == "" && len(p.RoleRuns) >= 2 {
		p.BaseID, p.CandID = p.RoleRuns[1].ID, p.RoleRuns[0].ID
	}
	if p.BaseID == "" || p.CandID == "" {
		return nil
	}
	d, err := st.DiffRuns(ctx, p.BaseID, p.CandID, store.DefaultDiffMargin)
	if err != nil {
		p.Error = err.Error()
		return nil
	}
	p.Diff = newCompareView(d)
	return nil
}

// pickLaunchSides points the page at the no-flow and flow runs among runs, one launch's, and narrows the role
// links to the suites that ran on both sides.
func (p *diffPage) pickLaunchSides(runs []store.RunSummary) {
	base, cand := map[string]string{}, map[string]string{}
	for _, rn := range runs {
		if rn.FlowRole == "" {
			base[rn.Role] = rn.ID
		} else {
			cand[rn.Role] = rn.ID
		}
	}
	p.Roles = nil
	for _, role := range cases.Roles {
		if base[role] != "" && cand[role] != "" {
			p.Roles = append(p.Roles, role)
		}
	}
	if len(p.Roles) == 0 {
		p.Error = "launch " + p.LaunchID + " has no suite with both a flow and a no-flow run"
		return
	}
	if !slices.Contains(p.Roles, p.Role) {
		p.Role = p.Roles[0]
	}
	p.BaseID, p.CandID = base[p.Role], cand[p.Role]
}

// compareView is what the compare page says about run A, the base, and run B, the candidate.
type compareView struct {
	Title  string
	Note   string
	Runs   [2]comparedRun
	Facts  []compareFact
	More   []compareFact // shown on demand
	Cases  []compareCase
	OnlyIn [2]string // cases the other run lacks
}

type comparedRun struct{ Letter, ID, Name string }

// compareFact is one number of both runs and how far B's is from A's.
type compareFact struct {
	Name   string
	Values [2]string
	Change changeView
}

type compareCase struct {
	ID, Status string // Status is that of store.CaseDiff
	Sides      [2]compareSide
	Facts      []compareFact // shown on demand
}

type compareSide struct {
	Scored bool
	Pass   bool
	Score  string
	Spend  string
	Trials []comparedTrial
}

type comparedTrial struct {
	store.Trial
	Why  string // the defects it missed or invented, "" when nothing was
	Full string // the summary Why stands for, "" without Why
}

// newCompareView sums up d over the cases scored in both runs, as its deltas do.
func newCompareView(d store.RunDiff) *compareView {
	v := &compareView{
		Runs:   [2]comparedRun{{"A", d.Base.ID, runName(d.Base.Run)}, {"B", d.Cand.ID, runName(d.Cand.Run)}},
		OnlyIn: [2]string{strings.Join(d.OnlyInBase, ", "), strings.Join(d.OnlyInCand, ", ")},
	}
	type sums struct {
		passes, valid int
		score, usd    float64
		ms, tokens    int64
	}
	var a, b sums
	count := map[string]int{}
	for _, c := range d.Cases {
		count[c.Status]++
		v.Cases = append(v.Cases, compareCase{ID: c.CaseID, Status: c.Status, Facts: caseFacts(c, d.Margin), Sides: [2]compareSide{
			newCompareSide(c.BaseScore, c.BasePasses, c.BaseValid, c.BaseAvgWallMS, c.BaseCostUSD, c.BaseTrials),
			newCompareSide(c.CandScore, c.CandPasses, c.CandValid, c.CandAvgWallMS, c.CandCostUSD, c.CandTrials),
		}})
		if c.Status == "infra" {
			continue
		}
		a = sums{a.passes + c.BasePasses, a.valid + c.BaseValid, a.score + c.BaseScore, a.usd + c.BaseCostUSD, a.ms + c.BaseAvgWallMS, a.tokens + c.BaseTokens}
		b = sums{b.passes + c.CandPasses, b.valid + c.CandValid, b.score + c.CandScore, b.usd + c.CandCostUSD, b.ms + c.CandAvgWallMS, b.tokens + c.CandTokens}
	}
	v.Title, v.Note = compareVerdict(d, count)
	if gradedApart(d) {
		v.Note += " " + _verdictOnlyNote
	}
	n := len(d.Cases) - count["infra"]
	if n == 0 {
		return v
	}
	passed := func(s sums) string { return fmt.Sprintf("%d/%d", s.passes, s.valid) }
	score := func(s sums) string { return fmt.Sprintf("%.1f", s.score/float64(n)) }
	wall := func(s sums) string { return wallSeconds(s.ms / int64(n)) }
	v.Facts = []compareFact{
		{Name: "Passed", Values: [2]string{passed(a), passed(b)}},
		{"Average score", [2]string{score(a), score(b)}, scoreChange(d.ScoreDelta, d.Margin)},
		{"Time per case", [2]string{wall(a), wall(b)}, timeChange(a.ms/int64(n), b.ms/int64(n))},
		priceFactOf(a.usd, b.usd),
	}
	v.More = []compareFact{
		tokensFactOf(a.tokens, b.tokens),
		{Name: "Prompt", Values: [2]string{promptName(d.Base.Run), promptName(d.Cand.Run)}},
	}
	return v
}

// gradedApart reports whether a case's visual defects were graded in only one of the runs.
func gradedApart(d store.RunDiff) bool {
	return slices.ContainsFunc(d.Cases, func(c store.CaseDiff) bool {
		return slices.ContainsFunc(c.BaseTrials, verdictOnly) != slices.ContainsFunc(c.CandTrials, verdictOnly)
	})
}

// caseFacts lists c's numbers. A score is compared only when both runs have one.
func caseFacts(c store.CaseDiff, margin float64) []compareFact {
	score := compareFact{Name: "Score", Values: [2]string{scoreOf(c.BaseScore, c.BaseValid), scoreOf(c.CandScore, c.CandValid)}}
	a, b := trialMS(c.BaseAvgWallMS, c.BaseValid, c.BaseTrials), trialMS(c.CandAvgWallMS, c.CandValid, c.CandTrials)
	if c.Status != "infra" {
		score.Change = scoreChange(c.ScoreDelta, margin)
	}
	return []compareFact{
		score,
		{"Time", [2]string{wallSeconds(a), wallSeconds(b)}, timeChange(a, b)},
		priceFactOf(c.BaseCostUSD, c.CandCostUSD),
		tokensFactOf(c.BaseTokens, c.CandTokens),
	}
}

func scoreChange(delta, margin float64) changeView {
	change := changeView{Text: signed(delta, "%.1f")}
	switch {
	case delta < -margin:
		change.Class = "worse"
	case delta > margin:
		change.Class = "better"
	}
	return change
}

func timeChange(a, b int64) changeView {
	return changeView{signed(float64(b-a)/1000, "%.1fs"), newDrift(float64(b), float64(a)).Class}
}

func priceFactOf(a, b float64) compareFact {
	return compareFact{"Model price", [2]string{money(a), money(b)}, changeView{signed(b-a, "$%.4f"), newDrift(b, a).Class}}
}

func tokensFactOf(a, b int64) compareFact {
	return compareFact{"Tokens", [2]string{formatTokens(a), formatTokens(b)}, changeView{signedTokens(b - a), newDrift(float64(b), float64(a)).Class}}
}

// scoreOf formats an average score over valid scored trials, of which there may be none.
func scoreOf(score float64, valid int) string {
	if valid == 0 {
		return "–"
	}
	return fmt.Sprintf("%.1f", score)
}

// trialMS is the average time of a trial: avg, over the valid scored ones, or that of all trials when
// none is scored.
func trialMS(avg int64, valid int, trials []store.Trial) int64 {
	if valid > 0 || len(trials) == 0 {
		return avg
	}
	var sum int64
	for _, t := range trials {
		sum += t.WallMS
	}
	return sum / int64(len(trials))
}

// compareVerdict puts d's verdict in words; count holds its cases by status.
func compareVerdict(d store.RunDiff, count map[string]int) (title, note string) {
	total := plural(len(d.Cases), "case")
	var parts []string
	for _, s := range []struct{ status, word string }{{"regressed", "worse"}, {"improved", "better"}, {"same", "the same"}, {"infra", "not scored in both"}} {
		if n := count[s.status]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s.word))
		}
	}
	note = fmt.Sprintf("B is %s; A is %s. Cases: %s.", runName(d.Cand.Run), runName(d.Base.Run), strings.Join(parts, ", "))
	switch d.Verdict {
	case store.VerdictNoSharedCases:
		return "These runs have no case in common", ""
	case store.VerdictNotScored:
		return "No case is scored in both runs", ""
	}
	switch better, worse := count["improved"], count["regressed"]; {
	case better > 0 && worse > 0:
		average := "On average both score about the same."
		if points := signed(d.ScoreDelta, "%.1f"); d.ScoreDelta > d.Margin {
			average = "On average B scores " + strings.TrimPrefix(points, "+") + " points higher."
		} else if d.ScoreDelta < -d.Margin {
			average = "On average B scores " + strings.TrimPrefix(points, "−") + " points lower."
		}
		return fmt.Sprintf("Mixed: run B did better on %d and worse on %d of %s", better, worse, total), note + " " + average
	case worse > 0:
		return fmt.Sprintf("Run B did worse on %d of %s", worse, total), note
	case better > 0:
		return fmt.Sprintf("Run B did better on %d of %s", better, total), note
	default:
		return "Runs A and B did about the same", note
	}
}

func newCompareSide(score float64, passes, valid int, ms int64, usd float64, trials []store.Trial) compareSide {
	s := compareSide{Scored: valid > 0, Pass: passes*2 > valid, Score: fmt.Sprintf("%.0f", score)}
	for _, t := range trials {
		ct := comparedTrial{Trial: t}
		if why := reason(t); why != clip(t.Summary) {
			ct.Why, ct.Full = why, t.Summary
		}
		s.Trials = append(s.Trials, ct)
	}
	if valid > 1 {
		s.Score += fmt.Sprintf(", %d/%d passed", passes, valid)
	}
	s.Spend = wallSeconds(trialMS(ms, valid, trials)) + " · " + money(usd)
	return s
}

// signed formats v after its sign, or gives "" when it rounds to nothing.
func signed(v float64, format string) string {
	switch text := fmt.Sprintf(format, max(v, -v)); {
	case text == fmt.Sprintf(format, 0.0):
		return ""
	case v < 0:
		return "−" + text
	default:
		return "+" + text
	}
}

var compareTmpl = template.Must(template.Must(_sharedTmpl.Clone()).New("compare").Parse(`
{{- define "options"}}{{range .Runs}}<option value="{{.ID}}"{{if eq .ID $.Picked}} selected{{end}}>{{runName .Run}} · {{.Passes}}/{{.ValidTrials}} passed · {{shortTime .StartedAt}} · score {{scoreOf .MeanScore .ValidTrials}} · {{money .TotalCostUSD}}{{if .ValidTrials}} · {{sec .AvgWallMS}}{{end}}</option>{{end}}{{end}}

{{- define "fact"}}<div class="g"><span class="muted">{{.Name}}</span><div>{{index .Values 0}}</div><div>{{index .Values 1}}{{with .Change}}{{if .Text}} <span class="{{or .Class "muted"}}">{{.Text}}</span>{{end}}{{end}}</div></div>{{end}}

{{- define "status"}}{{if eq . "regressed"}}<span class="worse">▼ worse</span>{{else if eq . "improved"}}<span class="better">▲ better</span>{{else if eq . "infra"}}<span class="warn">not scored</span>{{else}}<span class="muted">same</span>{{end}}{{end -}}

<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>flow-eval — compare runs</title>
<style>` + pageCSS + `</style></head><body>
{{template "header" header "compare" .Kind}}
{{- if .Diff}}
<h1>{{.Diff.Title}}</h1><p class="lead">{{.Diff.Note}}</p>
{{- else}}
<h1>Compare two runs</h1><p class="lead">Pick two runs of the same {{.Kind}} cases to see which did better.</p>
{{- end}}
<nav class="tabs" aria-label="Role">{{range .Roles}}<a href="/diff?kind={{$.Kind}}&role={{.}}{{with $.LaunchID}}&launch={{.}}{{end}}"{{if eq $.Role .}} aria-current="true"{{end}}>{{.}}</a>{{end}}</nav>
{{- if .Error}}<p class="warn">{{.Error}}</p>
{{- else if lt (len .RoleRuns) 2}}
<p class="muted">Comparing needs at least 2 {{.Kind}} {{.Role}} runs, currently {{len .RoleRuns}}. Run another model or effort first.</p>
{{- else}}
<form class="pick two-runs" method="get" action="/diff"><input type="hidden" name="kind" value="{{.Kind}}"><input type="hidden" name="role" value="{{.Role}}">
<label>Run A, the baseline<select name="base" onchange="this.form.submit()">{{if not .BaseID}}<option value="" selected>Pick a run</option>{{end}}{{template "options" options .RoleRuns .BaseID}}</select></label>
<label>Run B, compared with it<select name="cand" onchange="this.form.submit()">{{if not .CandID}}<option value="" selected>Pick a run</option>{{end}}{{template "options" options .RoleRuns .CandID}}</select></label>
{{- if and .BaseID .CandID}}<a class="btn" href="/diff?role={{.Role}}&base={{.CandID}}&cand={{.BaseID}}">Swap A and B</a>{{end}}</form>
{{- end}}
{{- with .Diff}}
<div class="g cols runs"><span></span>{{range .Runs}}<span>Run {{.Letter}}<br><a href="/runs/{{.ID}}">{{.Name}}</a></span>{{end}}</div>
{{- if .Facts}}<div class="facts">{{range .Facts}}{{template "fact" .}}{{end}}
<details class="fold"><summary><span class="n">Tokens and prompts</span></summary>{{range .More}}{{template "fact" .}}{{end}}</details></div>{{end}}
{{- range $i, $ids := .OnlyIn}}{{with $ids}}<p class="small muted">Only in run {{(index $.Diff.Runs $i).Letter}}: {{.}}</p>{{end}}{{end}}
{{- if .Cases}}<h2>Case by case</h2>
{{- range .Cases}}
<details class="run"{{if ne .Status "same"}} open{{end}}><summary class="g"><span class="n"><b>{{.ID}}</b> {{template "status" .Status}}</span>
{{- range .Sides}}<div>{{if .Scored}}{{template "score" .}}{{else}}<span class="warn">not scored</span>{{end}}<div class="small muted">{{.Spend}}</div></div>{{end}}</summary>
<div class="two in">{{range $i, $side := .Sides}}<div><h3>Run {{(index $.Diff.Runs $i).Letter}}</h3>
{{- range .Trials}}{{if gt (len $side.Trials) 1}}<p class="small">Trial {{.TrialNum}}: {{if .InfraError}}<span class="warn">not scored</span>{{else}}{{if .Passed}}passed{{else}}<span class="worse">failed</span>{{end}}, score {{printf "%.1f" .Score}}{{end}} · {{sec .WallMS}} · {{money .CostUSD}}</p>{{end}}
{{- if .Full}}<details class="why"><summary>{{.Why}}</summary><p>{{.Full}}</p></details>{{else}}{{template "long" .Summary}}{{end}}{{if .Error}}<pre>{{.Error}}</pre>{{end}}
<p class="small muted">{{tok .InputTokens}} tokens in, {{tok .OutputTokens}} out</p>
{{- template "raw" .Trial}}{{end}}</div>{{end}}</div>
<div class="facts numbers"><details class="fold"><summary><span class="n">Score, time, price and tokens</span></summary>{{range .Facts}}{{template "fact" .}}{{end}}</details></div></details>
{{- end}}{{end}}
{{- end}}
</body></html>`))
