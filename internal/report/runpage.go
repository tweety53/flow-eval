package report

import (
	"fmt"
	"html/template"
	"slices"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/prompts"
	"github.com/tweety53/flow-eval/internal/store"
)

// runPage is the run detail page's data.
type runPage struct {
	store.RunDetail
	Title         string
	Cases         []runCase // shadows the stored ones
	Judged        bool
	VerdictOnly   string // the note on a run with such trials
	Time          string // average per trial
	ReportedModel string
}

// runCase is a case of a run with its trials.
type runCase struct {
	store.CaseSummary
	Reason string // why it scored as it did, in a line
	Time   string // average per trial
	Trials []trialView
}

type trialView struct {
	store.Trial
	Verdict *verdictView // nil when the trial's defects were not graded
}

// newRunPage prepares d for display. Defects are named from the case's current labels.
func newRunPage(d store.RunDetail, casesRoot string) runPage {
	page := runPage{
		RunDetail: d, Title: runTitle(d.Summary), Time: wallSeconds(trialMS(d.Summary.AvgWallMS, d.Summary.ValidTrials, d.Trials)), Judged: judged(d.Summary.Run),
		ReportedModel: reportedModel(d.Summary.Harness, d.Trials),
	}
	if slices.ContainsFunc(d.Trials, verdictOnly) {
		page.VerdictOnly = _verdictOnlyNote
	}
	labels := map[caseKey]cases.ReviewDefect{} // by case and defect id
	if page.Judged {
		labels = loadDefects(casesRoot, d.Summary.CaseKind, d.Summary.Role)
	}
	trials := map[string][]store.Trial{}
	for _, t := range d.Trials {
		trials[t.CaseID] = append(trials[t.CaseID], t)
	}
	for _, c := range d.Cases {
		view := runCase{CaseSummary: c, Reason: newCell(d.Summary.Run, trials[c.CaseID]).why, Time: wallSeconds(trialMS(c.AvgWallMS, c.ValidTrials, trials[c.CaseID]))}
		for _, t := range trials[c.CaseID] {
			tv := trialView{Trial: t}
			if page.Judged {
				tv.Verdict = newVerdict(t, labels)
			}
			view.Trials = append(view.Trials, tv)
		}
		page.Cases = append(page.Cases, view)
	}
	return page
}

// runTitle says how a run went. A run that tried each case once passed cases, any other trials.
func runTitle(s store.RunSummary) string {
	model := modelLabel(s.Model, s.Effort)
	if s.ValidTrials == 0 {
		return model + ": nothing scored"
	}
	word := "case"
	if s.K > 1 {
		word = "trial"
	}
	title := fmt.Sprintf("%s passed %d of %s", model, s.Passes, plural(s.TrialsTotal, word))
	if s.InfraErrors > 0 {
		title += fmt.Sprintf(", %d not scored", s.InfraErrors)
	}
	return title
}

// setupName tells a run's prompts apart: "no flow", "flow", or flow with the role when it is not the
// default one.
func setupName(r store.Run) string {
	switch r.FlowRole {
	case "":
		return "no flow"
	case prompts.DefaultFlowRole(r.Role):
		return "flow"
	}
	return "flow (" + r.FlowRole + ")"
}

func runName(r store.Run) string { return modelLabel(r.Model, r.Effort) + ", " + setupName(r) }

func promptName(r store.Run) string { return r.PromptName + " (" + shortHash(r.PromptHash) + ")" }

var runTmpl = template.Must(template.Must(_sharedTmpl.Clone()).New("run").Parse(`
{{- define "defects"}}{{range .}}<div><strong>{{.ID}}</strong>{{with .Summary}} {{.}}{{end}}{{if .File}} <span class="muted small">{{.File}}{{with .Line}}:{{.}}{{end}} · {{.Severity}}</span>{{end}}</div>{{else}}none{{end}}{{end -}}

<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>flow-eval — {{.Title}}</title>
<style>` + pageCSS + `</style></head><body>
{{- $run := .Summary}}
{{template "header" header "run" .Summary.CaseKind}}
<h1>{{.Title}}</h1>
<p class="lead">{{capitalize .Summary.CaseKind}} {{.Summary.Role}} cases, {{if .Summary.FlowRole}}flow ({{.Summary.FlowRole}}){{else}}no flow{{end}}, {{shortTime .Summary.StartedAt}}.
{{if .Summary.Interrupted}} <span class="warn">Interrupted.</span>{{end}}{{with .VerdictOnly}} <span class="warn">{{.}}</span>{{end}}</p>
<dl class="keys"><div><dt>Average score</dt><dd>{{scoreOf .Summary.MeanScore .Summary.ValidTrials}}{{if .Summary.ValidTrials}} <span class="muted">of 100</span>{{end}}</dd></div>
<div><dt>Time per trial</dt><dd>{{.Time}}</dd></div>
<div><dt>Model price</dt><dd>{{money .Summary.TotalCostUSD}} <span class="muted">in total</span></dd></div></dl>
<p class="after"><a class="btn" href="/diff?role={{.Summary.Role}}&cand={{.Summary.ID}}">Compare with another run</a></p>
<h2>Cases</h2>
<div class="g one cols"><span>Open a case for its verdict, output and log</span><span>Score</span></div>
{{- range $case := .Cases}}
<details class="run" id="case-{{.CaseID}}"><summary class="g one"><span class="n"><b>{{.CaseID}}</b> {{if not .ValidTrials}}<span class="warn">not scored</span>{{else if eq .Passes .ValidTrials}}<span class="better">passed</span>{{else if .Passes}}<span class="worse">{{.Passes}}/{{.ValidTrials}} passed</span>{{else}}<span class="worse">failed</span>{{end}}
{{- with .Reason}}<span class="line small muted">{{.}}</span>{{end}}</span><div>{{scoreOf .MeanScore .ValidTrials}}<div class="small muted">{{.Time}} · {{money .TotalCostUSD}}</div></div></summary><div class="in body">
{{- if gt (len .Trials) 1}}<p class="small muted">All trials: {{with judgeCost $run.Run .Cost}}judge {{.}} · {{end}}{{tok .InputTokens}} in / {{tok .OutputTokens}} out · {{activity .Totals}}</p>{{end}}
{{- range $trial := .Trials}}
{{- if gt (len $case.Trials) 1}}<h3>Trial {{.TrialNum}}: {{if .InfraError}}<span class="warn">not scored</span>{{else}}{{if .Passed}}passed{{else}}<span class="worse">failed</span>{{end}}, score {{printf "%.1f" .Score}}{{end}}</h3>{{end}}
{{- with .Verdict}}<h3 class="minor">{{if and (eq $run.Role "visual") (not (judgeLine $trial.Cost))}}Grade <span class="muted">(no judge needed)</span>{{else}}Judge verdict <span class="muted">({{judgeName $run.Run}})</span>{{end}}</h3>
<dl class="verdict"><dt>Found</dt><dd>{{if .Found}}{{template "defects" .Found}}{{else if .Missed}}none{{else}}no defects to find{{end}}</dd>
<dt>Missed</dt><dd>{{template "defects" .Missed}}</dd>
<dt>False positives</dt><dd>{{range .FalsePositives}}<div>{{.}}</div>{{else}}none{{end}}</dd>
<dt>Summary</dt><dd>{{template "long" $trial.Summary}}</dd></dl>
{{- else}}{{template "long" .Summary}}{{end}}
{{- if .Error}}<pre>{{.Error}}</pre>{{end}}
<p class="small muted">{{sec .WallMS}} · {{money .CostUSD}}{{with judgeCost $run.Run .Cost}} · judge {{.}}{{end}} · {{tok .InputTokens}} in / {{tok .OutputTokens}} out · {{activity .Totals}}</p>
{{- with .Calls}}<details class="fold"><summary><span class="n">Tool calls ({{len .}})</span></summary><div>
{{- range $i, $call := .}}<details class="fold"><summary><span class="n">{{inc $i}}. {{.Name}} <span class="muted small">{{callTime .MS}} · {{truncate .Input 100}}</span></span></summary><div><h3 class="minor">Input</h3><pre>{{.Input}}</pre><h3 class="minor">Output</h3>{{if .Output}}<pre>{{.Output}}</pre>{{else}}<p class="muted small">none</p>{{end}}</div></details>{{end}}</div></details>{{end}}
{{- template "raw" .Trial}}
{{- end}}</div></details>
{{- end}}
<h2>Details</h2>
<details class="fold"><summary><span class="n">{{if .Judged}}Judge, tokens{{else}}Tokens{{end}}, turns and model</span></summary><dl class="verdict">
{{- if .Judged}}<dt>Judge price</dt><dd>{{judgeCost .Summary.Run .Summary.Cost}} <span class="muted">{{judgeName .Summary.Run}} · {{.Summary.JudgeHarness}}</span></dd>{{end}}
<dt>Tokens</dt><dd>{{tok .Summary.TotalTokens}} <span class="muted">{{tok .Summary.TotalInputTokens}} in · {{tok .Summary.TotalOutputTokens}} out · {{tokens .Totals}}</span></dd>
<dt>Turns</dt><dd>{{count .Totals.Turns}} <span class="muted">{{counted .Totals.ToolCalls "tool call"}}{{if .Totals.Incomplete}}, some trials not fully recorded{{end}}</span></dd>
<dt>Time of all trials</dt><dd>{{times .Totals}}</dd>
<dt>Trials per case</dt><dd>{{.Summary.K}}</dd>
<dt>Model</dt><dd>{{.ReportedModel}} <span class="muted">run with {{.Summary.Harness}}</span></dd>
<dt>Run</dt><dd><code>{{.Summary.ID}}</code></dd>
<dt>Prices</dt><dd>Pay-as-you-go estimates{{if .Judged}}. The model price leaves out the judge{{end}}.</dd></dl></details>
<details class="fold"><summary><span class="n">Prompt <span class="muted">{{promptName .Summary.Run}}</span></span></summary><pre>{{.Summary.PromptText}}</pre></details>
<script>` + openLinkedJS + `</script>
</body></html>`))

// openLinkedJS opens the case the address names.
const openLinkedJS = `
const linked = document.getElementById(decodeURIComponent(location.hash.slice(1)));
if (linked) { linked.open = true; linked.scrollIntoView(); }
`
