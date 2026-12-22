package report

import (
	"cmp"
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

// headerView marks the current page in the header; Kind, when set, is whose summary, history and runs it links to.
type headerView struct{ Page, Kind string }

// optionsView is a list of runs to pick from.
type optionsView struct {
	Runs   []store.RunSummary
	Picked string
}

// oneLine puts s on one line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// _lineRunes is about how much text fits on a line.
const _lineRunes = 100

// clip gives the start of s, whole words that fit on a line.
func clip(s string) string {
	s = oneLine(s)
	runes := []rune(s)
	if len(runes) <= _lineRunes {
		return s
	}
	head, _, found := strings.CutLast(string(runes[:_lineRunes]), " ")
	if !found {
		head = string(runes[:_lineRunes-1])
	}
	return strings.TrimRight(head, " ,;:.") + "…"
}

// _sharedTmpl holds what the pages share.
var _sharedTmpl = template.Must(template.New("shared").Funcs(template.FuncMap{
	"summary": func(kind string) string {
		if kind == cases.KindProd {
			return "/prod/summary"
		}
		return "/"
	},
	"home": func(kind string) string {
		if kind == cases.KindProd {
			return "/prod"
		}
		return "/history"
	},
	"plural": plural,
	"abs":    func(n int) int { return max(n, -n) },
	"header": func(page, kind string) headerView { return headerView{Page: page, Kind: kind} },
	"options": func(runs []store.RunSummary, picked string) optionsView {
		return optionsView{Runs: runs, Picked: picked}
	},
	"capitalize": capitalize,
	"clip":       clip,
	"oneLine":    oneLine,
	"patch":      patchHTML,
	"join":       strings.Join,
	"title":      func(c cases.Case) string { return cmp.Or(c.Title, c.ID) },
	"sec":        wallSeconds,
	"times":      timeLine,
	"count":      func(n *int64) string { return known(n, func(v int64) string { return fmt.Sprint(v) }) },
	"counted":    counted,
	"tokens":     tokensLine,
	"activity":   func(t trace.Totals) string { return strings.Join(activity(t), " · ") },
	"callTime":   callSeconds,
	"inc":        func(n int) int { return n + 1 },
	"truncate":   truncate,
	"money":      money,
	"scoreOf":    scoreOf,
	"judgeCost":  judgeCost,
	"judgeName":  judgeName,
	"judgeLine":  judgeLine,
	"promptName": promptName,
	"runName":    runName,
	"shortTime":  func(t time.Time) string { return shortTime(t) },
	"tok":        formatTokens,
}).Parse(`{{define "charts"}}{{range .}}<div>{{with .Title}}<h2>{{.}}</h2>{{end}}
{{- range .Panels}}{{with .Name}}<div class="p">{{.}}</div>{{end}}{{.SVG}}{{end}}</div>{{end}}{{end}}

{{- define "latest"}}{{if .}}<h2>Latest results</h2><div class="g cols"><span>Model</span><span>No flow</span><span>Flow</span></div>
{{- range .}}<div class="g line"><b>{{.Model}}</b>{{range .Sides}}<div>{{with .}}{{.Passing}} passing<div class="small muted">{{.Spend}}</div>{{else}}<span class="muted">not run</span>{{end}}</div>{{end}}</div>{{end}}{{end}}{{end}}

{{- define "kinds"}}<nav class="tabs" aria-label="Case set">
{{- $summary := eq .Page "summary"}}<a href="{{if $summary}}{{summary "generic"}}{{else}}{{home "generic"}}{{end}}"{{if eq .Kind "generic"}} aria-current="page"{{end}}>Generic</a>
{{- ""}}<a href="{{if $summary}}{{summary "prod"}}{{else}}{{home "prod"}}{{end}}"{{if eq .Kind "prod"}} aria-current="page"{{end}}>Prod</a></nav>{{end}}

{{- define "nocases"}}<h1>No {{.}} cases yet</h1><p class="lead">{{if eq . "prod"}}Cases you add from flow runs are saved in cases/prod/ and appear here. They never count towards generic results.
{{- else}}Cases saved in cases/generic/ appear here.{{end}}</p>{{end}}

{{- define "notrend"}}Charts appear once a model has scored runs on two different days.{{end}}

{{- define "since"}}{{if .Previous}}
{{- if lt .Change 0}}<span class="worse">▼ {{plural (abs .Change) "point"}}</span> since the previous run.
{{- else if .Change}}<span class="better">▲ {{plural .Change "point"}}</span> since the previous run.
{{- else}}No change since the previous run.{{end}} {{end}}{{if .Flow}}Flow {{.Flow}}, no flow {{.NoFlow}}.{{end}}{{end}}

{{- define "long"}}{{$short := clip .}}{{if eq $short (oneLine .)}}{{with .}}<p>{{.}}</p>{{end}}{{else}}<details class="why cut"><summary><span>{{$short}}</span></summary><p>{{.}}</p></details>{{end}}{{end}}

{{- define "raw"}}
{{- with .Output}}<details class="fold"><summary><span class="n">Output</span></summary><pre>{{.}}</pre></details>{{end}}
{{- with .DiffPatch}}<details class="fold"><summary><span class="n">Patch</span></summary>{{patch .}}</details>{{end}}
{{- with .VerifyLog}}<details class="fold"><summary><span class="n">Check output</span></summary><pre>{{.}}</pre></details>{{end}}{{end}}

{{- define "score"}}{{if .Pass}}<span role="img" aria-label="passed, score">✓</span> {{.Score}}{{else}}<span class="worse"><span role="img" aria-label="failed, score">✗</span> {{.Score}}</span>{{end}}{{end}}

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
{{- if .Explainable}}<div class="small">{{if .Full}}<details class="why"><summary>{{.Why}}</summary><p>{{.Full}}</p></details>{{else}}{{.Why}}{{end}} <a href="/runs/{{.RunID}}#case-{{.CaseID}}">Open</a></div>{{end}}</div>
{{- else}}<div class="h">not run</div>{{end}}{{end}}

{{- define "header"}}<header><a class="brand" href="/">flow-eval</a><nav class="pages" aria-label="Pages"><a href="{{summary .Kind}}"{{if eq .Page "summary"}} aria-current="page"{{end}}>Summary</a><a href="{{home .Kind}}"{{if eq .Page "history"}} aria-current="page"{{end}}>History</a><a href="/cases"{{if eq .Page "cases"}} aria-current="page"{{end}}>Cases</a><a href="/diff{{with .Kind}}?kind={{.}}{{end}}"{{if eq .Page "compare"}} aria-current="page"{{end}}>Compare</a></nav></header>{{end}}`))

// pageCSS is the look every page shares: one scale of type (26, 20, 16, 15 and 13 px) and one grid of
// a name and two columns.
const pageCSS = `
:root{color-scheme:light dark;--bg:#fff;--fg:#111827;--muted:#5b6472;--border:#e5e7eb;--panel:#f9fafb;--bad:#b91c1c;--ok:#047857;--warn:#92400e;--accent:#2563eb;--m0:#2563eb;--m1:#c2410c;--m2:#0f766e}
@media(prefers-color-scheme:dark){:root{--bg:#0f1115;--fg:#f3f4f6;--muted:#9ca3af;--border:#262a33;--panel:#171a21;--bad:#f87171;--ok:#34d399;--warn:#fbbf24;--accent:#60a5fa;--m0:#60a5fa;--m1:#fb923c;--m2:#2dd4bf}}
*{box-sizing:border-box}
body{margin:0 auto;max-width:960px;padding:20px 20px 64px;background:var(--bg);color:var(--fg);font:15px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}:focus-visible{outline:2px solid var(--accent);outline-offset:2px;border-radius:2px}
header{display:flex;flex-wrap:wrap;align-items:baseline;gap:0 28px;padding-bottom:8px;border-bottom:1px solid var(--border)}
.brand{color:var(--fg);font-weight:600;font-size:16px;padding:6px 0}.brand:hover{text-decoration:none}
.pages{display:flex;gap:20px}.pages a{color:var(--muted);padding:6px 0}.pages a[aria-current]{color:var(--fg);font-weight:600}
h1{font-size:26px;line-height:1.2;font-weight:650;letter-spacing:-.015em;margin:32px 0 0;text-wrap:balance;overflow-wrap:anywhere}
h2{font-size:20px;line-height:1.25;font-weight:600;letter-spacing:-.01em;margin:40px 0 8px;text-wrap:balance}
h3{font-size:16px;margin:16px 0 4px}
:is(h4,.minor){font-size:13px;line-height:1.5;letter-spacing:0;font-weight:600;margin:12px 0 2px}
.lead{margin:6px 0 0;max-width:75ch;color:var(--muted);text-wrap:pretty}.lead b{color:var(--fg);font-weight:600}
.muted{color:var(--muted)}.small{font-size:13px}.worse{color:var(--bad)}.better{color:var(--ok)}.warn{color:var(--warn)}.after{margin:16px 0 0}
.plainlist{margin:0;padding:0;list-style:none;overflow-wrap:anywhere}
.tabs{display:flex;gap:20px;margin-top:20px}.tabs a{color:var(--muted);padding:4px 0;border-bottom:2px solid transparent}
.tabs a:hover{text-decoration:none;color:var(--fg)}.tabs a[aria-current]{color:var(--fg);font-weight:600;border-color:var(--fg)}
.bar{display:flex;flex-wrap:wrap;justify-content:space-between;gap:0 32px}
.btn,.pick select{font:inherit;color:var(--fg);background:var(--bg);border:1px solid var(--border);border-radius:6px;padding:6px 10px;max-width:100%}
.btn{display:inline-block}.btn:hover,.pick select:hover{border-color:var(--muted);text-decoration:none}
.pick{display:flex;gap:12px;flex-wrap:wrap;align-items:flex-end;margin-top:20px}.pick label{display:grid;gap:4px;font-size:13px;color:var(--muted);min-width:0;max-width:100%}.pick select{font-size:15px}
.two-runs select{max-width:356px}.facts .g>div{min-width:0;overflow-wrap:anywhere}.numbers .fold>summary{padding-left:25px}.numbers .g>:first-child{padding-left:34px}
.keys{display:flex;flex-wrap:wrap;gap:12px 40px;margin:20px 0 0;font-variant-numeric:tabular-nums}.keys dt{font-size:13px;color:var(--muted)}.keys dd{margin:0;font-weight:600}.keys dd .muted{font-weight:400}
.verdict{display:grid;grid-template-columns:max-content minmax(0,1fr);gap:4px 16px;margin:4px 0 12px}.verdict dt{color:var(--muted)}.verdict dd{margin:0;max-width:75ch;overflow-wrap:anywhere}.verdict p{margin:0}
#chart{display:grid;gap:28px;margin:20px 0 12px}#chart.two{grid-template-columns:1fr 1fr}#chart.one{max-width:660px}
#chart .p{font-size:13px;color:var(--muted);margin:10px 0 0}#chart h2{font-size:16px;margin:0 0 2px}svg{display:block;width:100%;height:auto;overflow:visible}
svg text{fill:var(--muted);font-size:11px}svg .end{fill:var(--fg);font-weight:600}
svg .grid{stroke:var(--border)}svg a:focus-visible{outline-offset:2px;border-radius:8px}
#tip{position:fixed;pointer-events:none;background:var(--fg);color:var(--bg);font-size:13px;padding:6px 9px;border-radius:6px;max-width:280px;white-space:pre-line;display:none;z-index:2}
.g{display:grid;grid-template-columns:minmax(0,1fr) 240px 240px;gap:0 16px;align-items:baseline;padding:11px 8px;font-variant-numeric:tabular-nums}.g.one{grid-template-columns:minmax(0,1fr) 150px}
.cols{padding:6px 8px;font-size:13px;color:var(--muted);border-bottom:1px solid var(--border);align-items:end}.g :is(.worse,.better,.warn){white-space:nowrap}.g.line{border-bottom:1px solid var(--border)}.line>b{font-weight:600}
summary{list-style:none;cursor:pointer}summary::-webkit-details-marker{display:none}.g:is(summary):hover{background:var(--panel)}
summary:focus-visible{outline-offset:-2px}
.n{position:relative;padding-left:17px;overflow-wrap:anywhere}.n::before{content:"";position:absolute;left:1px;top:.5em;width:6px;height:6px;border:solid var(--muted);border-width:1.5px 1.5px 0 0;transform:rotate(45deg)}details[open]>summary>.n::before{transform:rotate(135deg)}
.n .line{display:block}
.run{border-bottom:1px solid var(--border)}.run[open]{padding-bottom:12px}
.open{float:right;margin-left:8px}
.num{font-weight:600;display:inline-block;min-width:46px}
.in .g{padding:6px 8px}.in summary .n{margin-left:17px}.case .g{padding:5px 8px}.case .name{padding-left:34px;overflow-wrap:anywhere}.case .fold .n,.whole .n{margin-left:25px}.case .fold .n{margin-left:42px}.case .fold>.g>:first-child{padding-left:59px}
.body{padding:4px 8px 8px 25px}.body .n{margin-left:0!important}.body p{margin:0 0 8px;max-width:75ch}.body ul,.side ul{margin:0;padding-left:18px}
.two.in{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:24px;padding:4px 8px 8px 25px}.two.in h3{margin-top:0}.two.in .n{margin-left:0}.two.in p{margin:0 0 6px}
.facts .g{padding:5px 8px}.facts.g>:first-child,.facts .g>:first-child{color:var(--muted)}.facts>.fold>summary{padding:5px 8px}
.runs{margin-top:28px}.fold>summary{padding:5px 0}.fold>summary>.n{display:block}.fold>div:not(.g,.facts),.fold>pre,.fold>.verdict{margin:2px 0 8px 17px}.fold li{margin-bottom:6px}
.why>summary{text-decoration:underline dotted;text-decoration-color:var(--muted);text-underline-offset:3px}.why>summary:hover{color:var(--fg)}.why>p{margin:6px 0!important;color:var(--fg)}.cut[open]>summary>span{display:none}.cut[open]>summary::after{content:"Show less"}td .why{font-size:13px;color:var(--muted);margin-top:3px;max-width:60ch}
.res{display:inline-block;min-width:108px}.drift{color:var(--fg);font-weight:600}.h .drift,.h .judge{margin-left:108px}.h{color:var(--muted)}.h b{color:var(--fg);font-weight:600}.h b.f{color:var(--bad)}
pre{font:13px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;background:var(--panel);padding:10px 12px;margin:0 0 8px;border-radius:6px;max-height:360px;overflow:auto;white-space:pre-wrap;overflow-wrap:anywhere}
pre .a{color:var(--ok)}pre .d{color:var(--bad)}code{font:13px ui-monospace,SFMono-Regular,Menlo,monospace}
@media(max-width:760px){
body{padding:12px 16px 48px}h1{font-size:23px;margin-top:24px}
.pages a,.tabs a,.brand{padding:10px 0}.pages{gap:18px}
.g{grid-template-columns:1fr 1fr;gap:4px 12px}.g>:first-child{grid-column:1/-1}.g.one>:first-child{grid-column:auto}.g.one{grid-template-columns:minmax(0,1fr) 110px}
#chart.two,.two.in{grid-template-columns:1fr}#chart.one text{font-size:17px}
.h .drift,.h .judge{margin-left:0}.res{min-width:0;margin-right:10px}.h>.small{white-space:nowrap}
.in summary .n,.case .fold .n,.whole .n{margin-left:0}.case .name,.case .fold>.g>:first-child{padding-left:17px}.body,.two.in{padding-left:8px}
.pick label,.pick select{width:100%;max-width:100%}.numbers .fold>summary{padding-left:8px}.numbers .g>:first-child{padding-left:0}
}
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
