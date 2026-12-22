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
<td class="vs">{{range $i, $c := .Changes}}{{if $i}}, {{end}}<span{{with .Class}} class="{{.}}"{{end}}>{{.Text}}</span>{{else}}baseline{{end}}{{with .Shared}}<small>{{.}}</small>{{end}}</td>
<td><b>{{.Price}}{{template "diff" .PriceUp}}</b></td><td><b>{{.Time}}{{template "diff" .TimeUp}}</b></td>
{{- else}}<td colspan="4" class="muted">not run yet</td>{{end}}{{end}}

{{- define "mark"}}{{if not .Ran}}<td data-label="{{.Setup}}" class="muted"><span role="img" aria-label="no result">–</span></td>
{{- else if .Perfect}}<td data-label="{{.Setup}}"><span role="img" aria-label="perfect">✓</span></td>
{{- else if .Pass}}<td data-label="{{.Setup}}" class="worse"><span role="img" aria-label="passed, score">✓</span> {{.Score}}</td>
{{- else}}<td data-label="{{.Setup}}" class="worse"><span role="img" aria-label="failed, score">✗</span> {{.Score}}</td>{{end}}{{end -}}

<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>flow-eval — summary</title>
<style>` + pageCSS + summaryCSS + `</style></head><body>
{{template "header" header "summary" ""}}
<h1>Which model to use for each role</h1>
{{- if .Roles}}<p class="lead">Every model runs the same cases twice: with the /flow prompts (flow) and with short basic ones (no flow).</p>{{end}}
{{- range $role := .Roles}}
<section aria-labelledby="{{.Name}}">
<h2 id="{{.Name}}"><span class="role">{{.Name}}</span> {{.Verdict.Title}}</h2>
<p class="sub">{{.Verdict.Note}}</p>
{{- if .Models}}
<div class="wide"><table class="models"><thead><tr><th scope="col">Model</th><th scope="col">Setup</th><th scope="col">Passed</th><th scope="col">vs no flow</th><th scope="col">Price per case</th><th scope="col">Time per case</th></tr></thead><tbody>
{{- range .Models}}
<tr class="first"><th scope="rowgroup" rowspan="2"><b>{{.Name}}</b> {{.Effort}}</th><td>no flow</td>{{template "setup" index .Setups 0}}</tr>
<tr class="on"><td><b>flow</b></td>{{template "setup" index .Setups 1}}</tr>
{{- end}}</tbody></table></div>
{{- if .Open}}
<h3>Cases worth opening ({{len .Open}} of {{.Total}})</h3>
<div class="wide"><table class="open-cases"><thead><tr><th scope="col">Case</th>{{range .Models}}<th scope="col">{{.Short}}<br>no flow</th><th scope="col">{{.Short}}<br>flow</th>{{end}}</tr></thead><tbody>
{{- range .Open}}
<tr><td><a href="{{.Path}}">{{.ID}}</a>{{if .Full}}<details class="why"><summary>{{.Why}}</summary><p>{{.Full}}</p></details>{{else}}<small>{{.Why}}</small>{{end}}</td>{{range .Marks}}{{template "mark" .}}{{end}}</tr>
{{- end}}</tbody></table></div>
{{- else}}
<h3>No cases worth opening</h3>
<p class="sub">{{if eq .Ran .Total}}Every result is perfect.{{else}}All cases with a result are perfect.{{end}}</p>
{{- end}}
{{- end}}
<p class="all"><a href="{{.All}}">{{if eq .Total 1}}See the {{.Name}} case{{else}}See all {{.Total}} {{.Name}} cases{{end}}</a></p>
</section>
{{- else}}
<p class="lead">No results yet. Run the cases with a model, and what to use for each role appears here:</p>
<pre>./flow-eval run --model haiku --cases-kind all</pre>
{{- end}}
</body></html>`))

const summaryCSS = `
section{margin-top:48px}section:first-of-type{margin-top:36px}
section h2{font-size:20px;margin:0 0 4px}section h2 .role{color:var(--muted);font-weight:400;margin-right:6px}
section h3{margin:24px 0 4px}.sub{color:var(--muted);max-width:75ch;text-wrap:pretty;margin:0 0 14px}.all{margin:12px 0 0}
table{width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}
th,td{text-align:left;font-weight:400;padding:10px 8px;border-bottom:1px solid var(--border);vertical-align:baseline}
thead th{color:var(--muted);font-size:13px;padding:8px;vertical-align:bottom}
.models{table-layout:fixed}.models thead th:first-child{width:26%}.models tbody th b{font-size:16px;font-weight:600}
.models td b{font-weight:400}.models .on td{background:var(--panel)}.models .on b{font-size:16px;font-weight:600}
td small{display:block;font-size:13px;color:var(--muted);margin-top:3px;max-width:60ch}
.open-cases td:first-child{min-width:240px}.open-cases :is(td+td,th){white-space:nowrap}
@media(max-width:760px){
.wide table,.wide tbody{display:block}
.models thead{display:block}.models tr{display:grid;grid-template-columns:4.6em 3.4em 1fr 1fr;border-bottom:1px solid var(--border)}.models tr.first{border:0}
.models :is(td,th){border:0;padding:6px 8px 6px 0}.models thead th:is(:first-child,:nth-child(4)){display:none}
.models tbody th{grid-column:1/-1;padding-top:14px}.models td[colspan]{grid-column:2/-1}
.models .on{padding-bottom:8px}.models .on td{background:none}
.models .vs{order:9;grid-column:2/-1;padding-top:0;font-size:13px;color:var(--muted)}.models .vs::before{content:"Against no flow: "}.models .first .vs{display:none}
.models td b>span{display:block;font-size:13px}
.open-cases thead{display:none}.open-cases tr{display:grid;grid-template-columns:1fr 1fr;padding:10px 0;border-bottom:1px solid var(--border)}
.open-cases td{border:0;padding:3px 0}.open-cases td:first-child{grid-column:1/-1;padding-bottom:6px}
.open-cases td+td::before{content:attr(data-label) " ";color:var(--muted);font-size:13px}
}
`
