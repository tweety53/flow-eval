package report

import (
	"html/template"
	"net/http"
	"slices"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/store"
)

// summaryHandler serves the front page: which model to use for each role, over the cases of both
// kinds.
func summaryHandler(st *store.Store, casesRoot string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("suite") { // the history and its chart tabs were here once
			http.Redirect(w, r, "/history?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		all, ok := loadCases(w, r, casesRoot)
		if !ok {
			return
		}
		var stored []store.Launch
		for _, kind := range cases.Kinds {
			launches, err := st.History(r.Context(), store.HistoryFilter{Kind: kind, Limit: _historyLaunches})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			stored = append(stored, launches...)
		}
		slices.SortStableFunc(stored, func(a, b store.Launch) int {
			return a.Runs[0].StartedAt.Compare(b.Runs[0].StartedAt)
		})
		renderHTML(w, summaryTmpl, newSummaryPage(all, newHistory(stored, all)))
	}
}

var summaryTmpl = template.Must(template.Must(_sharedTmpl.Clone()).New("summary").Parse(`
{{- define "diff"}}{{with .Text}} <span class="{{$.Class}}">{{.}}</span>{{end}}{{end}}

{{- define "setup"}}{{if .Ran}}<td><b>{{.Passed}}/{{.Ran}}</b>{{if .Missing}}<small>{{plural .Missing "case"}} without a result</small>{{end}}</td>
<td>{{range $i, $c := .Changes}}{{if $i}}, {{end}}<span{{with .Class}} class="{{.}}"{{end}}>{{.Text}}</span>{{else}}baseline{{end}}{{with .Shared}}<small>{{.}}</small>{{end}}</td>
<td><b>{{.Price}}{{template "diff" .PriceUp}}</b></td><td><b>{{.Time}}{{template "diff" .TimeUp}}</b></td>
{{- else}}<td colspan="4" class="muted">not run yet</td>{{end}}{{end}}

{{- define "mark"}}{{if not .Ran}}<td class="muted"><span role="img" aria-label="no result">–</span></td>
{{- else if .Perfect}}<td><span role="img" aria-label="perfect">✓</span></td>
{{- else if .Pass}}<td class="worse"><span role="img" aria-label="passed, score">✓</span> {{.Score}}</td>
{{- else}}<td class="worse"><span role="img" aria-label="failed, score">✗</span> {{.Score}}</td>{{end}}{{end -}}

<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>flow-eval — summary</title>
<style>` + historyCSS + summaryCSS + `</style></head><body>
{{template "header" header "summary" ""}}
{{- range $role := .Roles}}
<section aria-labelledby="{{.Name}}">
<h2 id="{{.Name}}"><span class="role">{{.Name}}</span> {{.Verdict.Title}}</h2>
<p class="sub">{{.Verdict.Note}}</p>
{{- if .Models}}
<div class="wide"><table class="models"><thead><tr><th scope="col">Model</th><th scope="col">Setup</th><th scope="col">Passed</th><th scope="col">vs no flow</th><th scope="col">Price per case</th><th scope="col">Time per case</th></tr></thead><tbody>
{{- range .Models}}
<tr><th scope="rowgroup" rowspan="2"><b>{{.Name}}</b> {{.Effort}}</th><td>no flow</td>{{template "setup" index .Setups 0}}</tr>
<tr class="on"><td><b>flow</b></td>{{template "setup" index .Setups 1}}</tr>
{{- end}}</tbody></table></div>
{{- if .Open}}
<h3>Cases worth opening ({{len .Open}} of {{.Total}})</h3>
<div class="wide"><table class="open-cases"><thead><tr><th scope="col">Case</th>{{range .Models}}<th scope="col">{{.Short}}<br>no flow</th><th scope="col">{{.Short}}<br>flow</th>{{end}}</tr></thead><tbody>
{{- range .Open}}
<tr><td><a href="{{.Path}}">{{.ID}}</a><small>{{.Why}}</small></td>{{range .Marks}}{{template "mark" .}}{{end}}</tr>
{{- end}}</tbody></table></div>
{{- else}}
<h3>No cases worth opening</h3>
<p class="sub">{{if eq .Ran .Total}}Every result is perfect.{{else}}All cases with a result are perfect.{{end}}</p>
{{- end}}
{{- end}}
<p class="all"><a href="{{.All}}">{{if eq .Total 1}}See the {{.Name}} case{{else}}See all {{.Total}} {{.Name}} cases{{end}}</a></p>
</section>
{{- else}}
<div class="empty"><h2>No results yet</h2><p class="muted">Run the cases with a model, and what to use for each role appears here:</p>
<pre>./flow-eval run --model haiku --cases-kind all</pre></div>
{{- end}}
</body></html>`))

const summaryCSS = `
section{margin-top:44px}section:first-of-type{margin-top:32px}
section h2{font-size:22px;line-height:1.25;letter-spacing:-.01em;margin:0 0 4px;text-wrap:balance}section h2 .role{color:var(--muted);font-weight:400;margin-right:6px}
section h3{font-size:14px;margin:24px 0 4px}.sub{color:var(--muted);max-width:90ch;text-wrap:pretty;margin:0 0 14px}.all{margin:12px 0 0}
.wide{overflow-x:auto}table{width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}
th,td{text-align:left;font-weight:400;padding:10px 8px;border-bottom:1px solid var(--border);vertical-align:baseline}
thead th{color:var(--muted);font-size:12px;padding:8px;vertical-align:bottom}
.models{min-width:780px;table-layout:fixed}.models thead th:first-child{width:26%}.models tbody th b{font-size:16px;font-weight:600}
.models td b{font-weight:400}.models .on td{background:var(--panel)}.models .on b{font-size:16px;font-weight:600}
td small{display:block;font-size:12px;color:var(--muted);margin-top:3px;max-width:60ch}
.open-cases td:first-child{min-width:240px}.open-cases :is(td+td,th){white-space:nowrap}
@media(max-width:700px){header{flex-wrap:wrap}h1{white-space:nowrap}.pages{margin-left:0}}
pre{font:12px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;background:var(--panel);padding:10px 12px;border-radius:6px;overflow:auto}
`
