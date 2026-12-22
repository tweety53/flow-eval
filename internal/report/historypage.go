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
	Judge  string // says whose price the charts show; "" while they show none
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
	Why         string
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
		health := panel{name: "Health", w: 860, h: 210, padRight: 24, dateGap: 60, dates: true, axis: percentAxis(drawn), format: wholePercent}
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
	p.Charts = drawSides(launches, drawn, "case", 136)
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
		v.Why = truncate(c.why, 160)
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

// headerView marks the current page in the header; Kind, when set, is the one to compare runs of.
type headerView struct{ Page, Kind string }

// _sharedTmpl holds what the summary, history and case pages share.
var _sharedTmpl = template.Must(template.New("shared").Funcs(template.FuncMap{
	"home":   funcMap["home"],
	"plural": plural,
	"abs":    func(n int) int { return max(n, -n) },
	"header": func(page, kind string) headerView { return headerView{page, kind} },
}).Parse(`{{define "charts"}}{{range .}}<div>{{with .Title}}<h2>{{.}}</h2>{{end}}
{{- range .Panels}}{{with .Name}}<div class="p">{{.}}</div>{{end}}{{.SVG}}{{end}}</div>{{end}}{{end}}

{{- define "since"}}{{if .Previous}} &nbsp;
{{- if lt .Change 0}}<span class="worse">▼ {{plural (abs .Change) "point"}}</span> <span class="muted">since the previous run</span>
{{- else if .Change}}<span class="better">▲ {{plural .Change "point"}}</span> <span class="muted">since the previous run</span>
{{- else}}<span class="muted">no change since the previous run</span>{{end}}{{end}}{{end}}

{{- define "sides"}}{{if .Flow}}<div class="line muted">Flow {{.Flow}}, no flow {{.NoFlow}}</div>{{end}}{{end}}

{{- define "change"}}{{.Was}} → <b{{if not .Pass}} class="f"{{end}}>{{.Score}}</b>{{end}}

{{- define "result"}}{{with .}}<div class="h"><span{{if .Earlier}} title="{{.Earlier}}"{{end}} class="res">
{{- if eq .Status "same"}}<span role="img" aria-label="passing, unchanged">✓</span>
{{- else if eq .Status "first"}}✓ new
{{- else if eq .Status "worse"}}{{template "change" .}} <span class="worse" role="img" aria-label="worse">▼</span>
{{- else if eq .Status "better"}}{{template "change" .}} <span class="better" role="img" aria-label="better">▲</span>
{{- else if eq .Status "fail"}}<b class="f">{{.Score}}</b> <span class="worse">still failing</span>
{{- else if eq .Status "firstfail"}}<b class="f">{{.Score}}</b> <span class="worse">failing</span>
{{- else}}<span class="warn">not scored</span>{{end}}</span><span class="small">{{.Seconds}} · {{.Price}}</span>
{{- with .Judge}}<div class="small judge">{{.}}</div>{{end}}
{{- if .Drift}}<div class="small drift">{{.Drift}}</div>{{end}}
{{- if .Explainable}}<div class="small">{{.Why}} <a href="/runs/{{.RunID}}#case-{{.CaseID}}">Open</a></div>{{end}}</div>
{{- else}}<div class="h">not run</div>{{end}}{{end}}

{{- define "header"}}<header><h1>flow-eval</h1><nav class="pages" aria-label="Pages"><a href="/"{{if eq .Page "summary"}} aria-current="page"{{end}}>Summary</a><a href="/history"{{if eq .Page "history"}} aria-current="page"{{end}}>History</a></nav><a href="/cases"{{if eq .Page "cases"}} aria-current="page"{{end}} class="small">Cases</a><a href="/diff{{with .Kind}}?kind={{.}}{{end}}" class="small">Compare runs</a></header>{{end}}`))

var historyTmpl = template.Must(template.Must(_sharedTmpl.Clone()).New("history").Parse(`{{define "lane"}}{{if .Ran}}<div><span class="num">{{.Passed}}/{{.Scored}}</span>
{{- if .Text}} <span class="muted">{{.Text}}</span>{{else}}
{{- if .Worse}} <span class="worse">▼ {{.Worse}} worse</span>{{end}}
{{- if .Better}} {{if .Worse}}&nbsp;{{end}}<span class="better">▲ {{.Better}} better</span>{{end}}
{{- if .Unscored}} {{if or .Worse .Better}}&nbsp;{{end}}<span class="warn">{{.Unscored}} not scored</span>{{end}}{{end}}</div>
{{- else}}<div class="muted">–</div>{{end}}{{end}}

{{- define "spend"}}{{if .Ran}}<div class="small muted">{{if .Seconds}}avg {{.Seconds}} · {{end}}{{.Price}} total{{with .Judge}}<div>{{.}}</div>{{end}}{{if .Drift}}<div class="drift">{{.Drift}}</div>{{end}}{{range .Activity}}<div>{{.}}</div>{{end}}</div>
{{- else}}<div class="muted">–</div>{{end}}{{end}}

{{- define "source"}}from {{.}}{{end -}}

<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>flow-eval — {{.Kind}} cases</title>
<style>` + historyCSS + `</style></head><body>
{{template "header" header "history" .Kind}}
<nav class="tabs kinds" aria-label="Case set"><a href="/history"{{if eq .Kind "generic"}} aria-current="page"{{end}}>Generic</a><a href="/prod"{{if eq .Kind "prod"}} aria-current="page"{{end}}>Prod</a></nav>
{{- with .Empty}}
<div class="empty">
{{- if .Count}}<h2>{{plural .Count (printf "%s case" $.Kind)}}, not run yet</h2><p class="muted">Health and runs appear here after the first run.</p>
{{- range .Suites}}{{$suite := .Name}}
<h3>{{.Name}} &nbsp;<span class="small muted" style="font-weight:400">cases/{{$.Kind}}/{{.Name}}/</span></h3>
<ul>{{range .Cases}}<li>{{.ID}}{{with .Source.Repo}} <span class="muted small">{{template "source" .}}</span>{{end}}</li>{{end}}</ul>
{{- end}}
{{- else if eq $.Kind "prod"}}<h2>No prod cases yet</h2><p class="muted">Cases you add from flow runs are saved in cases/prod/ and appear here. They never count towards generic health.</p>
{{- else}}<h2>No generic cases yet</h2><p class="muted">Cases saved in cases/generic/ appear here.</p>{{end}}
</div>
{{- else}}
<div class="top"><div>
{{- with .Head}}<div><span class="big">{{.Share}}</span> &nbsp;{{if $.Suite}}{{$.Kind}} {{$.Suite}} cases{{else}}of {{$.Kind}} cases{{end}} passing{{template "since" .}}</div>{{template "sides" .}}
{{- else}}<div class="muted">No scored {{$.Kind}} {{with $.Suite}}{{.}} {{end}}results yet</div>{{end}}</div>
<nav class="tabs" aria-label="Chart"><a href="{{home .Kind}}"{{if not .Suite}} aria-current="true"{{end}}>Total</a>
{{- range .Suites}}<a href="{{home $.Kind}}?suite={{.}}"{{if eq . $.Suite}} aria-current="true"{{end}}>{{.}}</a>{{end}}</nav></div>
{{- if .Charts}}
<div id="chart"{{if .Suite}} class="two"{{end}}>
{{- template "charts" .Charts}}
<div class="small muted note">Counts the latest result of each case{{if not .Suite}}, per model, with and without flow{{end}}. A partial run updates only the cases it ran.{{with .Judge}} {{.}}{{end}}</div></div>
<div id="tip"></div>
{{- end}}
<div class="g cols"><span>Runs</span>{{range .Sides}}<span>{{.}}</span>{{end}}</div>
{{- range .Rows}}
<details class="run" id="{{.ID}}"><summary class="g"><span class="n"><b>{{.When}}</b> &nbsp;<span class="muted">{{.Model}}{{with .Note}}, {{.}}{{end}}</span></span>{{range .Lanes}}<div>{{template "lane" .}}
{{- if .Seconds}}<div class="small muted">{{.Seconds}} · {{.PerCase}} per case{{with .Drift}} <span class="drift">{{.}}</span>{{end}}</div>{{end}}</div>{{end}}</summary><div class="in">
{{- range $suite := .Suites}}
<details{{if .Open}} open{{end}}><summary class="g"><span class="n">{{.Name}} &nbsp;<span class="small muted">cases/{{$.Kind}}/{{.Name}}/</span></span>
{{- range $side, $lane := .Lanes}}<div>{{with index $suite.Runs $side}}<a class="open small" href="/runs/{{.}}">Open run</a>{{end}}{{template "lane" $lane}}{{if $lane.Ran}}{{template "spend" $lane}}{{end}}</div>{{end}}</summary><div class="case">
{{- range .Cases}}
<div class="g"><span class="name">{{if .Path}}<a href="{{.Path}}">{{.ID}}</a>{{else}}{{.ID}}{{end}}{{with .Repo}}<div class="small muted">{{template "source" .}}</div>{{end}}</span>{{range .Results}}{{template "result" .}}{{end}}</div>
{{- end}}</div></details>
{{- end}}
<div class="g"><span class="plain muted">Whole run</span>{{range .Lanes}}{{template "spend" .}}{{end}}</div>
{{- if .Compare}}
<div class="g small"><span class="plain"><a href="/diff?kind={{$.Kind}}&launch={{.ID}}">Compare flow with no flow</a></span><span></span><span></span></div>
{{- end}}</div></details>
{{- end}}
<script>` + historyJS + `</script>
{{- end}}
</body></html>`))

const historyCSS = `
:root{--bg:#fff;--fg:#111827;--muted:#6b7280;--border:#e5e7eb;--panel:#f9fafb;--bad:#b91c1c;--ok:#047857;--warn:#92400e;--accent:#2563eb;--m0:#2563eb;--m1:#c2410c;--m2:#0f766e}
@media(prefers-color-scheme:dark){:root{--bg:#0f1115;--fg:#f3f4f6;--muted:#9ca3af;--border:#262a33;--panel:#171a21;--bad:#f87171;--ok:#34d399;--warn:#fbbf24;--accent:#60a5fa;--m0:#60a5fa;--m1:#fb923c;--m2:#2dd4bf}}
*{box-sizing:border-box}
body{margin:0 auto;max-width:900px;padding:24px 20px 60px;background:var(--bg);color:var(--fg);font:14px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
header{display:flex;justify-content:space-between;align-items:baseline;gap:18px}h1{font-size:16px;margin:0}
.pages{display:flex;gap:18px;margin-right:auto;margin-left:28px}.pages a{color:var(--muted)}header a[aria-current]{color:var(--fg);font-weight:600}
.empty{margin-top:56px;max-width:560px}.empty h2{font-size:20px;margin:0 0 6px}.empty h3{font-size:13px;margin:18px 0 2px}.empty p{margin:0}.empty li{overflow-wrap:anywhere}.empty ul{margin:0;padding:0;list-style:none}
.muted{color:var(--muted)}.small{font-size:12px}.worse{color:var(--bad)}.better{color:var(--ok)}.warn{color:var(--warn)}
.top{display:flex;justify-content:space-between;align-items:flex-end;gap:16px;flex-wrap:wrap;margin-top:28px;min-height:76px}
.big{font-size:44px;font-weight:650;line-height:1;letter-spacing:-.02em}.top .line{margin-top:8px}
.tabs{display:flex;gap:18px}.kinds{margin-top:24px}.tabs a{color:var(--muted);padding:2px 0;border-bottom:2px solid transparent}
.tabs a:hover{text-decoration:none;color:var(--fg)}.tabs a[aria-current]{color:var(--fg);font-weight:600;border-color:var(--fg)}
#chart{display:grid;gap:28px;margin-top:14px}#chart.two{grid-template-columns:1fr 1fr}#chart .note{grid-column:1/-1;margin-top:-6px}
#chart .p{font-size:12px;color:var(--muted);margin:10px 0 0}#chart h2+.p{margin-top:0}
#chart h2{font-size:13px;margin:0 0 2px}svg{display:block;width:100%;height:auto;overflow:visible}
svg text{fill:var(--muted);font-size:11px}svg .end{fill:var(--fg);font-weight:600}
svg .grid{stroke:var(--border)}svg a:focus-visible{outline:2px solid var(--accent);outline-offset:2px;border-radius:8px}
#tip{position:fixed;pointer-events:none;background:var(--fg);color:var(--bg);font-size:12px;padding:6px 9px;border-radius:6px;max-width:280px;white-space:pre-line;display:none;z-index:2}
.g{display:grid;grid-template-columns:minmax(0,1fr) 220px 220px;gap:0 16px;align-items:baseline;padding:11px 8px;font-variant-numeric:tabular-nums}
.cols{margin-top:36px;padding-bottom:6px;font-size:12px;color:var(--muted);border-bottom:1px solid var(--border)}
summary{list-style:none;cursor:pointer}summary::-webkit-details-marker{display:none}summary:hover{background:var(--panel)}
summary:focus-visible{outline:2px solid var(--accent);outline-offset:-2px}
.n::before{content:"";display:inline-block;width:6px;height:6px;margin:0 9px 2px 1px;border:solid var(--muted);border-width:1.5px 1.5px 0 0;transform:rotate(45deg)}details[open]>summary>.n::before{transform:rotate(135deg)}
.run{border-bottom:1px solid var(--border)}.run[open]{padding-bottom:12px}
.open{float:right;margin-left:8px}
.num{font-weight:600;display:inline-block;min-width:46px}
.in .g{padding:6px 8px}.in summary .n,.in .plain{padding-left:16px}.case .g{padding:5px 8px}.case .name{padding-left:48px;overflow-wrap:anywhere}
.res{display:inline-block;min-width:108px}.drift{color:var(--fg);font-weight:600}.h .drift,.h .judge{margin-left:108px}.h{color:var(--muted)}.h b{color:var(--fg);font-weight:600}.h b.f{color:var(--bad)}
@media(max-width:700px){.g{grid-template-columns:1fr 1fr}.g>:first-child{grid-column:1/-1}.cols>:first-child{display:none}#chart.two{grid-template-columns:1fr}.h .drift,.h .judge{margin-left:0}}
`

const historyJS = `
const tip = document.getElementById('tip');
document.addEventListener('click', e => {
  const a = e.target.closest('a[data-run]');
  if (!a) return;
  e.preventDefault();
  const row = document.getElementById(a.dataset.run);
  row.open = true;
  row.scrollIntoView({block: 'center'});
});
const show = e => {
  if (!tip) return;
  const a = e.target.closest && e.target.closest('[data-tip]');
  tip.style.display = a ? 'block' : 'none';
  if (!a) return;
  tip.textContent = a.dataset.tip;
  const box = a.getBoundingClientRect();
  tip.style.left = Math.min(box.left + 18, innerWidth - 290) + 'px';
  tip.style.top = box.bottom + 4 + 'px';
};
document.addEventListener('mouseover', show);
document.addEventListener('focusin', show);
`
