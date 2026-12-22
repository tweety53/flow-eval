package report

import (
	"bytes"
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
	"github.com/tweety53/flow-eval/internal/trace"
)

// NewHandler returns an HTTP handler serving the Generic and Prod history pages, case and run detail
// pages, the side-by-side diff view, and JSON API endpoints. casesRoot is read on every history request,
// so a case added while serving shows up at once.
func NewHandler(st *store.Store, casesRoot string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", historyHandler(st, casesRoot, cases.KindGeneric))
	mux.HandleFunc("GET /prod", historyHandler(st, casesRoot, cases.KindProd))

	mux.HandleFunc("GET /cases/{kind}/{suite}/{id}", caseHandler(st, casesRoot))
	mux.HandleFunc("GET /cases/{kind}/{suite}/{id}/runs/{launch}", caseRunHandler(st, casesRoot))
	for _, name := range []string{"mockup.png", "capture.png"} {
		mux.HandleFunc("GET /cases/{kind}/{suite}/{id}/"+name, caseImageHandler(casesRoot, name))
	}

	mux.HandleFunc("GET /runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		detail, err := st.GetRun(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderHTML(w, runTmpl, newRunPage(detail, casesRoot))
	})

	mux.HandleFunc("GET /diff", diffHandler(st))

	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) {
		runs, err := st.ListRuns(r.Context(), store.RunFilter{
			Kind: r.URL.Query().Get("kind"), Role: r.URL.Query().Get("role"), Limit: 200,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = WriteJSON(w, runs)
	})

	mux.HandleFunc("GET /api/diff", func(w http.ResponseWriter, r *http.Request) {
		d, err := st.DiffRuns(r.Context(), r.URL.Query().Get("base"), r.URL.Query().Get("cand"), store.DefaultDiffMargin)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = WriteJSON(w, d)
	})

	return mux
}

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
	Diff     *store.RunDiff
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
		renderHTML(w, diffTmpl, page)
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
	p.Diff = &d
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

func renderHTML(w http.ResponseWriter, tmpl *template.Template, data any) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

var funcMap = template.FuncMap{
	"home": func(kind string) string {
		if kind == cases.KindProd {
			return "/prod"
		}
		return "/"
	},
	"upper":     strings.ToUpper,
	"pct":       func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) },
	"sec":       wallSeconds,
	"times":     timeLine,
	"count":     func(n *int64) string { return known(n, func(v int64) string { return fmt.Sprint(v) }) },
	"counted":   counted,
	"tokens":    tokensLine,
	"activity":  func(t trace.Totals) string { return strings.Join(activity(t), " · ") },
	"callTime":  callSeconds,
	"inc":       func(n int) int { return n + 1 },
	"truncate":  truncate,
	"money":     money,
	"inclJudge": inclJudge,
	"judgeCost": judgeCost,
	"judgeName": judgeName,
	"runCosts":  runCosts,
	"tok":       formatTokens,
	"signedTok": signedTokens,
	"tokDeltaClass": func(n int64) string {
		if n < -500 {
			return "good"
		}
		if n > 500 {
			return "bad"
		}
		return "neutral"
	},
	"shortHash":   shortHash,
	"signedScore": func(v float64) string { return fmt.Sprintf("%+.1f", v) },
	"signedPct":   func(v float64) string { return fmt.Sprintf("%+.0f%%", v*100) },
	"signedMoney": signedMoney,
	"signedSec":   func(ms int64) string { return fmt.Sprintf("%+.1fs", float64(ms)/1000) },
	"scoreClass": func(v float64) string {
		if v > 0.05 {
			return "good"
		}
		if v < -0.05 {
			return "bad"
		}
		return "neutral"
	},
	"lowerBetterClass": func(v float64) string {
		if v < -0.00005 {
			return "good"
		}
		if v > 0.00005 {
			return "bad"
		}
		return "neutral"
	},
	"wallDeltaClass": func(ms int64) string {
		if ms < -200 {
			return "good"
		}
		if ms > 200 {
			return "bad"
		}
		return "neutral"
	},
}

const baseCSS = `
:root {
  --bg: #ffffff; --fg: #111827; --muted: #6b7280; --border: #e5e7eb; --panel: #f9fafb;
  --ok-bg: #ecfdf5; --ok-fg: #065f46; --bad-bg: #fef2f2; --bad-fg: #991b1b;
  --warn-bg: #fffbeb; --warn-fg: #92400e; --accent: #2563eb; --accent-soft: #eff6ff;
}
@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0f1115; --fg: #f3f4f6; --muted: #9ca3af; --border: #262a33; --panel: #171a21;
    --ok-bg: #064e3b; --ok-fg: #a7f3d0; --bad-bg: #7f1d1d; --bad-fg: #fecaca;
    --warn-bg: #78350f; --warn-fg: #fde68a; --accent: #60a5fa; --accent-soft: #1e293b;
  }
}
* { box-sizing: border-box; }
body { margin: 0 auto; max-width: 1180px; padding: 24px 20px; background: var(--bg); color: var(--fg);
  font: 14px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
header { display: flex; justify-content: space-between; align-items: center; margin-bottom: 18px; border-bottom: 1px solid var(--border); padding-bottom: 12px; gap: 12px; flex-wrap: wrap; }
nav { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
nav a { padding: 5px 10px; border-radius: 6px; text-decoration: none; color: var(--fg); font-weight: 500; border: 1px solid transparent; }
nav a:hover { background: var(--panel); }
nav a.active { background: var(--accent-soft); color: var(--accent); border-color: var(--accent); }
h1 { font-size: 20px; margin: 0; }
h2 { font-size: 16px; margin: 24px 0 10px; }
h4 { margin: 8px 0 4px; font-size: 13px; color: var(--muted); }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(175px, 1fr)); gap: 12px; margin: 16px 0; }
.card { background: var(--panel); border: 1px solid var(--border); border-radius: 10px; padding: 12px 14px; }
.card .label { font-size: 11px; text-transform: uppercase; letter-spacing: .04em; color: var(--muted); }
.card .value { font-size: 22px; font-weight: 700; margin-top: 3px; }
.card .sub { font-size: 12px; color: var(--muted); margin-top: 2px; }
.good { color: var(--ok-fg); font-weight: 600; }
.bad { color: var(--bad-fg); font-weight: 600; }
.neutral { color: var(--muted); }
table { width: 100%; border-collapse: collapse; margin-top: 8px; }
th, td { text-align: left; padding: 9px 10px; border-bottom: 1px solid var(--border); vertical-align: middle; }
th { font-size: 11px; text-transform: uppercase; letter-spacing: .04em; color: var(--muted); }
tr.improved { background: var(--ok-bg); }
tr.regressed { background: var(--bad-bg); }
tr.infra { background: var(--warn-bg); }
tr.selected { background: var(--accent-soft); }
tr.dimmed { opacity: .28; }
tr.dimmed td { pointer-events: none; }
.badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 11px; font-weight: 600; }
.badge.ok { background: var(--ok-bg); color: var(--ok-fg); }
.badge.bad { background: var(--bad-bg); color: var(--bad-fg); }
.badge.warn { background: var(--warn-bg); color: var(--warn-fg); }
.badge.flow { background: #ede9fe; color: #5b21b6; }
@media (prefers-color-scheme: dark) { .badge.flow { background: #3b0764; color: #ddd6fe; } }
.badge.role { background: var(--panel); border: 1px solid var(--border); color: var(--muted); }
.btn { display: inline-block; padding: 5px 10px; border-radius: 6px; border: 1px solid var(--border); background: var(--panel); color: var(--fg); text-decoration: none; font-size: 12px; font-weight: 600; cursor: pointer; }
.btn:hover { border-color: var(--accent); color: var(--accent); }
.toolbar { display: flex; justify-content: space-between; align-items: center; gap: 12px; margin: 12px 0; flex-wrap: wrap; }
.picker { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; background: var(--panel); padding: 12px 14px; border-radius: 10px; border: 1px solid var(--border); }
.picker label { display: flex; flex-direction: column; gap: 4px; font-size: 11px; text-transform: uppercase; color: var(--muted); flex: 1; min-width: 240px; }
select { padding: 7px 10px; border-radius: 6px; border: 1px solid var(--border); background: var(--bg); color: var(--fg); font-size: 13px; }
.grid2 { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
@media (max-width: 820px) { .grid2 { grid-template-columns: 1fr; } }
pre { background: var(--panel); border: 1px solid var(--border); border-radius: 6px; padding: 10px; overflow-x: auto; max-height: 360px; font-size: 12px; white-space: pre-wrap; word-break: break-word; }
.muted { color: var(--muted); }
.small { font-size: 12px; }
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }
details { margin: 10px 0; border: 1px solid var(--border); border-radius: 8px; padding: 10px 14px; }
summary { cursor: pointer; font-weight: 600; }
.calls details { border: 0; border-top: 1px solid var(--border); border-radius: 0; margin: 0; padding: 7px 0; }
.calls details:first-of-type { margin-top: 8px; }
.calls details > summary { font-weight: 500; overflow-wrap: anywhere; }
.verdict { display: grid; grid-template-columns: max-content 1fr; gap: 4px 16px; margin: 4px 0 12px; }
.verdict dt { color: var(--muted); }
.verdict dd { margin: 0; overflow-wrap: anywhere; }
`

var runTmpl = template.Must(template.New("run").Funcs(funcMap).Parse(`{{define "defects"}}{{range .}}<div><strong>{{.ID}}</strong>{{with .Summary}} {{.}}{{end}}{{if .File}} <span class="muted small">{{.File}}{{with .Line}}:{{.}}{{end}} · {{.Severity}}</span>{{end}}</div>{{else}}none{{end}}{{end -}}
<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>{{.Summary.Model}} — flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <div>
    <h1>{{.Summary.Model}} <span class="muted small">({{.Summary.Effort}})</span> {{if .Summary.FlowRole}}<span class="badge flow">flow: {{.Summary.FlowRole}}</span>{{else}}<span class="badge role">basic</span>{{end}}</h1>
    <div class="muted small">{{.Summary.CaseKind}} {{.Summary.Role}} · {{.Summary.Harness}} · {{.Summary.StartedAt.Format "Jan 02 15:04"}} · <code>{{.Summary.ID}}</code></div>
    <div class="muted small">{{.ReportedModel}}</div>
  </div>
  <nav>
    <a href="{{home .Summary.CaseKind}}">← All Runs</a>
    <a class="btn" href="/diff?role={{.Summary.Role}}&cand={{.Summary.ID}}">Compare →</a>
  </nav>
</header>
<div class="cards">
  <div class="card"><div class="label">Pass Rate</div><div class="value">{{.Summary.Passes}}/{{.Summary.ValidTrials}}</div><div class="sub">{{pct .Summary.PassRate}}</div></div>
  <div class="card"><div class="label">Mean Score</div><div class="value">{{printf "%.1f" .Summary.MeanScore}}</div><div class="sub">out of 100</div></div>
  <div class="card"><div class="label">Est. Cost</div><div class="value">{{money .Summary.TotalCostUSD}}</div><div class="sub">approx PAYG{{if .Judged}}, {{if .Summary.CostIncludesJudge}}incl. judge{{else}}model only{{end}}{{end}}</div></div>
  {{if .Judged}}<div class="card"><div class="label">Judge Cost</div><div class="value">{{judgeCost .Summary.Role .Summary.Cost}}</div><div class="sub">{{judgeName .Summary.Run}}{{with .Summary.JudgeHarness}} · {{.}}{{end}}</div></div>{{end}}
  <div class="card"><div class="label">Tokens</div><div class="value">{{tok .Summary.TotalTokens}}</div><div class="sub">{{tok .Summary.TotalInputTokens}} in · {{tok .Summary.TotalOutputTokens}} out</div><div class="sub">{{tokens .Totals}}</div></div>
  <div class="card"><div class="label">Turns</div><div class="value">{{count .Totals.Turns}}</div><div class="sub">{{counted .Totals.ToolCalls "tool call"}}{{if .Totals.Incomplete}}, some trials not fully recorded{{end}}</div></div>
  <div class="card"><div class="label">Avg Wall</div><div class="value">{{sec .Summary.AvgWallMS}}</div><div class="sub">k={{.Summary.K}}</div><div class="sub">all trials: {{times .Totals}}</div></div>
</div>
<details>
  <summary>Prompt Snapshot — {{or .Summary.PromptName "default"}} {{if .Summary.PromptHash}}<span class="muted small">({{shortHash .Summary.PromptHash}})</span>{{end}}</summary>
  {{if .Summary.PromptText}}<pre>{{.Summary.PromptText}}</pre>{{else}}<p class="muted small">No prompt snapshot stored for this run.</p>{{end}}
</details>
<h2>Cases</h2>
<table>
  <thead><tr><th>Case</th><th>Pass</th><th>Score</th><th>Est. Cost</th>{{if .Judged}}<th>Judge Cost</th>{{end}}<th>Tokens</th><th>Turns</th><th>Tool Calls</th><th>Avg Wall</th><th>Summary</th></tr></thead>
  <tbody>
  {{range .Cases}}
  <tr>
    <td><strong>{{.CaseID}}</strong></td>
    <td>{{.Passes}}/{{.ValidTrials}}</td>
    <td>{{printf "%.1f" .MeanScore}}</td>
    <td>{{money .TotalCostUSD}}{{inclJudge .CostIncludesJudge}}</td>
    {{if $.Judged}}<td>{{judgeCost $.Summary.Role .Cost}}</td>{{end}}
    <td>{{tok .TotalTokens}} <span class="muted small">({{tok .InputTokens}}/{{tok .OutputTokens}})</span></td>
    <td>{{count .Turns}}</td>
    <td>{{count .ToolCalls}}</td>
    <td>{{sec .AvgWallMS}}</td>
    <td class="muted">{{.Summary}}</td>
  </tr>
  {{end}}
  </tbody>
</table>
<h2>Trials</h2>
{{range $trial := .Trials}}
<details{{if eq .TrialNum 1}} id="case-{{.CaseID}}"{{end}}>
  <summary>{{.CaseID}} #{{.TrialNum}} — {{if .InfraError}}<span class="badge warn">INFRA</span>{{else if .Passed}}<span class="badge ok">PASS</span>{{else}}<span class="badge bad">FAIL</span>{{end}} score {{printf "%.1f" .Score}} · {{money .CostUSD}}{{inclJudge .CostIncludesJudge}}{{if $.Judged}} · judge {{judgeCost $.Summary.Role .Cost}}{{end}} · {{sec .WallMS}} · {{tok .InputTokens}} in / {{tok .OutputTokens}} out</summary>
  {{with .Verdict}}<h4>Judge verdict <span class="small">({{judgeName $.Summary.Run}})</span></h4>
  <dl class="verdict">
    <dt>Found</dt><dd>{{if .Found}}{{template "defects" .Found}}{{else if .Missed}}none{{else}}no defects to find{{end}}</dd>
    <dt>Missed</dt><dd>{{template "defects" .Missed}}</dd>
    <dt>False positives</dt><dd>{{range .FalsePositives}}<div>{{.}}</div>{{else}}none{{end}}</dd>
    <dt>Summary</dt><dd>{{$trial.Summary}}</dd>
  </dl>{{else}}{{if .Summary}}<p>{{.Summary}}</p>{{end}}{{end}}
  {{if .Error}}<pre>{{.Error}}</pre>{{end}}
  <p class="muted small">{{activity .Totals}}</p>
  {{with .Calls}}<details class="calls"><summary>Tool calls ({{len .}})</summary>
  {{range $i, $call := .}}<details><summary>{{inc $i}}. {{.Name}} <span class="muted small">{{callTime .MS}} · {{truncate .Input 100}}</span></summary>
    <h4>Input</h4><pre>{{.Input}}</pre>
    <h4>Output</h4>{{if .Output}}<pre>{{.Output}}</pre>{{else}}<p class="muted small">none</p>{{end}}
  </details>
  {{end}}</details>{{end}}
  {{if .Output}}<h4>Output</h4><pre>{{.Output}}</pre>{{end}}
  {{if .DiffPatch}}<h4>Patch</h4><pre>{{.DiffPatch}}</pre>{{end}}
  {{if .VerifyLog}}<h4>Verify Log</h4><pre>{{.VerifyLog}}</pre>{{end}}
</details>
{{end}}
<script>
const linked = document.getElementById(decodeURIComponent(location.hash.slice(1)));
if (linked) { linked.open = true; linked.scrollIntoView(); }
</script>
</body></html>`))

var diffTmpl = template.Must(template.New("diff").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Compare Runs — flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <h1>Compare Runs <span class="muted small">{{.Kind}} cases</span></h1>
  <nav>
    <a href="{{home .Kind}}">← All Runs</a>
    {{range .Roles}}
    <a href="/diff?kind={{$.Kind}}&role={{.}}{{if $.LaunchID}}&launch={{$.LaunchID}}{{end}}" class="{{if eq $.Role .}}active{{end}}">{{.}}</a>
    {{end}}
  </nav>
</header>
{{if .Error}}{{else if lt (len .RoleRuns) 2}}
  <p class="muted">Need at least 2 <strong>{{.Kind}} {{.Role}}</strong> runs to compare (currently {{len .RoleRuns}}). Run another model or effort to compare side by side.</p>
{{else}}
<form class="picker" method="get" action="/diff">
  <input type="hidden" name="kind" value="{{.Kind}}">
  <input type="hidden" name="role" value="{{.Role}}">
  <label>Base ({{.Role}})
    <select name="base" onchange="this.form.submit()">
      {{if not .BaseID}}<option value="" selected>Pick a run</option>{{end}}
      {{range .RoleRuns}}
      <option value="{{.ID}}" {{if eq .ID $.BaseID}}selected{{end}}>{{.Model}} ({{.Effort}}) · {{if .FlowRole}}flow:{{.FlowRole}}{{else}}basic{{end}} · {{.Passes}}/{{.ValidTrials}} · {{printf "%.1f" .MeanScore}} · {{money .TotalCostUSD}}{{inclJudge .CostIncludesJudge}} · {{sec .AvgWallMS}} [{{.StartedAt.Format "Jan 02 15:04"}}]</option>
      {{end}}
    </select>
  </label>
  <label>Candidate ({{.Role}})
    <select name="cand" onchange="this.form.submit()">
      {{if not .CandID}}<option value="" selected>Pick a run</option>{{end}}
      {{range .RoleRuns}}
      <option value="{{.ID}}" {{if eq .ID $.CandID}}selected{{end}}>{{.Model}} ({{.Effort}}) · {{if .FlowRole}}flow:{{.FlowRole}}{{else}}basic{{end}} · {{.Passes}}/{{.ValidTrials}} · {{printf "%.1f" .MeanScore}} · {{money .TotalCostUSD}}{{inclJudge .CostIncludesJudge}} · {{sec .AvgWallMS}} [{{.StartedAt.Format "Jan 02 15:04"}}]</option>
      {{end}}
    </select>
  </label>
  {{if and .BaseID .CandID}}<a class="btn" href="/diff?role={{.Role}}&base={{.CandID}}&cand={{.BaseID}}" title="Swap Base and Candidate">⇄ Swap</a>{{end}}
</form>
{{end}}
{{if .Error}}<p class="badge bad">{{.Error}}</p>{{end}}
{{with .Diff}}
<div class="cards">
  <div class="card">
    <div class="label">Verdict</div>
    <div class="value">{{if eq .Verdict "improved"}}<span class="good">IMPROVED</span>{{else if eq .Verdict "regressed"}}<span class="bad">REGRESSED</span>{{else if eq .Verdict "same"}}SAME{{else}}<span class="neutral">{{upper .Verdict}}</span>{{end}}</div>
    <div class="sub">{{len .Cases}} shared cases</div>
  </div>
  <div class="card">
    <div class="label">Score Δ</div>
    <div class="value {{scoreClass .ScoreDelta}}">{{signedScore .ScoreDelta}}</div>
    <div class="sub">{{printf "%.1f" .Base.MeanScore}} → {{printf "%.1f" .Cand.MeanScore}}</div>
  </div>
  <div class="card">
    <div class="label">Pass Rate Δ</div>
    <div class="value {{scoreClass .PassRateDelta}}">{{signedPct .PassRateDelta}}</div>
    <div class="sub">{{.Base.Passes}}/{{.Base.ValidTrials}} → {{.Cand.Passes}}/{{.Cand.ValidTrials}}</div>
  </div>
  <div class="card">
    <div class="label">Est. Cost Δ{{inclJudge .CostIncludesJudge}}</div>
    <div class="value {{lowerBetterClass .CostDeltaUSD}}">{{signedMoney .CostDeltaUSD}}</div>
    <div class="sub">{{runCosts .Base .Cand}}</div>
  </div>
  <div class="card">
    <div class="label">Tokens Δ</div>
    <div class="value {{tokDeltaClass .TokensDelta}}">{{signedTok .TokensDelta}}</div>
    <div class="sub">{{tok .Base.TotalTokens}} → {{tok .Cand.TotalTokens}}</div>
  </div>
  <div class="card">
    <div class="label">Avg Wall Δ</div>
    <div class="value {{wallDeltaClass .WallMSDelta}}">{{signedSec .WallMSDelta}}</div>
    <div class="sub">{{sec .Base.AvgWallMS}} → {{sec .Cand.AvgWallMS}}</div>
  </div>
</div>
{{if .OnlyInBase}}<p class="muted small">Only in base: {{range $i, $c := .OnlyInBase}}{{if $i}}, {{end}}{{$c}}{{end}}</p>{{end}}
{{if .OnlyInCand}}<p class="muted small">Only in candidate: {{range $i, $c := .OnlyInCand}}{{if $i}}, {{end}}{{$c}}{{end}}</p>{{end}}
<div class="small muted" style="margin:8px 0">
  <strong>Base:</strong> {{if .Base.FlowRole}}<span class="badge flow">flow: {{.Base.FlowRole}}</span>{{else}}<span class="badge role">basic</span>{{end}} <a href="/runs/{{.Base.ID}}"><code>{{or .Base.PromptName "—"}}</code> ({{shortHash .Base.PromptHash}})</a>
  &nbsp;→&nbsp;
  <strong>Candidate:</strong> {{if .Cand.FlowRole}}<span class="badge flow">flow: {{.Cand.FlowRole}}</span>{{else}}<span class="badge role">basic</span>{{end}} <a href="/runs/{{.Cand.ID}}"><code>{{or .Cand.PromptName "—"}}</code> ({{shortHash .Cand.PromptHash}})</a>
</div>
<table>
  <thead>
    <tr><th>Case</th><th>Status</th><th>Base ({{.Base.Model}})</th><th>Candidate ({{.Cand.Model}})</th><th>Δ Score</th><th>Δ Tokens</th><th>Δ Wall</th><th>Δ Cost</th></tr>
  </thead>
  <tbody>
  {{range .Cases}}
  <tr class="{{.Status}}">
    <td><strong>{{.CaseID}}</strong></td>
    <td><span class="badge {{if eq .Status "improved"}}ok{{else if eq .Status "regressed"}}bad{{else if eq .Status "infra"}}warn{{else}}role{{end}}">{{.Status}}</span></td>
    <td>{{printf "%.1f" .BaseScore}} <span class="muted small">({{.BasePasses}}/{{.BaseValid}} · {{tok .BaseTokens}} · {{sec .BaseAvgWallMS}} · {{money .BaseCostUSD}}{{inclJudge .CostIncludesJudge}})</span></td>
    <td>{{printf "%.1f" .CandScore}} <span class="muted small">({{.CandPasses}}/{{.CandValid}} · {{tok .CandTokens}} · {{sec .CandAvgWallMS}} · {{money .CandCostUSD}}{{inclJudge .CostIncludesJudge}})</span></td>
    <td class="{{scoreClass .ScoreDelta}}">{{signedScore .ScoreDelta}}</td>
    <td class="{{tokDeltaClass .TokensDelta}}">{{signedTok .TokensDelta}}</td>
    <td class="{{wallDeltaClass .WallMSDelta}}">{{signedSec .WallMSDelta}}</td>
    <td class="{{lowerBetterClass .CostDeltaUSD}}">{{signedMoney .CostDeltaUSD}}{{inclJudge .CostIncludesJudge}}</td>
  </tr>
  {{end}}
  </tbody>
</table>
<h2>Side-by-Side Case Details</h2>
{{range .Cases}}
<details {{if ne .Status "same"}}open{{end}}>
  <summary>{{.CaseID}} — <span class="badge {{if eq .Status "improved"}}ok{{else if eq .Status "regressed"}}bad{{else if eq .Status "infra"}}warn{{else}}role{{end}}">{{.Status}}</span> · {{printf "%.1f" .BaseScore}} → {{printf "%.1f" .CandScore}} · {{signedSec .WallMSDelta}} · {{signedMoney .CostDeltaUSD}}{{inclJudge .CostIncludesJudge}}</summary>
  <div class="grid2">
    <div>
      <h4>Base: {{$.Diff.Base.Model}} ({{$.Diff.Base.Effort}})</h4>
      {{range .BaseTrials}}
      <div class="small muted">#{{.TrialNum}} {{if .InfraError}}<span class="badge warn">INFRA</span>{{else if .Passed}}<span class="badge ok">PASS</span>{{else}}<span class="badge bad">FAIL</span>{{end}} · {{printf "%.1f" .Score}} · {{sec .WallMS}} · {{money .CostUSD}}{{inclJudge .CostIncludesJudge}} · {{tok .InputTokens}} in / {{tok .OutputTokens}} out</div>
      {{if .Summary}}<p class="small">{{.Summary}}</p>{{end}}
      {{if .Error}}<pre>{{.Error}}</pre>{{end}}
      {{if .Output}}<pre>{{.Output}}</pre>{{end}}
      {{if .DiffPatch}}<pre>{{.DiffPatch}}</pre>{{end}}
      {{end}}
    </div>
    <div>
      <h4>Candidate: {{$.Diff.Cand.Model}} ({{$.Diff.Cand.Effort}})</h4>
      {{range .CandTrials}}
      <div class="small muted">#{{.TrialNum}} {{if .InfraError}}<span class="badge warn">INFRA</span>{{else if .Passed}}<span class="badge ok">PASS</span>{{else}}<span class="badge bad">FAIL</span>{{end}} · {{printf "%.1f" .Score}} · {{sec .WallMS}} · {{money .CostUSD}}{{inclJudge .CostIncludesJudge}} · {{tok .InputTokens}} in / {{tok .OutputTokens}} out</div>
      {{if .Summary}}<p class="small">{{.Summary}}</p>{{end}}
      {{if .Error}}<pre>{{.Error}}</pre>{{end}}
      {{if .Output}}<pre>{{.Output}}</pre>{{end}}
      {{if .DiffPatch}}<pre>{{.DiffPatch}}</pre>{{end}}
      {{end}}
    </div>
  </div>
</details>
{{end}}
{{end}}
</body></html>`))
