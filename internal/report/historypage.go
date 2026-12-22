package report

import (
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

// historyPage is the Generic or Prod page's data.
type historyPage struct {
	Kind   string
	Suite  string // "" is the total
	Suites []string
	Sides  [sides]string

	// Head and Charts are empty while nothing is scored.
	Head   *headView
	Charts []chartView
	Trend  bool        // the charts have something to show
	Latest []latestRow // shown instead of a suite's charts
	Judge  string      // says whose price the charts show; "" while they show none
	Rows   []rowView

	Empty *emptyView // set instead of all of the above while there is no run
}

type headView struct {
	Share    string
	Change   int  // points since the previous run
	Previous bool // false on the first run
	Flow     string
	NoFlow   string // "" when no case has a result on both sides
}

type emptyView struct {
	Count  int
	Suites []emptySuite
}

type emptySuite struct {
	Name  string
	Cases []cases.Case
}

type rowView struct {
	ID      string
	When    string
	Model   string
	Note    string
	Lanes   [sides]laneView
	Suites  []suiteView
	Compare bool // a suite ran on both sides
}

type suiteView struct {
	Name  string
	Open  bool
	Lanes [sides]laneView
	Runs  [sides]string // run id, "" when the side did not run; linked to its detail page
	Cases []caseView
}

type caseView struct {
	ID      string
	Path    string // the case's own page, "" when the case is gone
	Repo    string
	Results [sides]*resultView // nil when the case did not run on that side
}

// laneView sums up one side of a launch, or of one suite of it.
type laneView struct {
	Ran                     bool
	Passed, Scored          int
	Worse, Better, Unscored int
	Text                    string // shown when nothing got worse, better, or stayed unscored
	Seconds                 string // average per scored case
	PerCase                 string // average model price per scored case, over the trials Seconds averages
	Price                   string
	Judge                   string // the judge's price, which Price leaves out
	Drift                   string
	Activity                []string // what the agent did, in all trials
}

type resultView struct {
	Status      string
	Was, Score  string
	Pass        bool
	Earlier     string
	Seconds     string
	Price       string
	Judge       string // as in laneView
	Drift       string
	Why         string // the reason in a line
	Full        string // the reason in full, "" when Why holds it all
	RunID       string
	CaseID      string
	Explainable bool
}

var _statusNames = map[cellStatus]string{
	statusUnscored: "unscored", statusFirst: "first", statusFirstFail: "firstfail", statusSame: "same",
	statusStillFailing: "fail", statusWorse: "worse", statusBetter: "better",
}

// historyHandler serves the history of one case kind; ?suite= picks the chart.
func historyHandler(st *store.Store, casesRoot, kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		suite := r.URL.Query().Get("suite")
		if suite != "" && !slices.Contains(cases.Roles, suite) {
			http.NotFound(w, r)
			return
		}
		all, invalid, err := cases.LoadAll(casesRoot, kind, "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, problem := range invalid {
			slog.WarnContext(r.Context(), "invalid case left out", "err", problem)
		}
		stored, err := st.History(r.Context(), store.HistoryFilter{Kind: kind, Limit: _historyLaunches})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reported, err := st.ReportedModels(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderHTML(w, historyTmpl, newHistoryPage(kind, suite, all, newHistory(stored, all), modelOptions(reported)))
	}
}

func newHistoryPage(kind, suite string, all []cases.Case, launches []*launch, options []modelOption) historyPage {
	page := historyPage{Kind: kind, Suite: suite, Suites: cases.Roles, Sides: _sideNames}
	if len(launches) == 0 {
		page.Empty = &emptyView{Count: len(all)}
		for _, name := range cases.Roles {
			in := slices.DeleteFunc(slices.Clone(all), func(c cases.Case) bool { return c.Role != name })
			if len(in) > 0 {
				page.Empty.Suites = append(page.Empty.Suites, emptySuite{Name: name, Cases: in})
			}
		}
		return page
	}
	page.fillHealth(all, launches, options)
	repos := map[caseKey]string{}
	for _, c := range all {
		repos[caseKey{c.Role, c.ID}] = c.Source.Repo
	}
	for _, l := range slices.Backward(launches) {
		page.Rows = append(page.Rows, newRow(l, kind, repos))
	}
	return page
}

// fillHealth replays the launches to get the health after each one, for the headline and the chart.
// Every version of a model counts as that model.
func (p *historyPage) fillHealth(all []cases.Case, launches []*launch, options []modelOption) {
	inSuite := func(k resultKey) bool { return p.Suite == "" || k.key.suite == p.Suite }
	h := newHealth(all)
	total := chartLine{color: "var(--accent)"}
	lines := map[string]*[sides][metrics]chartLine{}
	var shares []float64
	for i, l := range launches {
		if !l.health {
			continue
		}
		h.add(l)
		share, ok := h.share(inSuite)
		if !ok {
			continue
		}
		shares = append(shares, share)
		tip := func(text string) string { return fmt.Sprintf("%s, %s\n%s", shortTime(l.when), l.model, text) }
		passTip := func(value float64, moved string) string { return tip(wholePercent(value) + " passing\n" + moved) }
		if p.Suite == "" {
			total.points = append(total.points, chartPoint{i, share, passTip(share, l.moved("", noFlow, withFlow))})
			continue
		}
		for side := range sides {
			if !l.scoredIn(p.Suite, side) {
				continue
			}
			own := func(k resultKey) bool { return inSuite(k) && k.series == l.series && k.side == side }
			value, ok := h.share(own)
			if !ok {
				continue
			}
			if lines[l.series] == nil {
				lines[l.series] = &[sides][metrics]chartLine{}
			}
			usd, sec := h.spend(own)
			for m, point := range [metrics]chartPoint{
				passing: {i, value, passTip(value, l.moved(p.Suite, side))},
				pricing: {i, usd, tip(price(usd) + " per case")},
				timing:  {i, sec, tip(seconds(sec) + " per case")},
			} {
				line := &lines[l.series][side][m]
				line.points = append(line.points, point)
			}
		}
	}
	if len(shares) == 0 {
		return
	}

	p.Head = newHead(shares)
	// Flow against no flow is fair only over the cases a model has a result for on both sides.
	paired := func(side int) func(resultKey) bool {
		return func(k resultKey) bool {
			other := k
			other.side = sides - 1 - k.side
			_, both := h.latest[other]
			return k.side == side && both && inSuite(k)
		}
	}
	if v, ok := h.share(paired(withFlow)); ok {
		p.Head.Flow = wholePercent(v)
		v, _ = h.share(paired(noFlow))
		p.Head.NoFlow = wholePercent(v)
	}

	if p.Suite == "" {
		drawn := []chartLine{total}
		health := panel{name: "Health", w: 560, h: 180, padRight: 24, dateGap: 60, dates: true, axis: percentAxis(drawn), format: wholePercent}
		p.Trend = hasTrend(launches, drawn)
		p.Charts = []chartView{{Panels: []panelView{{SVG: drawChart(launches, drawn, health)}}}}
		return
	}
	var drawn sideLines
	for _, o := range options {
		model := o.series()
		if o.version != "" || lines[model] == nil || h.lastRun[model].IsZero() { // no result here, or dropped out
			continue
		}
		for side := range sides {
			for m, line := range lines[model][side] {
				if len(line.points) == 0 {
					continue
				}
				line.name = lineName(o.row())
				drawn[side][m] = append(drawn[side][m], line.styled(o.place))
			}
		}
	}
	p.Charts, p.Trend = drawSides(launches, drawn, "case")
	p.Latest = newLatest(drawn, "case")
	p.Judge = _judgeNote
}

// newHead sums up the shares passing after each run, of which there is at least one.
func newHead(shares []float64) *headView {
	now := shares[len(shares)-1]
	head := &headView{Share: wholePercent(now), Previous: len(shares) > 1}
	if head.Previous {
		head.Change = int(math.Round(now) - math.Round(shares[len(shares)-2]))
	}
	return head
}

// lineName shortens a model for a chart's end label.
func lineName(model string) string {
	return strings.TrimPrefix(strings.TrimPrefix(model, "gemini-4-"), "claude-")
}

func (l *launch) scoredIn(suite string, side int) bool {
	return slices.ContainsFunc(l.ids[suite], func(id string) bool {
		c := l.cells[side][caseKey{suite, id}]
		return c != nil && c.scored
	})
}

// moved lists the cases that got worse or better in a suite, or in every suite when it is "".
func (l *launch) moved(suite string, in ...int) string {
	var out []string
	for _, side := range in {
		for _, key := range l.keys(suite) {
			c := l.cells[side][key]
			if c == nil {
				continue
			}
			switch c.status {
			case statusWorse:
				out = append(out, fmt.Sprintf("▼ %s, %s", key.id, strings.ToLower(_sideNames[side])))
			case statusBetter:
				out = append(out, fmt.Sprintf("▲ %s, %s", key.id, strings.ToLower(_sideNames[side])))
			}
		}
	}
	if len(out) == 0 {
		return "No change"
	}
	return strings.Join(out, "\n")
}

// keys lists the launch's cases in a suite, or in every suite when it is "", in display order.
func (l *launch) keys(suite string) []caseKey {
	var out []caseKey
	for _, s := range cases.Roles {
		if suite != "" && s != suite {
			continue
		}
		for _, id := range l.ids[s] {
			out = append(out, caseKey{s, id})
		}
	}
	return out
}

func newRow(l *launch, kind string, repos map[caseKey]string) rowView {
	row := rowView{ID: l.id, When: shortTime(l.when), Model: l.model, Note: l.note}
	for side := range sides {
		row.Lanes[side] = l.lane("", side)
	}
	for _, name := range cases.Roles {
		keys := l.keys(name)
		if len(keys) == 0 {
			continue
		}
		suite := suiteView{Name: name, Open: l.note != ""}
		for side := range sides {
			suite.Lanes[side] = l.lane(name, side)
			suite.Runs[side] = l.runs[side][name]
		}
		for _, key := range keys {
			repo, exists := repos[key]
			view := caseView{ID: key.id, Repo: repo}
			if exists {
				view.Path = casePath(kind, key)
			}
			for side := range sides {
				c := l.cells[side][key]
				if c == nil {
					continue
				}
				view.Results[side] = newResult(c, key.id)
				if c.status != statusSame && c.status != statusFirst {
					suite.Open = true
				}
			}
			suite.Cases = append(suite.Cases, view)
		}
		row.Suites = append(row.Suites, suite)
		if l.runs[noFlow][name] != "" && l.runs[withFlow][name] != "" {
			row.Compare = true
		}
	}
	return row
}

func (l *launch) lane(suite string, side int) laneView {
	var v laneView
	var cells []*cell
	first, same := 0, 0
	var sec, cost, perCase float64
	var judge store.Cost
	var totals []trace.Totals
	for _, key := range l.keys(suite) {
		c := l.cells[side][key]
		if c == nil {
			continue
		}
		cells = append(cells, c)
		cost += c.cost
		judge.Add(c.judge)
		totals = append(totals, c.totals)
		if c.scored {
			v.Scored++
			sec += c.sec
			perCase += c.costPerTrial()
		}
		if c.pass {
			v.Passed++
		}
		switch c.status {
		case statusWorse:
			v.Worse++
		case statusBetter:
			v.Better++
		case statusUnscored:
			v.Unscored++
		case statusFirst, statusFirstFail:
			first++
		default:
			same++
		}
	}
	if len(cells) == 0 {
		return v
	}
	v.Ran = true
	switch {
	case v.Worse+v.Better+v.Unscored > 0:
	case same == 0:
		v.Text = "first run"
	case first > 0:
		v.Text = fmt.Sprintf("%d new, others same", first)
	default:
		v.Text = "same"
	}
	if v.Scored > 0 {
		v.Seconds = seconds(sec / float64(v.Scored))
		v.PerCase = price(perCase / float64(v.Scored))
	}
	v.Price = price(cost)
	v.Judge = judgeLine(judge)
	v.Drift = drift(cells)
	v.Activity = activity(trace.Sum(totals))
	return v
}

func newResult(c *cell, caseID string) *resultView {
	v := &resultView{
		Status: _statusNames[c.status], Score: fmt.Sprintf("%.0f", c.score), Pass: c.pass,
		Seconds: seconds(c.sec), Price: price(c.cost), Drift: drift([]*cell{c}),
		Judge: judgeLine(c.judge),
		RunID: c.runID, CaseID: caseID,
		Explainable: !c.pass || c.status == statusWorse,
	}
	if c.prev != nil {
		v.Was = fmt.Sprintf("%.0f", c.prev.score)
		v.Earlier = "Earlier scores\n" + strings.Join(c.pastScores, "\n")
	}
	if v.Explainable {
		v.Why, v.Full = c.why, c.rest()
	}
	return v
}

// drift names a time or price change of _driftPercent or more, over the cells that are scored and
// have an earlier scored result. Price is compared per trial, so another -k is not a change, and
// without the judge's.
func drift(cells []*cell) string {
	var sec, secBefore, cost, costBefore float64
	for _, c := range cells {
		if !c.scored || c.prev == nil {
			continue
		}
		sec += c.sec
		secBefore += c.prev.sec
		cost += c.costPerTrial()
		costBefore += c.prev.costPerTrial()
	}
	var out []string
	for _, m := range []struct {
		now, before float64
		up, down    string
	}{{sec, secBefore, "slower", "faster"}, {cost, costBefore, "costlier", "cheaper"}} {
		switch change := driftPercent(m.now, m.before); {
		case change > 0:
			out = append(out, fmt.Sprintf("%d%% %s", change, m.up))
		case change < 0:
			out = append(out, fmt.Sprintf("%d%% %s", -change, m.down))
		}
	}
	return strings.Join(out, ", ")
}

// driftPercent is the whole percentage now differs from before by, or 0 when that is less than
// _driftPercent or before is 0.
func driftPercent(now, before float64) int {
	if before == 0 {
		return 0
	}
	change := int(math.Round((now/before - 1) * 100))
	if max(change, -change) < _driftPercent {
		return 0
	}
	return change
}

func seconds(v float64) string { return fmt.Sprintf("%.0f s", math.Round(v)) }

func price(v float64) string {
	if v > 0 && v < 0.005 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", v)
}

var historyTmpl = template.Must(template.Must(_sharedTmpl.Clone()).New("history").Parse(`{{define "lane"}}{{if .Ran}}<div><span class="num">{{.Passed}}/{{.Scored}}</span>
{{- if .Text}} <span class="muted">{{.Text}}</span>{{else}}
{{- if .Worse}} <span class="worse">▼ {{.Worse}} worse</span>{{end}}
{{- if .Better}} {{if .Worse}}&nbsp;{{end}}<span class="better">▲ {{.Better}} better</span>{{end}}
{{- if .Unscored}} {{if or .Worse .Better}}&nbsp;{{end}}<span class="warn">{{.Unscored}} not scored</span>{{end}}{{end}}</div>
{{- if .Seconds}}<div class="small muted">{{.Seconds}} · {{.PerCase}} per case{{with .Drift}} <span class="drift">{{.}}</span>{{end}}</div>{{end}}
{{- else}}<div class="muted">–</div>{{end}}{{end}}

{{- define "spend"}}{{if .Ran}}<div class="small muted">{{.Price}} total{{with .Judge}}<div>{{.}}</div>{{end}}{{range .Activity}}<div>{{.}}</div>{{end}}</div>
{{- else}}<div class="muted">–</div>{{end}}{{end}}

{{- define "source"}}from {{.}}{{end}}

{{- define "of"}}{{.Kind}} {{with .Suite}}{{.}} {{end}}cases{{end -}}

<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>flow-eval — {{.Kind}} cases</title>
<style>` + pageCSS + `</style></head><body>
{{template "header" header "history" .Kind}}
{{- define "kinds"}}<nav class="tabs" aria-label="Case set"><a href="/history"{{if eq . "generic"}} aria-current="page"{{end}}>Generic</a><a href="/prod"{{if eq . "prod"}} aria-current="page"{{end}}>Prod</a></nav>{{end}}
{{- with .Empty}}
{{- if .Count}}<h1>{{plural .Count (printf "%s case" $.Kind)}}, not run yet</h1><p class="lead">Health and runs appear here after the first run.</p>{{template "kinds" $.Kind}}
{{- range .Suites}}{{$suite := .Name}}
<h2>{{.Name}} <span class="small muted">cases/{{$.Kind}}/{{.Name}}/</span></h2>
<ul class="plainlist">{{range .Cases}}<li>{{.ID}}{{with .Source.Repo}} <span class="muted small">{{template "source" .}}</span>{{end}}</li>{{end}}</ul>
{{- end}}
{{- else if eq $.Kind "prod"}}<h1>No prod cases yet</h1><p class="lead">Cases you add from flow runs are saved in cases/prod/ and appear here. They never count towards generic health.</p>{{template "kinds" $.Kind}}
{{- else}}<h1>No generic cases yet</h1><p class="lead">Cases saved in cases/generic/ appear here.</p>{{template "kinds" $.Kind}}{{end}}
{{- else}}
{{- with .Head}}<h1>{{.Share}} of {{template "of" $}} pass</h1><p class="lead">{{template "since" .}}</p>
{{- else}}<h1>No scored {{template "of" .}} yet</h1>{{end}}
<div class="bar">{{template "kinds" .Kind}}
<nav class="tabs" aria-label="Role"><a href="{{home .Kind}}"{{if not .Suite}} aria-current="true"{{end}}>All roles</a>
{{- range .Suites}}<a href="{{home $.Kind}}?suite={{.}}"{{if eq . $.Suite}} aria-current="true"{{end}}>{{.}}</a>{{end}}</nav></div>
{{- if .Trend}}
<div id="chart" class="{{if .Suite}}two{{else}}one{{end}}">
{{- template "charts" .Charts}}</div>
{{- else}}{{template "latest" .Latest}}{{end}}
{{- if .Charts}}<p class="small muted">{{if not .Trend}}{{if .Suite}}{{template "notrend"}}{{else}}The chart appears once there are scored runs on two different days.{{end}} {{end}}Passing counts the latest result of each case{{if not .Suite}}, per model, with and without flow{{end}}. A partial run updates only the cases it ran.{{with .Judge}} {{.}}{{end}}</p>{{end}}
<div id="tip"></div>
<h2>Runs</h2>
<div class="g cols"><span>Newest first</span>{{range .Sides}}<span>{{.}}: cases passed</span>{{end}}</div>
{{- range .Rows}}
<details class="run" id="{{.ID}}"><summary class="g"><span class="n"><b>{{.When}}</b> &nbsp;<span class="muted">{{.Model}}{{with .Note}}, {{.}}{{end}}</span></span>{{range .Lanes}}<div>{{template "lane" .}}</div>{{end}}</summary><div class="in">
{{- range $suite := .Suites}}
<details{{if .Open}} open{{end}}><summary class="g"><span class="n">{{.Name}}</span>
{{- range $side, $lane := .Lanes}}<div>{{with index $suite.Runs $side}}<a class="open small" href="/runs/{{.}}">Open run</a>{{end}}{{template "lane" $lane}}</div>{{end}}</summary><div class="case">
{{- range .Cases}}
<div class="g"><span class="name">{{if .Path}}<a href="{{.Path}}">{{.ID}}</a>{{else}}{{.ID}}{{end}}{{with .Repo}}<div class="small muted">{{template "source" .}}</div>{{end}}</span>{{range .Results}}{{template "result" .}}{{end}}</div>
{{- end}}
<details class="fold"><summary><span class="n muted">Total price, turns and tokens</span></summary><div class="g"><span class="small muted">cases/{{$.Kind}}/{{.Name}}/</span>{{range .Lanes}}{{template "spend" .}}{{end}}</div></details></div></details>
{{- end}}
<details class="fold whole"><summary><span class="n muted">Whole run: total price, turns and tokens</span></summary><div class="g"><span></span>{{range .Lanes}}{{template "spend" .}}{{end}}</div></details>
{{- if .Compare}}
<p class="after"><a href="/diff?kind={{$.Kind}}&launch={{.ID}}">Compare flow with no flow</a></p>
{{- end}}</div></details>
{{- end}}
<script>` + historyJS + `</script>
{{- end}}
</body></html>`))
