package report

import (
	"cmp"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
)

// _recentTrials is how many of a model's last scored trials on a side its passing share covers.
const _recentTrials = 5

// casePage is the data of one case's page.
type casePage struct {
	Kind   string
	Suites []caseGroup
	Models []modelChoice
	Case   cases.Case
	About  aboutView
	Path   string
	Sides  [sides]string

	NotRun string // the picked model, when only it has no run of the case
	Head   *headView
	Charts []chartView
	Judge  string // as in historyPage, "" when no judge grades the case
	Exact  bool   // a model's line is drawn with one of its versions
	Recent int
	Rows   []caseRow
}

type caseGroup struct {
	Name  string
	Cases []caseChoice
}

type caseChoice struct {
	ID       string
	Path     string
	Selected bool
}

type modelChoice struct {
	Label    string
	Query    string
	Selected bool
	Ran      bool // the case has a run with it
}

// aboutView describes the case itself.
type aboutView struct {
	Review  *cases.ReviewLabels
	Visual  *cases.VisualLabels
	Diff    string
	Task    string
	HeldOut []string // file names
}

type caseRow struct {
	ID      string
	When    string
	Model   string
	Details string // where the expanded run is served
	Results [sides]*resultView
}

func casePath(kind string, key caseKey) string {
	return "/cases/" + kind + "/" + key.suite + "/" + url.PathEscape(key.id)
}

// loadCases returns every case of both kinds, ordered by kind, role and id. It answers the request
// itself when ok is false.
func loadCases(w http.ResponseWriter, r *http.Request, casesRoot string) (all []cases.Case, ok bool) {
	all, invalid, err := cases.LoadAll(casesRoot, cases.KindAll, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil, false
	}
	for _, problem := range invalid {
		slog.WarnContext(r.Context(), "invalid case left out", "err", problem)
	}
	return all, true
}

// findCase returns the case a request's path names, and all cases. It answers the request itself
// when ok is false.
func findCase(w http.ResponseWriter, r *http.Request, casesRoot string) (c cases.Case, all []cases.Case, ok bool) {
	kind, suite, id := r.PathValue("kind"), r.PathValue("suite"), r.PathValue("id")
	if all, ok = loadCases(w, r, casesRoot); !ok {
		return c, nil, false
	}
	i := slices.IndexFunc(all, func(c cases.Case) bool { return c.Kind == kind && c.Role == suite && c.ID == id })
	if i < 0 {
		http.NotFound(w, r)
		return c, nil, false
	}
	return all[i], all, true
}

// selectorGroups splits all into the case selector's groups, one per kind and suite that has a
// case, in the order it lists them.
func selectorGroups(all []cases.Case) [][]cases.Case {
	var groups [][]cases.Case
	for _, kind := range cases.Kinds {
		for _, suite := range cases.Roles {
			var group []cases.Case
			for _, c := range all {
				if c.Kind == kind && c.Role == suite {
					group = append(group, c)
				}
			}
			if len(group) > 0 {
				groups = append(groups, group)
			}
		}
	}
	return groups
}

// caseHandler serves the page of the case its path names.
func caseHandler(st *store.Store, casesRoot string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, all, ok := findCase(w, r, casesRoot); ok {
			serveCasePage(w, r, st, c, all)
		}
	}
}

// firstCaseHandler serves the page of the case the selector lists first.
func firstCaseHandler(st *store.Store, casesRoot string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		all, ok := loadCases(w, r, casesRoot)
		if !ok {
			return
		}
		if len(all) == 0 {
			http.Error(w, "no cases", http.StatusNotFound)
			return
		}
		serveCasePage(w, r, st, selectorGroups(all)[0][0], all)
	}
}

// serveCasePage renders c's page; ?model= and ?effort= narrow it to one model.
func serveCasePage(w http.ResponseWriter, r *http.Request, st *store.Store, c cases.Case, all []cases.Case) {
	reported, err := st.ReportedModels(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	options := modelOptions(reported)
	var picked *modelOption
	if name, effort := r.URL.Query().Get("model"), r.URL.Query().Get("effort"); name != "" {
		i := slices.IndexFunc(options, func(o modelOption) bool { return o.name() == name && o.effort == effort })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		picked = &options[i]
	}
	stored, err := st.History(r.Context(), store.HistoryFilter{Kind: c.Kind, Role: c.Role, CaseID: c.ID, Limit: _historyLaunches})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page := newCasePage(c, all, options, picked, stored)
	if page.About, err = newAbout(c); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderHTML(w, caseTmpl, page)
}

// caseImageHandler serves one of a visual case's two images.
func caseImageHandler(casesRoot, name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, _, ok := findCase(w, r, casesRoot); ok {
			http.ServeFile(w, r, filepath.Join(c.Dir, name))
		}
	}
}

func newAbout(c cases.Case) (aboutView, error) {
	var about aboutView
	switch c.Role {
	case "review":
		labels, err := cases.LoadReviewLabels(c.Dir)
		if err != nil {
			return about, err
		}
		diff, err := os.ReadFile(filepath.Join(c.Dir, "diff.patch"))
		if err != nil {
			return about, err
		}
		about.Review, about.Diff = &labels, string(diff)
	case "impl":
		task, err := os.ReadFile(filepath.Join(c.Dir, "task.md"))
		if err != nil {
			return about, err
		}
		about.Task = strings.TrimSpace(string(task))
		heldOut := os.DirFS(filepath.Join(c.Dir, "testdata"))
		err = fs.WalkDir(heldOut, "heldout", func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				about.HeldOut = append(about.HeldOut, strings.TrimPrefix(path, "heldout/"))
			}
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return about, err
		}
	case "visual":
		labels, err := cases.LoadVisualLabels(c.Dir)
		if err != nil {
			return about, err
		}
		about.Visual = &labels
	}
	return about, nil
}

// caseRun is a launch that tried the case.
type caseRun struct {
	*launch
	trials [sides][]caseTrial
	ran    []string // the exact versions its trials ran on
}

type caseTrial struct {
	store.Trial
	version string // "" when not recorded
}

func newCaseRun(s store.Launch) *caseRun {
	r := &caseRun{launch: newLaunch(s, nil)}
	for _, run := range s.Runs {
		side := sideOf(run.Run)
		for _, t := range run.Trials {
			v := r.passed.ranOn(run.Harness, t.ReportedModel)
			r.trials[side] = append(r.trials[side], caseTrial{Trial: t, version: v})
			if v != "" && !slices.Contains(r.ran, v) {
				r.ran = append(r.ran, v)
			}
		}
	}
	return r
}

func (r *caseRun) isIn(o modelOption) bool {
	return r.passed.sameFamily(o) && (o.version == "" || slices.Contains(r.ran, o.version))
}

// scored returns the scored trials of o on a side. A trial without a recorded version counts only for
// its family.
func (r *caseRun) scored(o modelOption, side int) []caseTrial {
	var out []caseTrial
	for _, t := range r.trials[side] {
		if !t.InfraError && (o.version == "" || o.version == t.version) {
			out = append(out, t)
		}
	}
	return out
}

// title names the model as it was passed, then the version it ran on when that adds something, and
// what else sets the run apart.
func (r *caseRun) title() string {
	name := r.model
	ran := slices.DeleteFunc(slices.Clone(r.ran), func(v string) bool { return v == r.passed.version })
	if len(ran) > 0 {
		name += ", ran " + strings.Join(ran, " and ")
	}
	parts := append([]string{name}, r.variant...)
	if k := max(len(r.trials[noFlow]), len(r.trials[withFlow])); k > 1 {
		parts = append(parts, plural(k, "trial"))
	}
	return strings.Join(parts, ", ")
}

// newCasePage builds the page of c over stored, its launches from the oldest. picked is nil for all models.
func newCasePage(c cases.Case, all []cases.Case, options []modelOption, picked *modelOption, stored []store.Launch) casePage {
	key := caseKey{c.Role, c.ID}
	page := casePage{Kind: c.Kind, Case: c, Path: casePath(c.Kind, key), Sides: _sideNames, Recent: _recentTrials}
	for _, listed := range selectorGroups(all) {
		kind, suite := listed[0].Kind, listed[0].Role
		group := caseGroup{Name: suite}
		if kind == cases.KindProd {
			group.Name = kind + " " + suite
		}
		for _, other := range listed {
			k := caseKey{suite, other.ID}
			selected := kind == c.Kind && k == key
			group.Cases = append(group.Cases, caseChoice{ID: other.ID, Path: casePath(kind, k), Selected: selected})
		}
		page.Suites = append(page.Suites, group)
	}

	var runs []*caseRun
	for _, s := range stored {
		runs = append(runs, newCaseRun(s))
	}
	for _, o := range options {
		page.Models = append(page.Models, modelChoice{
			Label: o.label(), Query: o.query(), Selected: picked != nil && o == *picked,
			Ran: slices.ContainsFunc(runs, func(r *caseRun) bool { return r.isIn(o) }),
		})
	}
	if picked != nil {
		ran := len(runs) > 0
		runs = slices.DeleteFunc(runs, func(r *caseRun) bool { return !r.isIn(*picked) })
		if ran && len(runs) == 0 {
			page.NotRun = picked.label()
		}
	}
	page.fillRows(runs, key)
	page.fillCharts(runs, options, picked)
	return page
}

// fillRows compares each run with the previous scored one of the same model, however it was passed.
func (p *casePage) fillRows(runs []*caseRun, key caseKey) {
	latest := map[resultKey]*cell{}
	for _, r := range runs {
		r.compare(latest)
		row := caseRow{ID: r.id, When: shortTime(r.when), Model: r.title(), Details: p.Path + "/runs/" + url.PathEscape(r.id)}
		for side := range sides {
			c := r.cells[side][key]
			if c == nil {
				continue
			}
			row.Results[side] = newResult(c, key.id)
			// The expanded run holds the reason and the judge's price.
			row.Results[side].Explainable = false
			row.Results[side].Judge = ""
		}
		p.Rows = append(p.Rows, row)
	}
	slices.Reverse(p.Rows)
}

// recent is how many of a model's last scored trials on a side passed.
type recent struct{ passes []bool }

func (r *recent) add(trials []caseTrial) {
	for _, t := range trials {
		r.passes = append(r.passes, t.Passed)
	}
	r.passes = r.passes[max(0, len(r.passes)-_recentTrials):]
}

func (r *recent) passed() int {
	n := 0
	for _, ok := range r.passes {
		if ok {
			n++
		}
	}
	return n
}

// share is the percentage passing over all of rs; ok is false when they hold no trial.
func share(rs ...*recent) (percent float64, ok bool) {
	n, passed := 0, 0
	for _, r := range rs {
		n += len(r.passes)
		passed += r.passed()
	}
	if n == 0 {
		return 0, false
	}
	return 100 * float64(passed) / float64(n), true
}

// fillCharts replays the runs of stock prompts and roles for the headline and the charts.
func (p *casePage) fillCharts(runs []*caseRun, options []modelOption, picked *modelOption) {
	// The headline never counts a trial twice: versions are left to their family unless one is picked.
	var counted, drawn []modelOption
	for _, o := range options {
		if o.version == "" && (picked == nil || o == *picked) || picked != nil && o == *picked {
			counted = append(counted, o)
			drawn = append(drawn, o)
		} else if picked != nil && picked.version == "" { // runs holds only its own versions
			drawn = append(drawn, o)
		}
	}
	windows := map[modelOption]*[sides]recent{}
	lines := map[modelOption]*[sides][metrics]chartLine{}
	for _, o := range drawn {
		windows[o], lines[o] = &[sides]recent{}, &[sides][metrics]chartLine{}
	}
	pool := func(in ...int) (float64, bool) {
		var rs []*recent
		for _, o := range counted {
			for _, side := range in {
				rs = append(rs, &windows[o][side])
			}
		}
		return share(rs...)
	}

	var launches []*launch
	var shares []float64
	for i, r := range runs {
		launches = append(launches, r.launch)
		if !r.health {
			continue
		}
		for _, o := range drawn {
			if !r.isIn(o) {
				continue
			}
			for side := range sides {
				trials := r.scored(o, side)
				if len(trials) == 0 {
					continue
				}
				window := &windows[o][side]
				window.add(trials)
				percent, _ := share(window)
				usd, sec := averageSpend(trials)
				tip := func(text string) string { return fmt.Sprintf("%s, %s\n%s", shortTime(r.when), o.row(), text) }
				for m, point := range [metrics]chartPoint{
					passing: {i, percent, tip(fmt.Sprintf("%d of last %s passed", window.passed(), plural(len(window.passes), "trial")))},
					pricing: {i, usd, tip(price(usd) + " per trial")},
					timing:  {i, sec, tip(seconds(sec) + " per trial")},
				} {
					line := &lines[o][side][m]
					line.points = append(line.points, point)
				}
			}
		}
		if v, ok := pool(noFlow, withFlow); ok {
			shares = append(shares, v)
		}
	}
	if len(shares) == 0 {
		return
	}

	p.Head = newHead(shares)
	flow, hasFlow := pool(withFlow)
	basic, hasBasic := pool(noFlow)
	if hasFlow && hasBasic {
		p.Head.Flow, p.Head.NoFlow = wholePercent(flow), wholePercent(basic)
	}
	var out sideLines
	for _, o := range drawn {
		for side := range sides {
			for m, line := range lines[o][side] {
				if len(line.points) == 0 {
					continue
				}
				line.name, line.exact = lineName(o.row()), o.version != ""
				out[side][m] = append(out[side][m], line.styled(o.place))
				p.Exact = p.Exact || line.exact && picked.version == ""
			}
		}
	}
	p.Charts = drawSides(launches, out, "trial", 142)
	if p.Case.Role == _judgeRole {
		p.Judge = _judgeNote
	}
}

// averageSpend averages what trials, of which there is at least one, cost and took.
func averageSpend(trials []caseTrial) (usd, sec float64) {
	for _, t := range trials {
		usd += t.CostUSD
		sec += float64(t.WallMS) / 1000
	}
	n := float64(len(trials))
	return usd / n, sec / n
}

var caseTmpl = template.Must(template.Must(_sharedTmpl.Clone()).New("case").Funcs(template.FuncMap{
	"patch": patchHTML,
	"join":  strings.Join,
	"title": func(c cases.Case) string { return cmp.Or(c.Title, c.ID) },
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>flow-eval — {{.Case.ID}}</title>
<style>` + historyCSS + caseCSS + `</style></head><body>
{{template "header" header "cases" .Kind}}
<form class="pick" autocomplete="off"><select class="c" aria-label="Case">
{{- range .Suites}}<optgroup label="{{.Name}}">{{range .Cases}}<option value="{{.Path}}"{{if .Selected}} selected{{end}}>{{.ID}}</option>{{end}}</optgroup>{{end}}</select>
<select class="m" aria-label="Model and effort"><option value="">All models</option>
{{- range .Models}}<option value="?{{.Query}}"{{if .Selected}} selected{{end}}>{{.Label}}{{if not .Ran}} (not run yet){{end}}</option>{{end}}</select></form>
<details class="about"><summary><span class="n">{{title .Case}} &nbsp;<span class="small muted">cases/{{.Kind}}/{{.Case.Role}}/{{.Case.ID}}/</span></span></summary><div class="body">
{{- with .Case.Description}}<p>{{.}}</p>{{end}}
{{- with .About.Review}}<h4>Expected defects</h4>{{with .Defects}}<ul>{{range .}}<li>{{.ID}}, {{.Severity}}, <code>{{.File}}{{with .Line}}:{{.}}{{end}}</code><br>{{.Summary}}</li>{{end}}</ul>{{else}}<p>None, the diff is clean.</p>{{end}}
<h4>Diff under review</h4>{{patch $.About.Diff}}{{end}}
{{- if .About.Task}}<h4>Checks</h4><ul>{{range .Case.Verify}}<li><code>{{.}}</code></li>{{end}}{{with .About.HeldOut}}<li>Held-out tests: <code>{{join . ", "}}</code></li>{{end}}</ul><h4>Task</h4><pre>{{.About.Task}}</pre>{{end}}
{{- with .About.Visual}}<div class="shots"><figure><img src="{{$.Path}}/mockup.png" alt="Mockup image"><figcaption class="small muted">Mockup</figcaption></figure><figure><img src="{{$.Path}}/capture.png" alt="Capture image"><figcaption class="small muted">Capture</figcaption></figure></div>
<h4>Expected verdict: {{.Verdict}}</h4>{{with .Defects}}<ul>{{range .}}<li>{{.Summary}}</li>{{end}}</ul>{{end}}{{end}}</div></details>
{{- if not .Rows}}
<div class="empty" style="margin-top:32px">{{if .NotRun}}<h2>Not run with {{.NotRun}} yet</h2><p class="muted"><a href="{{.Path}}">Show all models</a></p>
{{- else}}<h2>Not run yet</h2><p class="muted">Results appear here after the first run.</p>{{end}}</div>
{{- else}}
<div class="top"><div>
{{- with .Head}}<div><span class="big">{{.Share}}</span> &nbsp;of recent trials passing{{template "since" .}}</div>{{template "sides" .}}
{{- else}}<div class="muted">No scored results yet</div>{{end}}</div></div>
{{- if .Charts}}
<div id="chart" class="two">
{{- template "charts" .Charts}}
<div class="small muted note">Passing covers a model's last {{.Recent}} trials of this case; price and time are each run's own.{{with .Judge}} {{.}}{{end}}{{if .Exact}} A dashed line is one exact version, also counted in its model.{{end}}</div></div>
{{- end}}
<div id="tip"></div>
<div class="g cols"><span>Runs</span>{{range .Sides}}<span>{{.}}</span>{{end}}</div>
{{- range .Rows}}
<details class="run" id="{{.ID}}" data-details="{{.Details}}"><summary class="g"><span class="n"><b>{{.When}}</b> &nbsp;<span class="muted">{{.Model}}</span></span>{{range .Results}}{{template "result" .}}{{end}}</summary><div class="load"></div></details>
{{- end}}
{{- end}}
<script>` + historyJS + caseJS + `</script>
</body></html>`))

const caseCSS = `
.pick{display:flex;gap:10px;flex-wrap:wrap;align-items:flex-start;margin-top:28px}
.pick select{font:inherit;color:var(--fg);background:var(--bg);border:1px solid var(--border);border-radius:6px;padding:5px 8px;max-width:100%}
.pick select:hover{border-color:var(--muted)}.pick select:focus-visible{outline:2px solid var(--accent);outline-offset:1px}.pick .c{font-weight:600}
.about{margin-top:10px}.about>summary{padding:5px 8px;margin-left:-8px}.about .body{padding:6px 0 4px 17px;max-width:760px}
.body p{margin:0 0 8px}.body h4,.side h4{font-size:12px;font-weight:600;margin:12px 0 2px}.body ul,.side ul{margin:0;padding-left:18px}
.shots{display:flex;gap:16px;flex-wrap:wrap}.shots figure{margin:0}.shots img{display:block;width:360px;max-width:100%;border:1px solid var(--border)}
.about+.top{margin-top:16px}
.facts .g{padding:3px 8px}.facts .g>:first-child{padding-left:16px;color:var(--muted)}.facts{padding-bottom:4px}
.side{margin:10px 8px 0 16px;padding-top:10px;border-top:1px solid var(--border)}.side h3{font-size:14px;margin:0}.side h3 a{font-size:12px;font-weight:400;margin-left:10px}
.side p{margin:2px 0 6px;max-width:760px}.fold>summary{padding:4px 0}.fold>div,.fold>pre{margin:2px 0 8px 17px}.fold li{margin-bottom:6px}
.fold .fold>summary{padding:2px 0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.ord{display:inline-block;min-width:22px;color:var(--muted);font-variant-numeric:tabular-nums}.tool{display:inline-block;min-width:52px;font-weight:600}
.load:empty{display:none}.load>p{margin:4px 16px}
@media(max-width:700px){.res{min-width:0;margin-right:10px}.h>.small{white-space:nowrap}}
pre{font:12px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;background:var(--panel);padding:10px 12px;margin:0;border-radius:6px;max-height:360px;overflow:auto;white-space:pre-wrap;overflow-wrap:anywhere}
pre .a{color:var(--ok)}pre .d{color:var(--bad)}code{font:12px ui-monospace,SFMono-Regular,Menlo,monospace}
`

// caseJS follows the two selectors and loads a run's details when it is first opened.
const caseJS = `
const pick = document.querySelector('.pick');
pick.addEventListener('change', () => {
  location.href = pick.querySelector('.c').value + pick.querySelector('.m').value;
});
// Going back can restore this page as it was left, with the choice that led away from it.
addEventListener('pageshow', e => { if (e.persisted) pick.reset(); });
document.addEventListener('toggle', async e => {
  const run = e.target;
  if (!run.open || !run.dataset.details) return;
  const from = run.dataset.details, box = run.querySelector('.load');
  delete run.dataset.details;
  try {
    const res = await fetch(from);
    if (!res.ok) throw new Error(res.statusText);
    box.innerHTML = await res.text();
  } catch {
    run.dataset.details = from;
    box.innerHTML = '<p class="warn">Could not load this run. Close and open it to try again.</p>';
  }
}, true);
`
