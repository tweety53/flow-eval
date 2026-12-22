package report

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/tweety53/flow-eval/internal/store"
)

// NewHandler returns an HTTP handler serving the local SQLite-backed eval dashboard,
// run detail pages, side-by-side diff view, and JSON API endpoints.
func NewHandler(st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		role := r.URL.Query().Get("role")
		runs, err := st.ListRuns(r.Context(), role, 200)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderHTML(w, indexTmpl, struct {
			Role string
			Runs []store.RunSummary
		}{role, runs})
	})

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
		renderHTML(w, runTmpl, detail)
	})

	mux.HandleFunc("GET /diff", func(w http.ResponseWriter, r *http.Request) {
		baseID := strings.TrimSpace(r.URL.Query().Get("base"))
		candID := strings.TrimSpace(r.URL.Query().Get("cand"))
		runs, err := st.ListRuns(r.Context(), "", 200)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		data := struct {
			Runs   []store.RunSummary
			BaseID string
			CandID string
			Diff   *store.RunDiff
			Error  string
		}{Runs: runs, BaseID: baseID, CandID: candID}
		if baseID != "" && candID != "" {
			d, err := st.DiffRuns(r.Context(), baseID, candID, store.DefaultDiffMargin)
			if err != nil {
				data.Error = err.Error()
			} else {
				data.Diff = &d
			}
		}
		renderHTML(w, diffTmpl, data)
	})

	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) {
		runs, err := st.ListRuns(r.Context(), r.URL.Query().Get("role"), 200)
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
	"pct":   func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) },
	"sec":   func(ms int64) string { return fmt.Sprintf("%.1fs", float64(ms)/1000) },
	"money": func(v float64) string { return fmt.Sprintf("$%.4f", v) },
	"signedScore": func(v float64) string {
		return fmt.Sprintf("%+.1f", v)
	},
	"signedPct": func(v float64) string {
		return fmt.Sprintf("%+.0f%%", v*100)
	},
	"signedMoney": signedMoney,
	"signedSec": func(ms int64) string {
		return fmt.Sprintf("%+.1fs", float64(ms)/1000)
	},
}

const baseCSS = `
:root {
  --bg: #ffffff; --fg: #111827; --muted: #6b7280; --border: #e5e7eb; --panel: #f9fafb;
  --ok-bg: #ecfdf5; --ok-fg: #065f46; --bad-bg: #fef2f2; --bad-fg: #991b1b;
  --warn-bg: #fffbeb; --warn-fg: #92400e; --accent: #2563eb;
}
@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0f1115; --fg: #f3f4f6; --muted: #9ca3af; --border: #262a33; --panel: #171a21;
    --ok-bg: #064e3b; --ok-fg: #a7f3d0; --bad-bg: #7f1d1d; --bad-fg: #fecaca;
    --warn-bg: #78350f; --warn-fg: #fde68a; --accent: #60a5fa;
  }
}
* { box-sizing: border-box; }
body { margin: 0 auto; max-width: 1120px; padding: 24px 20px; background: var(--bg); color: var(--fg);
  font: 14px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
header { display: flex; justify-content: space-between; align-items: center; margin-bottom: 20px; border-bottom: 1px solid var(--border); padding-bottom: 12px; }
nav a { margin-right: 14px; text-decoration: none; color: var(--accent); font-weight: 500; }
h1 { font-size: 20px; margin: 0; }
h2 { font-size: 16px; margin: 24px 0 10px; }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); gap: 12px; margin: 16px 0; }
.card { background: var(--panel); border: 1px solid var(--border); border-radius: 8px; padding: 12px 14px; }
.card .label { font-size: 12px; color: var(--muted); }
.card .value { font-size: 22px; font-weight: 600; margin-top: 2px; }
table { width: 100%; border-collapse: collapse; margin-top: 8px; }
th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid var(--border); }
th { font-size: 12px; text-transform: uppercase; letter-spacing: .03em; color: var(--muted); }
tr.improved { background: var(--ok-bg); color: var(--ok-fg); }
tr.regressed { background: var(--bad-bg); color: var(--bad-fg); }
.badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 12px; font-weight: 600; }
.badge.ok { background: var(--ok-bg); color: var(--ok-fg); }
.badge.bad { background: var(--bad-bg); color: var(--bad-fg); }
.badge.warn { background: var(--warn-bg); color: var(--warn-fg); }
.badge.base { background: var(--panel); border: 1px solid var(--border); }
.grid2 { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
pre { background: var(--panel); border: 1px solid var(--border); border-radius: 6px; padding: 10px; overflow-x: auto; max-height: 360px; font-size: 12px; }
form.picker { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; background: var(--panel); padding: 12px; border-radius: 8px; border: 1px solid var(--border); }
select, button { padding: 6px 10px; border-radius: 6px; border: 1px solid var(--border); background: var(--bg); color: var(--fg); }
button { background: var(--accent); color: #fff; border: none; cursor: pointer; font-weight: 600; }
.muted { color: var(--muted); }
a { color: var(--accent); }
details { margin: 8px 0; border: 1px solid var(--border); border-radius: 6px; padding: 8px 12px; }
summary { cursor: pointer; font-weight: 500; }
`

var indexTmpl = template.Must(template.New("index").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <h1>flow-eval</h1>
  <nav>
    <a href="/">All Runs</a>
    <a href="/?role=impl">impl</a>
    <a href="/?role=review">review</a>
    <a href="/?role=visual">visual</a>
    <a href="/diff">Diff Runs</a>
  </nav>
</header>
{{if not .Runs}}
<p class="muted">No runs recorded yet. Run <code>flow-eval run ...</code> to populate the database.</p>
{{else}}
<table>
  <thead><tr><th>Run</th><th>Role</th><th>Model</th><th>Pass</th><th>Score</th><th>Cost</th><th>Avg Wall</th><th></th></tr></thead>
  <tbody>
  {{range .Runs}}
  <tr>
    <td><a href="/runs/{{.ID}}">{{.ID}}</a> {{if .IsBaseline}}<span class="badge base">★ baseline</span>{{end}}</td>
    <td>{{.Role}}</td>
    <td>{{.Model}} <span class="muted">({{.Effort}})</span></td>
    <td>{{.Passes}}/{{.ValidTrials}} ({{pct .PassRate}})</td>
    <td><strong>{{printf "%.1f" .MeanScore}}</strong></td>
    <td>{{money .TotalCostUSD}}</td>
    <td>{{sec .AvgWallMS}}</td>
    <td><a href="/diff?cand={{.ID}}">diff →</a></td>
  </tr>
  {{end}}
  </tbody>
</table>
{{end}}
</body></html>`))

var runTmpl = template.Must(template.New("run").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>{{.Summary.ID}} — flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <h1>{{.Summary.ID}} {{if .Summary.IsBaseline}}<span class="badge base">★ baseline</span>{{end}}</h1>
  <nav><a href="/">← Runs</a><a href="/diff?cand={{.Summary.ID}}">Diff this run</a></nav>
</header>
<div class="cards">
  <div class="card"><div class="label">Role / Model</div><div class="value">{{.Summary.Role}} · {{.Summary.Model}}</div></div>
  <div class="card"><div class="label">Pass Rate</div><div class="value">{{.Summary.Passes}}/{{.Summary.ValidTrials}} ({{pct .Summary.PassRate}})</div></div>
  <div class="card"><div class="label">Mean Score</div><div class="value">{{printf "%.1f" .Summary.MeanScore}}</div></div>
  <div class="card"><div class="label">Total Cost</div><div class="value">{{money .Summary.TotalCostUSD}}</div></div>
  <div class="card"><div class="label">Avg Wall</div><div class="value">{{sec .Summary.AvgWallMS}}</div></div>
</div>
<h2>Cases</h2>
<table>
  <thead><tr><th>Case</th><th>Pass</th><th>Score</th><th>Cost</th><th>Avg Wall</th><th>Summary</th></tr></thead>
  <tbody>
  {{range .Cases}}
  <tr>
    <td><strong>{{.CaseID}}</strong></td>
    <td>{{.Passes}}/{{.ValidTrials}}</td>
    <td>{{printf "%.1f" .MeanScore}}</td>
    <td>{{money .TotalCostUSD}}</td>
    <td>{{sec .AvgWallMS}}</td>
    <td class="muted">{{.Summary}}</td>
  </tr>
  {{end}}
  </tbody>
</table>
<h2>Trials</h2>
{{range .Trials}}
<details>
  <summary>{{.CaseID}} #{{.TrialNum}} — {{if .InfraError}}<span class="badge warn">INFRA</span>{{else if .Passed}}<span class="badge ok">PASS</span>{{else}}<span class="badge bad">FAIL</span>{{end}} score {{printf "%.1f" .Score}} · {{money .CostUSD}} · {{sec .WallMS}}</summary>
  {{if .Summary}}<p>{{.Summary}}</p>{{end}}
  {{if .Error}}<pre>{{.Error}}</pre>{{end}}
  {{if .Output}}<h4>Output</h4><pre>{{.Output}}</pre>{{end}}
  {{if .DiffPatch}}<h4>Patch</h4><pre>{{.DiffPatch}}</pre>{{end}}
  {{if .VerifyLog}}<h4>Verify Log</h4><pre>{{.VerifyLog}}</pre>{{end}}
</details>
{{end}}
</body></html>`))

var diffTmpl = template.Must(template.New("diff").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Diff — flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <h1>Compare Runs</h1>
  <nav><a href="/">← Runs</a></nav>
</header>
<form class="picker" method="get" action="/diff">
  <label>Base:
    <select name="base">
      <option value="">-- select base --</option>
      {{range .Runs}}<option value="{{.ID}}" {{if eq .ID $.BaseID}}selected{{end}}>{{.Role}} · {{.ID}} ({{.Model}}/{{.Effort}})</option>{{end}}
    </select>
  </label>
  <label>Candidate:
    <select name="cand">
      <option value="">-- select candidate --</option>
      {{range .Runs}}<option value="{{.ID}}" {{if eq .ID $.CandID}}selected{{end}}>{{.Role}} · {{.ID}} ({{.Model}}/{{.Effort}})</option>{{end}}
    </select>
  </label>
  <button type="submit">Compare</button>
</form>
{{if .Error}}<p class="badge bad">{{.Error}}</p>{{end}}
{{with .Diff}}
<div class="cards">
  <div class="card"><div class="label">Verdict</div><div class="value">{{.Verdict}}</div></div>
  <div class="card"><div class="label">Score Δ</div><div class="value">{{signedScore .ScoreDelta}}</div></div>
  <div class="card"><div class="label">Pass Rate Δ</div><div class="value">{{signedPct .PassRateDelta}}</div></div>
  <div class="card"><div class="label">Cost Δ</div><div class="value">{{signedMoney .CostDeltaUSD}}</div></div>
  <div class="card"><div class="label">Avg Wall Δ</div><div class="value">{{signedSec .WallMSDelta}}</div></div>
</div>
  {{if .OnlyInBase}}<p class="muted">Only in base: {{range $i, $c := .OnlyInBase}}{{if $i}}, {{end}}{{$c}}{{end}}</p>{{end}}
  {{if .OnlyInCand}}<p class="muted">Only in candidate: {{range $i, $c := .OnlyInCand}}{{if $i}}, {{end}}{{$c}}{{end}}</p>{{end}}
<table>
  <thead><tr><th>Status</th><th>Case</th><th>Base</th><th>Candidate</th><th>Δ Score</th><th>Δ Cost</th></tr></thead>
  <tbody>
  {{range .Cases}}
  <tr class="{{.Status}}">
    <td><strong>{{.Status}}</strong></td>
    <td>{{.CaseID}}</td>
    <td>{{printf "%.1f" .BaseScore}} ({{.BasePasses}}/{{.BaseValid}})</td>
    <td>{{printf "%.1f" .CandScore}} ({{.CandPasses}}/{{.CandValid}})</td>
    <td>{{signedScore .ScoreDelta}}</td>
    <td>{{signedMoney .CostDeltaUSD}}</td>
  </tr>
  {{end}}
  </tbody>
</table>
<h2>Side-by-Side Case Details</h2>
{{range .Cases}}
<details {{if ne .Status "same"}}open{{end}}>
  <summary>{{.CaseID}} — <strong>{{.Status}}</strong> ({{printf "%.1f" .BaseScore}} → {{printf "%.1f" .CandScore}})</summary>
  <div class="grid2">
    <div>
      <h4>Base ({{$.BaseID}})</h4>
      <p class="muted">{{or .BaseSummary "—"}}</p>
      {{range .BaseTrials}}<pre>#{{.TrialNum}} ({{if .InfraError}}INFRA{{else if .Passed}}PASS{{else}}FAIL{{end}} {{printf "%.1f" .Score}}): {{or .Summary .Error .Output}}</pre>{{end}}
    </div>
    <div>
      <h4>Candidate ({{$.CandID}})</h4>
      <p class="muted">{{or .CandSummary "—"}}</p>
      {{range .CandTrials}}<pre>#{{.TrialNum}} ({{if .InfraError}}INFRA{{else if .Passed}}PASS{{else}}FAIL{{end}} {{printf "%.1f" .Score}}): {{or .Summary .Error .Output}}</pre>{{end}}
    </div>
  </div>
</details>
{{end}}
{{end}}
</body></html>`))
