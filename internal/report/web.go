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
		baselines := map[string]string{}
		var baselineRuns, otherRuns []store.RunSummary
		basicPair := map[string]string{} // flow run ID -> matching basic run ID (same role+model, else same role)
		flowPair := map[string]string{}  // basic run ID -> matching flow run ID (same role+model, else same role)
		for _, rn := range runs {
			if rn.IsBaseline {
				baselines[rn.Role] = rn.ID
				baselineRuns = append(baselineRuns, rn)
			} else {
				otherRuns = append(otherRuns, rn)
			}
		}
		for _, rn := range runs {
			if rn.FlowRole != "" {
				basicPair[rn.ID] = findCounterpart(runs, rn, false)
			} else {
				flowPair[rn.ID] = findCounterpart(runs, rn, true)
			}
		}
		renderHTML(w, indexTmpl, struct {
			Role         string
			Runs         []store.RunSummary
			BaselineRuns []store.RunSummary
			OtherRuns    []store.RunSummary
			Baselines    map[string]string
			BasicPair    map[string]string
			FlowPair     map[string]string
		}{role, runs, baselineRuns, otherRuns, baselines, basicPair, flowPair})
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
		baseID, _ := st.GetBaseline(r.Context(), detail.Summary.Role)
		renderHTML(w, runTmpl, struct {
			store.RunDetail
			RoleBaseline string
		}{detail, baseID})
	})

	mux.HandleFunc("GET /diff", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		roleFilter := strings.TrimSpace(r.URL.Query().Get("role"))
		baseID := strings.TrimSpace(r.URL.Query().Get("base"))
		candID := strings.TrimSpace(r.URL.Query().Get("cand"))

		allRuns, err := st.ListRuns(ctx, "", 200)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// Auto-resolve role and baseline when partial/empty params are passed.
		if candID != "" && baseID == "" {
			if det, err := st.GetRun(ctx, candID); err == nil {
				roleFilter = det.Summary.Role
				if b, err := st.GetBaseline(ctx, roleFilter); err == nil && b != candID {
					baseID = b
				}
			}
		}
		if roleFilter == "" && candID != "" {
			if det, err := st.GetRun(ctx, candID); err == nil {
				roleFilter = det.Summary.Role
			}
		}
		if roleFilter == "" && baseID != "" {
			if det, err := st.GetRun(ctx, baseID); err == nil {
				roleFilter = det.Summary.Role
			}
		}

		// Group runs by role to auto-pick a sensible pair when landing on /diff directly.
		byRole := map[string][]store.RunSummary{}
		for _, rn := range allRuns {
			byRole[rn.Role] = append(byRole[rn.Role], rn)
		}
		if roleFilter == "" {
			for _, candidateRole := range []string{"review", "impl", "visual"} {
				if len(byRole[candidateRole]) >= 2 {
					roleFilter = candidateRole
					break
				}
			}
			if roleFilter == "" && len(allRuns) > 0 {
				roleFilter = allRuns[0].Role
			}
		}
		roleRuns := byRole[roleFilter]
		if baseID == "" && candID == "" && len(roleRuns) >= 2 {
			// Default: baseline (or older run) vs newest candidate.
			candID = roleRuns[0].ID
			if b, err := st.GetBaseline(ctx, roleFilter); err == nil && b != candID {
				baseID = b
			} else {
				baseID = roleRuns[1].ID
			}
		}

		data := struct {
			Role     string
			RoleRuns []store.RunSummary
			BaseID   string
			CandID   string
			Diff     *store.RunDiff
			Error    string
		}{Role: roleFilter, RoleRuns: roleRuns, BaseID: baseID, CandID: candID}

		if baseID != "" && candID != "" {
			d, err := st.DiffRuns(ctx, baseID, candID, store.DefaultDiffMargin)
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

func findCounterpart(runs []store.RunSummary, target store.RunSummary, wantFlow bool) string {
	// Prefer same role + same model first; fall back to same role.
	fallback := ""
	for _, r := range runs {
		if r.ID == target.ID || r.Role != target.Role {
			continue
		}
		isFlow := r.FlowRole != ""
		if isFlow != wantFlow {
			continue
		}
		if r.Model == target.Model {
			return r.ID
		}
		if fallback == "" {
			fallback = r.ID
		}
	}
	return fallback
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
	"pct":       func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) },
	"sec":       func(ms int64) string { return fmt.Sprintf("%.1fs", float64(ms)/1000) },
	"money":     func(v float64) string { return fmt.Sprintf("$%.4f", v) },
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
.badge.base { background: var(--accent-soft); color: var(--accent); }
.badge.flow { background: #ede9fe; color: #5b21b6; }
@media (prefers-color-scheme: dark) { .badge.flow { background: #3b0764; color: #ddd6fe; } }
.badge.role { background: var(--panel); border: 1px solid var(--border); color: var(--muted); }
.btn { display: inline-block; padding: 5px 10px; border-radius: 6px; border: 1px solid var(--border); background: var(--panel); color: var(--fg); text-decoration: none; font-size: 12px; font-weight: 600; cursor: pointer; }
.btn:hover { border-color: var(--accent); color: var(--accent); }
.btn.primary { background: var(--accent); color: #fff; border-color: var(--accent); }
.btn.primary:disabled { opacity: .45; cursor: not-allowed; }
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
`

var indexTmpl = template.Must(template.New("index").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <h1>flow-eval</h1>
  <nav>
    <a href="/" class="{{if eq .Role ""}}active{{end}}">All</a>
    <a href="/?role=impl" class="{{if eq .Role "impl"}}active{{end}}">impl</a>
    <a href="/?role=review" class="{{if eq .Role "review"}}active{{end}}">review</a>
    <a href="/?role=visual" class="{{if eq .Role "visual"}}active{{end}}">visual</a>
    <a href="/diff">Compare Runs</a>
  </nav>
</header>
{{if not .Runs}}
<p class="muted">No runs recorded yet. Run <code>flow-eval run ...</code> to populate the database.</p>
{{else}}
<div class="toolbar">
  <span id="pickHint" class="muted small">Check any 2 runs of the same role to compare side-by-side, or click <strong>vs basic</strong> / <strong>vs baseline</strong>.</span>
  <button id="compareBtn" class="btn primary" disabled>Compare selected (0/2)</button>
</div>
{{if .BaselineRuns}}
<h2>Baselines</h2>
<table>
  <thead>
    <tr><th style="width:28px"></th><th>Model / Prompt</th><th>Role</th><th>Pass</th><th>Score</th><th>Est. Cost</th><th>Tokens</th><th>Avg Wall</th><th>Compare</th></tr>
  </thead>
  <tbody>
  {{range .BaselineRuns}}
  {{$basic := index $.BasicPair .ID}}
  {{$flow := index $.FlowPair .ID}}
  <tr class="run-row" data-role="{{.Role}}" data-id="{{.ID}}">
    <td><input type="checkbox" class="pick" data-id="{{.ID}}" data-role="{{.Role}}" data-ts="{{.StartedAt.UnixNano}}"></td>
    <td>
      <a href="/runs/{{.ID}}"><strong>{{.Model}}</strong></a>
      <span class="muted small">({{.Effort}})</span>
      {{if .FlowRole}}<span class="badge flow">flow: {{.FlowRole}}</span>{{else}}<span class="badge role">basic</span>{{end}}
      <span class="badge base">★ baseline</span>
      <div class="muted small">{{.StartedAt.Format "Jan 02 15:04"}} · {{.Harness}}{{if .PromptName}} · {{.PromptName}} ({{shortHash .PromptHash}}){{end}}</div>
    </td>
    <td><span class="badge role">{{.Role}}</span></td>
    <td>{{.Passes}}/{{.ValidTrials}} <span class="muted small">({{pct .PassRate}})</span></td>
    <td><strong>{{printf "%.1f" .MeanScore}}</strong></td>
    <td>{{money .TotalCostUSD}}</td>
    <td><strong>{{tok .TotalTokens}}</strong><div class="muted small">{{tok .TotalInputTokens}} in · {{tok .TotalOutputTokens}} out</div></td>
    <td>{{sec .AvgWallMS}}</td>
    <td style="white-space:nowrap">
      {{if $basic}}<a class="btn primary" href="/diff?role={{.Role}}&base={{$basic}}&cand={{.ID}}">vs basic</a>
      {{else if $flow}}<a class="btn primary" href="/diff?role={{.Role}}&base={{.ID}}&cand={{$flow}}">vs flow</a>
      {{else}}<a class="btn" href="/diff?role={{.Role}}&cand={{.ID}}">diff</a>{{end}}
    </td>
  </tr>
  {{end}}
  </tbody>
</table>
{{end}}
{{if .OtherRuns}}
<h2>Runs</h2>
<table>
  <thead>
    <tr><th style="width:28px"></th><th>Model / Prompt</th><th>Role</th><th>Pass</th><th>Score</th><th>Est. Cost</th><th>Tokens</th><th>Avg Wall</th><th>Compare</th></tr>
  </thead>
  <tbody>
  {{range .OtherRuns}}
  {{$base := index $.Baselines .Role}}
  {{$basic := index $.BasicPair .ID}}
  {{$flow := index $.FlowPair .ID}}
  <tr class="run-row" data-role="{{.Role}}" data-id="{{.ID}}">
    <td><input type="checkbox" class="pick" data-id="{{.ID}}" data-role="{{.Role}}" data-ts="{{.StartedAt.UnixNano}}"></td>
    <td>
      <a href="/runs/{{.ID}}"><strong>{{.Model}}</strong></a>
      <span class="muted small">({{.Effort}})</span>
      {{if .FlowRole}}<span class="badge flow">flow: {{.FlowRole}}</span>{{else}}<span class="badge role">basic</span>{{end}}
      <div class="muted small">{{.StartedAt.Format "Jan 02 15:04"}} · {{.Harness}}{{if .PromptName}} · {{.PromptName}} ({{shortHash .PromptHash}}){{end}}</div>
    </td>
    <td><span class="badge role">{{.Role}}</span></td>
    <td>{{.Passes}}/{{.ValidTrials}} <span class="muted small">({{pct .PassRate}})</span></td>
    <td><strong>{{printf "%.1f" .MeanScore}}</strong></td>
    <td>{{money .TotalCostUSD}}</td>
    <td><strong>{{tok .TotalTokens}}</strong><div class="muted small">{{tok .TotalInputTokens}} in · {{tok .TotalOutputTokens}} out</div></td>
    <td>{{sec .AvgWallMS}}</td>
    <td style="white-space:nowrap">
      {{if $basic}}
        <a class="btn primary" href="/diff?role={{.Role}}&base={{$basic}}&cand={{.ID}}">vs basic</a>
      {{else if $flow}}
        <a class="btn primary" href="/diff?role={{.Role}}&base={{.ID}}&cand={{$flow}}">vs flow</a>
      {{end}}
      {{if and $base (ne $base .ID)}}
        <a class="btn" href="/diff?role={{.Role}}&base={{$base}}&cand={{.ID}}">vs baseline</a>
      {{else if and (not $basic) (not $flow)}}
        <a class="btn" href="/diff?role={{.Role}}&cand={{.ID}}">diff</a>
      {{end}}
    </td>
  </tr>
  {{end}}
  </tbody>
</table>
{{end}}
<script>
const boxes = [...document.querySelectorAll('.pick')];
const btn = document.getElementById('compareBtn');
const hint = document.getElementById('pickHint');
function sync() {
  const checked = boxes.filter(b => b.checked);
  const role = checked.length ? checked[0].dataset.role : '';
  boxes.forEach(b => {
    const row = b.closest('tr');
    const otherRole = Boolean(role && b.dataset.role !== role);
    const full = checked.length >= 2 && !b.checked;
    b.disabled = otherRole || full;
    if (row) {
      row.classList.toggle('selected', b.checked);
      row.classList.toggle('dimmed', otherRole);
    }
  });
  btn.disabled = checked.length !== 2;
  btn.textContent = checked.length === 2 ? 'Compare 2 selected →' : 'Compare selected (' + checked.length + '/2)';
  if (checked.length === 1) {
    hint.textContent = 'Select one more ' + role + ' run to compare (other roles disabled).';
  } else {
    hint.innerHTML = 'Check any 2 runs of the same role to compare side-by-side, or click <strong>vs basic</strong> / <strong>vs baseline</strong>.';
  }
}
boxes.forEach(b => b.addEventListener('change', sync));
btn.addEventListener('click', () => {
  const checked = boxes.filter(x => x.checked).sort((a, b) => Number(a.dataset.ts) - Number(b.dataset.ts));
  if (checked.length !== 2) return;
  window.location.href = '/diff?role=' + encodeURIComponent(checked[0].dataset.role) +
    '&base=' + encodeURIComponent(checked[0].dataset.id) + '&cand=' + encodeURIComponent(checked[1].dataset.id);
});
</script>
{{end}}
</body></html>`))

var runTmpl = template.Must(template.New("run").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>{{.Summary.Model}} — flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <div>
    <h1>{{.Summary.Model}} <span class="muted small">({{.Summary.Effort}})</span> {{if .Summary.FlowRole}}<span class="badge flow">flow: {{.Summary.FlowRole}}</span>{{else}}<span class="badge role">basic</span>{{end}} {{if .Summary.IsBaseline}}<span class="badge base">★ baseline</span>{{end}}</h1>
    <div class="muted small">{{.Summary.Role}} · {{.Summary.Harness}} · {{.Summary.StartedAt.Format "Jan 02 15:04"}} · <code>{{.Summary.ID}}</code></div>
  </div>
  <nav>
    <a href="/">← All Runs</a>
    {{if and .RoleBaseline (ne .RoleBaseline .Summary.ID)}}
      <a class="btn primary" href="/diff?role={{.Summary.Role}}&base={{.RoleBaseline}}&cand={{.Summary.ID}}">Compare vs baseline →</a>
    {{else}}
      <a class="btn" href="/diff?role={{.Summary.Role}}&cand={{.Summary.ID}}">Compare →</a>
    {{end}}
  </nav>
</header>
<div class="cards">
  <div class="card"><div class="label">Pass Rate</div><div class="value">{{.Summary.Passes}}/{{.Summary.ValidTrials}}</div><div class="sub">{{pct .Summary.PassRate}}</div></div>
  <div class="card"><div class="label">Mean Score</div><div class="value">{{printf "%.1f" .Summary.MeanScore}}</div><div class="sub">out of 100</div></div>
  <div class="card"><div class="label">Est. Cost</div><div class="value">{{money .Summary.TotalCostUSD}}</div><div class="sub">approx PAYG</div></div>
  <div class="card"><div class="label">Tokens</div><div class="value">{{tok .Summary.TotalTokens}}</div><div class="sub">{{tok .Summary.TotalInputTokens}} in · {{tok .Summary.TotalOutputTokens}} out</div></div>
  <div class="card"><div class="label">Avg Wall</div><div class="value">{{sec .Summary.AvgWallMS}}</div><div class="sub">k={{.Summary.K}}</div></div>
</div>
<details>
  <summary>Prompt Snapshot — {{or .Summary.PromptName "default"}} {{if .Summary.PromptHash}}<span class="muted small">({{shortHash .Summary.PromptHash}})</span>{{end}}</summary>
  {{if .Summary.PromptText}}<pre>{{.Summary.PromptText}}</pre>{{else}}<p class="muted small">No prompt snapshot stored for this run.</p>{{end}}
</details>
<h2>Cases</h2>
<table>
  <thead><tr><th>Case</th><th>Pass</th><th>Score</th><th>Est. Cost</th><th>Tokens</th><th>Avg Wall</th><th>Summary</th></tr></thead>
  <tbody>
  {{range .Cases}}
  <tr>
    <td><strong>{{.CaseID}}</strong></td>
    <td>{{.Passes}}/{{.ValidTrials}}</td>
    <td>{{printf "%.1f" .MeanScore}}</td>
    <td>{{money .TotalCostUSD}}</td>
    <td>{{tok .TotalTokens}} <span class="muted small">({{tok .InputTokens}}/{{tok .OutputTokens}})</span></td>
    <td>{{sec .AvgWallMS}}</td>
    <td class="muted">{{.Summary}}</td>
  </tr>
  {{end}}
  </tbody>
</table>
<h2>Trials</h2>
{{range .Trials}}
<details>
  <summary>{{.CaseID}} #{{.TrialNum}} — {{if .InfraError}}<span class="badge warn">INFRA</span>{{else if .Passed}}<span class="badge ok">PASS</span>{{else}}<span class="badge bad">FAIL</span>{{end}} score {{printf "%.1f" .Score}} · {{money .CostUSD}} · {{sec .WallMS}} · {{tok .InputTokens}} in / {{tok .OutputTokens}} out</summary>
  {{if .Summary}}<p>{{.Summary}}</p>{{end}}
  {{if .Error}}<pre>{{.Error}}</pre>{{end}}
  {{if .Output}}<h4>Output</h4><pre>{{.Output}}</pre>{{end}}
  {{if .DiffPatch}}<h4>Patch</h4><pre>{{.DiffPatch}}</pre>{{end}}
  {{if .VerifyLog}}<h4>Verify Log</h4><pre>{{.VerifyLog}}</pre>{{end}}
</details>
{{end}}
</body></html>`))

var diffTmpl = template.Must(template.New("diff").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Compare Runs — flow-eval</title><style>` + baseCSS + `</style></head>
<body>
<header>
  <h1>Compare Runs</h1>
  <nav>
    <a href="/">← All Runs</a>
    <a href="/diff?role=impl" class="{{if eq .Role "impl"}}active{{end}}">impl</a>
    <a href="/diff?role=review" class="{{if eq .Role "review"}}active{{end}}">review</a>
    <a href="/diff?role=visual" class="{{if eq .Role "visual"}}active{{end}}">visual</a>
  </nav>
</header>
{{if lt (len .RoleRuns) 2}}
  <p class="muted">Need at least 2 <strong>{{.Role}}</strong> runs to compare (currently {{len .RoleRuns}}). Run another model or effort to compare side by side.</p>
{{else}}
<form class="picker" method="get" action="/diff">
  <input type="hidden" name="role" value="{{.Role}}">
  <label>Base ({{.Role}})
    <select name="base" onchange="this.form.submit()">
      {{range .RoleRuns}}
      <option value="{{.ID}}" {{if eq .ID $.BaseID}}selected{{end}}>{{.Model}} ({{.Effort}}) · {{if .FlowRole}}flow:{{.FlowRole}}{{else}}basic{{end}} · {{.Passes}}/{{.ValidTrials}} · {{printf "%.1f" .MeanScore}} · {{money .TotalCostUSD}} · {{sec .AvgWallMS}}{{if .IsBaseline}} ★{{end}} [{{.StartedAt.Format "Jan 02 15:04"}}]</option>
      {{end}}
    </select>
  </label>
  <label>Candidate ({{.Role}})
    <select name="cand" onchange="this.form.submit()">
      {{range .RoleRuns}}
      <option value="{{.ID}}" {{if eq .ID $.CandID}}selected{{end}}>{{.Model}} ({{.Effort}}) · {{if .FlowRole}}flow:{{.FlowRole}}{{else}}basic{{end}} · {{.Passes}}/{{.ValidTrials}} · {{printf "%.1f" .MeanScore}} · {{money .TotalCostUSD}} · {{sec .AvgWallMS}}{{if .IsBaseline}} ★{{end}} [{{.StartedAt.Format "Jan 02 15:04"}}]</option>
      {{end}}
    </select>
  </label>
  <a class="btn" href="/diff?role={{.Role}}&base={{.CandID}}&cand={{.BaseID}}" title="Swap Base and Candidate">⇄ Swap</a>
</form>
{{end}}
{{if .Error}}<p class="badge bad">{{.Error}}</p>{{end}}
{{with .Diff}}
<div class="cards">
  <div class="card">
    <div class="label">Verdict</div>
    <div class="value">{{if eq .Verdict "improved"}}<span class="good">IMPROVED</span>{{else if eq .Verdict "regressed"}}<span class="bad">REGRESSED</span>{{else}}SAME{{end}}</div>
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
    <div class="label">Est. Cost Δ</div>
    <div class="value {{lowerBetterClass .CostDeltaUSD}}">{{signedMoney .CostDeltaUSD}}</div>
    <div class="sub">{{money .Base.TotalCostUSD}} → {{money .Cand.TotalCostUSD}}</div>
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
    <td>{{printf "%.1f" .BaseScore}} <span class="muted small">({{.BasePasses}}/{{.BaseValid}} · {{tok .BaseTokens}} · {{sec .BaseAvgWallMS}} · {{money .BaseCostUSD}})</span></td>
    <td>{{printf "%.1f" .CandScore}} <span class="muted small">({{.CandPasses}}/{{.CandValid}} · {{tok .CandTokens}} · {{sec .CandAvgWallMS}} · {{money .CandCostUSD}})</span></td>
    <td class="{{scoreClass .ScoreDelta}}">{{signedScore .ScoreDelta}}</td>
    <td class="{{tokDeltaClass .TokensDelta}}">{{signedTok .TokensDelta}}</td>
    <td class="{{wallDeltaClass .WallMSDelta}}">{{signedSec .WallMSDelta}}</td>
    <td class="{{lowerBetterClass .CostDeltaUSD}}">{{signedMoney .CostDeltaUSD}}</td>
  </tr>
  {{end}}
  </tbody>
</table>
<h2>Side-by-Side Case Details</h2>
{{range .Cases}}
<details {{if ne .Status "same"}}open{{end}}>
  <summary>{{.CaseID}} — <span class="badge {{if eq .Status "improved"}}ok{{else if eq .Status "regressed"}}bad{{else if eq .Status "infra"}}warn{{else}}role{{end}}">{{.Status}}</span> · {{printf "%.1f" .BaseScore}} → {{printf "%.1f" .CandScore}} · {{signedSec .WallMSDelta}} · {{signedMoney .CostDeltaUSD}}</summary>
  <div class="grid2">
    <div>
      <h4>Base: {{$.Diff.Base.Model}} ({{$.Diff.Base.Effort}})</h4>
      {{range .BaseTrials}}
      <div class="small muted">#{{.TrialNum}} {{if .InfraError}}<span class="badge warn">INFRA</span>{{else if .Passed}}<span class="badge ok">PASS</span>{{else}}<span class="badge bad">FAIL</span>{{end}} · {{printf "%.1f" .Score}} · {{sec .WallMS}} · {{money .CostUSD}} · {{tok .InputTokens}} in / {{tok .OutputTokens}} out</div>
      {{if .Summary}}<p class="small">{{.Summary}}</p>{{end}}
      {{if .Error}}<pre>{{.Error}}</pre>{{end}}
      {{if .Output}}<pre>{{.Output}}</pre>{{end}}
      {{if .DiffPatch}}<pre>{{.DiffPatch}}</pre>{{end}}
      {{end}}
    </div>
    <div>
      <h4>Candidate: {{$.Diff.Cand.Model}} ({{$.Diff.Cand.Effort}})</h4>
      {{range .CandTrials}}
      <div class="small muted">#{{.TrialNum}} {{if .InfraError}}<span class="badge warn">INFRA</span>{{else if .Passed}}<span class="badge ok">PASS</span>{{else}}<span class="badge bad">FAIL</span>{{end}} · {{printf "%.1f" .Score}} · {{sec .WallMS}} · {{money .CostUSD}} · {{tok .InputTokens}} in / {{tok .OutputTokens}} out</div>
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
