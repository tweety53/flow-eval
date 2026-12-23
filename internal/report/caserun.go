package report

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"html"
	"html/template"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/grade"
	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

// caseRunView is an expanded run on a case's page.
type caseRunView struct {
	Trials int // the most a side has
	Facts  []factRow
	Sides  []caseSideView
}

// factRow compares the two sides in one fact, averaged over their trials.
type factRow struct {
	Name  string
	Sides [sides]fact
}

// fact is a value and a note in a lighter colour; either may be empty.
type fact struct{ Value, Note string }

type caseSideView struct {
	Name   string
	RunID  string
	CaseID string
	Trials []caseTrialView
}

// caseTrialView is what one trial did and how it was graded.
type caseTrialView struct {
	store.Trial
	Single   bool // the side's only trial
	Seconds  string
	Price    string
	Outcome  []outcomePart
	Judge    string
	Findings []reviewFinding
	Reviewed bool   // Findings could be read from the output
	Message  string // the output, unless Findings or Outcome already tell it
	Diff     diffStat
	Visual   []string // the defects a visual trial named
	Recorded bool     // the trial has a trace
	Turns    string
	Calls    []callView
	Verdict  *verdictView
}

type outcomePart struct {
	Text string
	Bad  bool
}

type reviewReport struct {
	Defects []reviewFinding `json:"defects"`
}

type reviewFinding struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}

type diffStat struct{ Files, Added, Removed int }

type callView struct {
	trace.Call
	About string // what the call was made on
	Input string
}

// caseRunHandler serves the expanded run of one launch as a fragment of its case's page.
func caseRunHandler(st *store.Store, casesRoot string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, _, ok := findCase(w, r, casesRoot)
		if !ok {
			return
		}
		runs, err := st.ListRuns(r.Context(), store.RunFilter{Kind: c.Kind, Role: c.Role, LaunchID: r.PathValue("launch")})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var expected cases.VisualLabels
		if c.Role == "visual" {
			if expected, err = cases.LoadVisualLabels(c.Dir); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		var in [sides]*store.RunDetail
		for _, run := range runs {
			trials, err := st.Trials(r.Context(), run.ID, c.ID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if len(trials) > 0 {
				in[sideOf(run.Run)] = &store.RunDetail{Summary: run, Trials: trials}
			}
		}
		if in[noFlow] == nil && in[withFlow] == nil {
			http.NotFound(w, r)
			return
		}
		renderHTML(w, caseRunTmpl, newCaseRunView(c, in, expected.Verdict))
	}
}

// newCaseRunView lays out a launch's runs of c by side; a side that did not run is nil.
func newCaseRunView(c cases.Case, in [sides]*store.RunDetail, expected string) caseRunView {
	view := caseRunView{Facts: newFacts(c.Role, in)}
	for side, d := range in {
		if d == nil {
			continue
		}
		view.Trials = max(view.Trials, len(d.Trials))
		s := caseSideView{Name: _sideNames[side], RunID: d.Summary.ID, CaseID: c.ID}
		for _, t := range d.Trials {
			v := newCaseTrial(c.Role, t, expected)
			v.Single = len(d.Trials) == 1
			s.Trials = append(s.Trials, v)
		}
		view.Sides = append(view.Sides, s)
	}
	return view
}

func newFacts(role string, in [sides]*store.RunDetail) []factRow {
	type column struct {
		name string
		of   func(store.RunDetail) fact
	}
	columns := []column{{"Time", timeFact}, {"Price", priceFact}}
	if role != "impl" {
		columns = append(columns, column{"Judge price", judgeFact})
	}
	columns = append(columns,
		column{"Turns", func(d store.RunDetail) fact {
			return recordedFact(d.Trials, func(t trace.Totals) *int64 { return t.Turns }, oneDecimal)
		}},
		column{"Tool calls", callsFact},
		column{"Tokens in", func(d store.RunDetail) fact {
			return tokensFact(d.Trials, func(t store.Trial) int64 { return t.InputTokens }, func(t trace.Totals) *int64 { return t.CachedTokens }, "cached")
		}},
		column{"Tokens out", func(d store.RunDetail) fact {
			return tokensFact(d.Trials, func(t store.Trial) int64 { return t.OutputTokens }, func(t trace.Totals) *int64 { return t.ThinkingTokens }, "thinking")
		}},
		column{"Reported model", modelFact},
	)
	var out []factRow
	for _, c := range columns {
		row := factRow{Name: c.name}
		for side, d := range in {
			row.Sides[side] = fact{Note: "–"}
			if d != nil {
				row.Sides[side] = c.of(*d)
			}
		}
		out = append(out, row)
	}
	return out
}

func mean(trials []store.Trial, of func(store.Trial) float64) float64 {
	var sum float64
	for _, t := range trials {
		sum += of(t)
	}
	return sum / float64(len(trials))
}

// recordedMean averages a field of the trials' traces; ok is false when one of them lacks it.
func recordedMean(trials []store.Trial, of func(trace.Totals) *int64) (avg float64, ok bool) {
	for _, t := range trials {
		if of(t.Totals) == nil {
			return 0, false
		}
	}
	return mean(trials, func(t store.Trial) float64 { return float64(*of(t.Totals)) }), true
}

func recordedFact(trials []store.Trial, of func(trace.Totals) *int64, format func(float64) string) fact {
	avg, ok := recordedMean(trials, of)
	if !ok {
		return fact{Note: _notRecorded}
	}
	return fact{Value: format(avg)}
}

func timeFact(d store.RunDetail) fact {
	f := fact{Value: shortSeconds(mean(d.Trials, func(t store.Trial) float64 { return float64(t.WallMS) / 1000 }))}
	split := func(of func(trace.Totals) *int64) (string, bool) {
		ms, ok := recordedMean(d.Trials, of)
		if !ok {
			return _notRecorded, false
		}
		return shortSeconds(ms / 1000), true
	}
	model, modelKnown := split(func(t trace.Totals) *int64 { return t.ModelMS })
	tools, toolsKnown := split(func(t trace.Totals) *int64 { return t.ToolMS })
	if !modelKnown && !toolsKnown {
		f.Note = "split " + _notRecorded
	} else {
		f.Note = "model " + model + ", tools " + tools
	}
	return f
}

func priceFact(d store.RunDetail) fact {
	return fact{Value: finePrice(mean(d.Trials, func(t store.Trial) float64 { return t.CostUSD }))}
}

// judgeFact is the judge's price per judged trial. A trial that failed before grading had no judge, nor
// had a visual one whose verdict settled its score.
func judgeFact(d store.RunDetail) fact {
	judged := slices.DeleteFunc(slices.Clone(d.Trials), func(t store.Trial) bool {
		return (t.InfraError || d.Summary.Role == "visual") && t.Cost == store.Cost{}
	})
	if len(judged) == 0 {
		return fact{Note: "not judged"}
	}
	if slices.ContainsFunc(judged, func(t store.Trial) bool { return t.JudgeCostUnknown }) {
		return fact{Note: _notRecorded}
	}
	f := fact{Value: finePrice(mean(judged, func(t store.Trial) float64 { return t.JudgeCostUSD }))}
	if d.Summary.JudgeHarness != "" || d.Summary.JudgeModel != "" {
		f.Note = judgeName(d.Summary.Run)
	}
	return f
}

func callsFact(d store.RunDetail) fact {
	f := recordedFact(d.Trials, func(t trace.Totals) *int64 { return t.ToolCalls }, oneDecimal)
	if f.Value == "" {
		return f
	}
	var names []string // in order of first use
	count := map[string]int{}
	for _, t := range d.Trials {
		for _, c := range t.Calls {
			if count[c.Name] == 0 {
				names = append(names, c.Name)
			}
			count[c.Name]++
		}
	}
	for i, name := range names {
		names[i] = name + " " + oneDecimal(float64(count[name])/float64(len(d.Trials)))
	}
	f.Note = strings.Join(names, ", ")
	return f
}

// tokensFact shows a token count and the part of it that has a name of its own. A trial cut short
// recorded neither.
func tokensFact(trials []store.Trial, of func(store.Trial) int64, partOf func(trace.Totals) *int64, part string) fact {
	if slices.ContainsFunc(trials, func(t store.Trial) bool { return t.InputTokens == 0 && t.OutputTokens == 0 }) {
		return fact{Note: _notRecorded}
	}
	format := func(v float64) string { return formatTokens(int64(math.Round(v))) }
	f := fact{Value: format(mean(trials, func(t store.Trial) float64 { return float64(of(t)) }))}
	if avg, ok := recordedMean(trials, partOf); ok {
		f.Note = format(avg) + " " + part
	} else {
		f.Note = part + " " + _notRecorded
	}
	return f
}

func modelFact(d store.RunDetail) fact {
	var models []string
	for _, t := range d.Trials {
		if t.ReportedModel != "" && !slices.Contains(models, t.ReportedModel) {
			models = append(models, t.ReportedModel)
		}
	}
	names := strings.Join(models, ", ")
	switch {
	case names == "":
		return fact{Note: _notRecorded}
	case d.Summary.Harness == "agy":
		return fact{Note: names + ", name as passed"}
	default:
		return fact{Value: names}
	}
}

// newCaseTrial describes one trial. expected is the verdict a visual case is labelled with.
func newCaseTrial(role string, t store.Trial, expected string) caseTrialView {
	v := caseTrialView{
		Trial: t, Seconds: seconds(float64(t.WallMS) / 1000), Price: price(t.CostUSD), Recorded: t.Turns != nil,
	}
	if v.Recorded {
		v.Turns = plural(int(*t.Turns), "turn")
	}
	for _, c := range t.Calls {
		v.Calls = append(v.Calls, callView{Call: c, About: callAbout(c.Input), Input: indentJSON(c.Input)})
	}
	if t.InfraError {
		return v
	}
	v.Message = strings.TrimSpace(t.Output)
	v.Outcome = []outcomePart{{Text: capitalize(cmp.Or(t.Summary, t.Error)), Bad: !t.Passed}}
	switch role {
	case "review":
		if v.Verdict = newVerdict(t, nil); v.Verdict != nil {
			v.Outcome, v.Judge = reviewOutcome(*v.Verdict), t.Summary
		}
		report, err := grade.UnmarshalJSONBlock(t.Output, func(r reviewReport) bool { return r.Defects != nil })
		if err == nil {
			v.Findings, v.Reviewed, v.Message = report.Defects, true, ""
		}
	case "impl":
		v.Diff = statDiff(t.DiffPatch)
	case "visual":
		var said grade.VisualOutput
		if err := json.Unmarshal([]byte(t.DetailsJSON), &said); err == nil && said.Verdict != "" {
			v.Outcome = []outcomePart{{Text: "Said " + said.Verdict + ", expected " + expected, Bad: said.Verdict != expected}}
			v.Visual, v.Message = said.Defects, ""
			if v.Verdict = newVerdict(t, nil); v.Verdict != nil {
				v.Outcome = append(v.Outcome, reviewOutcome(*v.Verdict)...)
				if judgeLine(t.Cost) != "" {
					v.Judge = t.Summary
				}
			} else if verdictOnly(t) {
				v.Outcome = append(v.Outcome, outcomePart{Text: "defects not graded"})
			}
		}
	}
	return v
}

func reviewOutcome(v verdictView) []outcomePart {
	ids := func(defects []cases.ReviewDefect) string {
		var out []string
		for _, d := range defects {
			out = append(out, d.ID)
		}
		return strings.Join(out, ", ")
	}
	var parts []outcomePart
	if len(v.Found) > 0 {
		parts = append(parts, outcomePart{Text: "Found " + ids(v.Found)})
	}
	if len(v.Missed) > 0 {
		parts = append(parts, outcomePart{Text: "Missed " + ids(v.Missed), Bad: true})
	}
	if n := len(v.FalsePositives); n > 0 {
		parts = append(parts, outcomePart{Text: plural(n, "false positive"), Bad: true})
	} else {
		parts = append(parts, outcomePart{Text: "no false positives"})
	}
	parts[0].Text = capitalize(parts[0].Text)
	return parts
}

func capitalize(s string) string {
	first, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return s
	}
	return string(unicode.ToUpper(first)) + s[size:]
}

// _aboutFields are the inputs that say best what a tool call was made on, the first of them first.
var _aboutFields = []string{"file_path", "command", "pattern", "path", "Path", "url", "query"}

// callAbout names what a call was made on, or gives its input when that is not known.
func callAbout(input string) string {
	var fields map[string]any
	if err := json.Unmarshal([]byte(input), &fields); err == nil {
		for _, name := range _aboutFields {
			if s, ok := fields[name].(string); ok && s != "" {
				return truncate(s, 200)
			}
		}
	}
	return truncate(input, 200)
}

// indentJSON lays out s over several lines, unless it was cut and is no longer JSON.
func indentJSON(s string) string {
	v := jsontext.Value(s)
	if err := v.Indent(jsontext.WithIndent("  ")); err != nil {
		return s
	}
	return string(v)
}

// patchLine tells whether a line of a patch was added or removed.
func patchLine(line string) (added, removed bool) {
	return strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"),
		strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---")
}

func statDiff(patch string) diffStat {
	var s diffStat
	for line := range strings.SplitSeq(patch, "\n") {
		added, removed := patchLine(line)
		switch {
		case added:
			s.Added++
		case removed:
			s.Removed++
		case strings.HasPrefix(line, "diff --git "):
			s.Files++
		}
	}
	return s
}

// patchHTML shows a patch with its added and removed lines coloured.
func patchHTML(patch string) template.HTML {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimRight(patch, "\n"), "\n") {
		added, removed := patchLine(line)
		line = html.EscapeString(line)
		switch {
		case added:
			line = `<span class="a">` + line + `</span>`
		case removed:
			line = `<span class="d">` + line + `</span>`
		}
		lines = append(lines, line)
	}
	return template.HTML("<pre>" + strings.Join(lines, "\n") + "</pre>")
}

// oneDecimal drops the decimal of a whole number.
func oneDecimal(v float64) string {
	return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
}

// shortSeconds keeps one decimal below a second, where seconds would round to nothing.
func shortSeconds(v float64) string {
	if v > 0 && v < 1 {
		return fmt.Sprintf("%.1f s", v)
	}
	return seconds(v)
}

func finePrice(v float64) string { return fmt.Sprintf("$%.3f", v) }

var caseRunTmpl = template.Must(template.Must(_sharedTmpl.Clone()).New("caserun").Funcs(template.FuncMap{
	"trim": strings.TrimSpace,
}).Parse(`{{define "trial"}}
{{- if .InfraError}}<p class="warn">Not scored. {{.Error}}</p>
{{- else}}<p><b>{{range $i, $p := .Outcome}}{{if $i}}, {{end}}{{if .Bad}}<span class="worse">{{.Text}}</span>{{else}}{{.Text}}{{end}}{{end}}</b></p>{{with .Judge}}<div class="muted">{{template "long" (print "Judge: " .)}}</div>{{end}}
{{- with .Verdict}}{{with .FalsePositives}}<details class="fold" open><summary><span class="n">False positives</span></summary><div><ul>{{range .}}<li>{{.}}</li>{{end}}</ul></div></details>{{end}}{{end}}
{{- with .Visual}}{{if $.Verdict}}<details class="fold"><summary><span class="n">Defects named, {{len .}}</span></summary>{{end}}<div><ul>{{range .}}<li>{{.}}</li>{{end}}</ul></div>{{if $.Verdict}}</details>{{end}}{{end}}
{{- with trim .VerifyLog}}<details class="fold"{{if not $.Passed}} open{{end}}><summary><span class="n">Check output</span></summary><pre>{{.}}</pre></details>{{end}}
{{- if .DiffPatch}}<details class="fold"><summary><span class="n">Diff <span class="muted">{{plural .Diff.Files "file"}}, +{{.Diff.Added}} −{{.Diff.Removed}}</span></span></summary>{{patch .DiffPatch}}</details>{{end}}
{{- if .Reviewed}}<details class="fold"><summary><span class="n">Review, {{plural (len .Findings) "finding"}}</span></summary><div>{{with .Findings}}<ul>{{range .}}<li><code>{{.File}}{{with .Line}}:{{.}}{{end}}</code> {{.Severity}}<br>{{.Summary}}</li>{{end}}</ul>{{else}}none{{end}}</div></details>
{{- end}}
{{- with .Message}}<details class="fold"><summary><span class="n">Final message</span></summary><pre>{{.}}</pre></details>{{end}}
{{- end}}
{{- if not .Recorded}}<div class="small muted" style="padding:4px 0 4px 17px">Tool calls not recorded</div>
{{- else if .Calls}}<details class="fold"><summary><span class="n">{{plural (len .Calls) "tool call"}} <span class="muted">in {{.Turns}}</span></span></summary><div>
{{- range $i, $c := .Calls}}<details class="fold"><summary><span class="n"><span class="ord">{{inc $i}}</span><span class="tool">{{.Name}}</span> <code>{{.About}}</code></span></summary><div><h4 style="margin-top:2px">Input</h4><pre>{{.Input}}</pre><h4>Output</h4>{{if .Output}}<pre>{{.Output}}</pre>{{else}}<span class="small muted">none</span>{{end}}</div></details>{{end}}</div></details>{{end}}
{{- end -}}

{{range $side := .Sides}}
<div class="side"><h3>{{.Name}}<a href="/runs/{{.RunID}}#case-{{.CaseID}}">Open run</a></h3>
{{- range .Trials}}{{if .Single}}{{template "trial" .}}{{else}}<details class="fold"{{if not .Passed}} open{{end}}><summary><span class="n">Trial {{.TrialNum}} &nbsp;
{{- if .InfraError}}<span class="warn">not scored</span>{{else if .Passed}}<span class="muted">passed</span>{{else}}<span class="worse">failed</span>{{end}} <span class="small muted">{{.Seconds}} · {{.Price}}</span></span></summary><div>{{template "trial" .}}</div></details>{{end}}{{end}}</div>
{{- end}}
<details class="fold"><summary><span class="n muted">Time, price, turns and tokens</span></summary><div class="facts">
{{- if gt .Trials 1}}<div class="g small"><span>Average of {{.Trials}} trials</span><span></span><span></span></div>{{end}}
{{- range .Facts}}<div class="g small"><span>{{.Name}}</span>{{range .Sides}}<div>{{.Value}}{{if and .Value .Note}} {{end}}{{with .Note}}<span class="muted">{{.}}</span>{{end}}</div>{{end}}</div>{{end}}</div></details>`))
