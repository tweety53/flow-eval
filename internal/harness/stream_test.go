package harness

import (
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tweety53/flow-eval/internal/trace"
)

// fakeCLI puts a command called name first on PATH. It prints testdata/<name>.ndjson when asked for
// an event stream, cut to the first lines lines when lines is set, and then runs end.
// It returns the file the command writes its arguments to.
func fakeCLI(t *testing.T, name, lines, end string) string {
	t.Helper()
	stream, err := filepath.Abs(filepath.Join("testdata", name+".ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	show := "cat"
	if lines != "" {
		show = "head -n " + lines
	}
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$*\" > '" + filepath.Join(dir, "args") + "'\ncase \"$*\" in *'--output-format stream-json'*) " + show + " '" + stream + "' ;; esac\n" + end + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(dir, "args")
}

func TestRun_ReadsTheAnswerFromTheEventStream(t *testing.T) {
	for name, want := range map[string]Response{
		"claude": {Text: "I read `a.txt`, which says \"the word is kiwi\". I created `/work/b.txt` containing `kiwi`.", CostUSD: 0.00577711, InputTokens: 111452, OutputTokens: 415},
		"agy":    {Text: "kiwi\n", CostUSD: EstimateCost("neon", 28778, 24184, 164), InputTokens: 52962, OutputTokens: 164},
	} {
		t.Run(name, func(t *testing.T) {
			fakeCLI(t, name, "", "")
			h, err := New(name)
			if err != nil {
				t.Fatal(err)
			}
			got, err := h.Run(t.Context(), Request{Prompt: "p", Model: "neon", WorkDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			if got.Text != want.Text || got.CostUSD != want.CostUSD || got.InputTokens != want.InputTokens || got.OutputTokens != want.OutputTokens {
				t.Errorf("response = %+v, want %+v", got, want)
			}
		})
	}
}

func TestRun_TracesTheAgent(t *testing.T) {
	for name, want := range map[string]trace.Trace{
		"claude": {
			Totals: trace.Totals{
				Turns: new(int64(3)), ToolCalls: new(int64(2)), CachedTokens: new(int64(88001)), ThinkingTokens: new(int64(164)),
				ModelMS: new(int64(3402)), ToolMS: new(int64(102)),
			},
			ReportedModel: "claude-haiku-5-5",
			Calls: []trace.Call{
				{Name: "Read", Input: `{"file_path":"/work/a.txt"}`, Output: "1\tthe word is kiwi\n2\t", MS: new(int64(41))},
				{Name: "Write", Input: `{"file_path":"/work/b.txt","content":"kiwi"}`,
					Output: "File created successfully at: /work/b.txt (file state is current in your context — no need to Read it back)", MS: new(int64(61))},
			},
		},
		"agy": {
			Totals: trace.Totals{
				Turns: new(int64(2)), ToolCalls: new(int64(1)), CachedTokens: new(int64(24184)), ThinkingTokens: new(int64(110)),
				ModelMS: new(int64(22264)), ToolMS: new(int64(29)),
			},
			ReportedModel: "gemini-4-neon-low",
			Calls:         []trace.Call{{Name: "read_file", Input: `{"Path":"/work/a.txt"}`, Output: "1 lines, 17 bytes", MS: new(int64(29))}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			fakeCLI(t, name, "", "")
			h, err := New(name)
			if err != nil {
				t.Fatal(err)
			}
			got, err := h.Run(t.Context(), Request{WorkDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Trace, want) {
				t.Errorf("trace = %s\nwant %s", show(t, got.Trace), show(t, want))
			}
		})
	}
}

func show(t *testing.T, tr trace.Trace) string {
	t.Helper()
	out, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRun_KeepsTheTraceOfAFailedCall(t *testing.T) {
	for _, tc := range []struct {
		name, lines string
		turns       int64
		call        string
	}{
		{"claude", "5", 1, "Read"}, // cut while the first tool runs
		{"agy", "4", 1, "read_file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeCLI(t, tc.name, tc.lines, `printf '{"type":"assi'; echo boom >&2; exit 3`)
			h, err := New(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			got, err := h.Run(t.Context(), Request{WorkDir: t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), "exit status 3: boom") {
				t.Errorf("err = %v, want the exit status and stderr", err)
			}
			tr := got.Trace
			if tr.Turns == nil || *tr.Turns != tc.turns || len(tr.Calls) != 1 || tr.Calls[0].Name != tc.call {
				t.Fatalf("trace = %s, want %d turn and a call of %s", show(t, tr), tc.turns, tc.call)
			}
			if tr.Calls[0].MS != nil || tr.ToolMS != nil || tr.CachedTokens != nil || tr.ThinkingTokens != nil || tr.ModelMS != nil {
				t.Errorf("trace = %s, want what a cut stream does not tell left out", show(t, tr))
			}
		})
	}
}

func TestRun_NamesTheErrorOfTheResult(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
echo '{"type":"assistant","message":{"id":"m","model":"<synthetic>","content":[{"type":"text","text":"limit"}]}}'
echo '{"type":"result","is_error":true,"result":"limit reached","total_cost_usd":0.5}'
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := Claude{}.Run(t.Context(), Request{WorkDir: dir})
	if err == nil || !strings.HasSuffix(err.Error(), "limit reached") {
		t.Errorf("err = %v, want the result's", err)
	}
	if got.CostUSD != 0.5 || *got.Trace.Turns != 0 || got.Trace.ReportedModel != "" {
		t.Errorf("response = %+v, want its price and no reply of a model", got)
	}
}

func TestParseClaude_ReadsLongLinesAndOtherContent(t *testing.T) {
	long := strings.Repeat("ж", 1<<20) // 2 MB on one line
	stream := `{"type":"user","message":{"content":"a plain prompt"}}
not json
{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}},{"type":"tool_use","id":"t2","name":"Shot","input":{}}]}}
{"type":"assistant","parent_tool_use_id":"t1","message":{"id":"sub","model":"y","content":[{"type":"tool_use","id":"t3","name":"Grep","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":"done"},{"type":"image","source":{}}]}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"` + long + `"}]}}
{"type":"result","result":"ok"}`
	got, err := parseClaude("x", []byte(stream))
	if err != nil {
		t.Fatal(err)
	}
	tr := got.Trace
	if *tr.Turns != 1 || tr.ReportedModel != "x" || len(tr.Calls) != 2 {
		t.Fatalf("%d turns of %s, %d calls, want 1 turn of x and 2 calls, without the subagent's", *tr.Turns, tr.ReportedModel, len(tr.Calls))
	}
	if out := tr.Calls[0].Output; out != trace.Bound(long) || len(out) > trace.MaxText+64 {
		t.Errorf("long output kept %d bytes", len(out))
	}
	if out := tr.Calls[1].Output; out != "done\n[image]" {
		t.Errorf("output = %q", out)
	}
}

func TestParse_LeavesOutATimeItDoesNotFullyKnow(t *testing.T) {
	r, err := parseClaude("x", []byte(`{"type":"assistant","timestamp":"2026-12-22T16:00:00Z","message":{"id":"a","model":"m","content":[{"type":"tool_use","id":"1","name":"Read","input":{}}]}}
{"type":"user","timestamp":"2026-12-22T16:00:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"1","content":"x"}]}}
{"type":"assistant","timestamp":"2026-12-22T16:00:02Z","message":{"id":"b","model":"m","content":[{"type":"tool_use","id":"2","name":"Bash","input":{}}]}}`))
	if !errors.Is(err, errNoResult) {
		t.Errorf("err = %v, want the missing result", err)
	}
	if r.Trace.ToolMS != nil || r.Trace.Calls[0].MS == nil || *r.Trace.Calls[0].MS != 1000 {
		t.Errorf("trace = %s, want no tool time, as the second call did not finish, but the first call's", show(t, r.Trace))
	}
	r, err = parseAgy("x", []byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":2}}
{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"agent_response"}}
{"event":"result","result":{"status":"SUCCESS","response":"k"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Trace.ModelMS != nil {
		t.Errorf("model time = %d ms, want none, as the second reply has no duration", *r.Trace.ModelMS)
	}
}

func TestParse_ReadsACallThatFailed(t *testing.T) {
	r, err := parseAgy("x", []byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"run"}}
{"event":"step_update","step_update":{"step_index":1,"state":"ERROR","step_type":"tool","tool_name":"run","duration_seconds":0.5,"tool_info":{"output":"denied"}}}
{"event":"result","result":{"status":"SUCCESS"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c := r.Trace.Calls; len(c) != 1 || c[0].Output != "denied" || c[0].MS == nil || *c[0].MS != 500 {
		t.Errorf("trace = %s, want the failed call's output and time", show(t, r.Trace))
	}
}

func TestParseClaude_EstimatesACostNotReported(t *testing.T) {
	r, err := parseClaude("sonnet", []byte(`{"type":"result","result":"ok","usage":{"input_tokens":1000000,"cache_creation_input_tokens":2000000,"cache_read_input_tokens":4000000,"output_tokens":1000000}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := EstimateCost("sonnet", 3_000_000, 4_000_000, 1_000_000); r.CostUSD != want {
		t.Errorf("cost = %v, want %v", r.CostUSD, want)
	}
}

func TestParse_RecordsNoTraceOfAnEmptyStream(t *testing.T) {
	for name, parse := range map[string]func(string, []byte) (Response, error){"claude": parseClaude, "agy": parseAgy} {
		t.Run(name, func(t *testing.T) {
			r, err := parse("x", nil)
			if !errors.Is(err, errNoResult) || r.Trace.Recorded() {
				t.Errorf("trace = %s, err = %v, want no trace and a missing result", show(t, r.Trace), err)
			}
		})
	}
}

func TestParse_CountsNoToolTimeWithoutCalls(t *testing.T) {
	r, err := parseClaude("x", []byte(`{"type":"result","result":"ok"}`))
	if err != nil {
		t.Fatal(err)
	}
	if ms := r.Trace.ToolMS; ms == nil || *ms != 0 {
		t.Errorf("trace = %s, want a tool time of 0", show(t, r.Trace))
	}
}

func TestParseClaude_ReadsInvalidUTF8(t *testing.T) {
	r, err := parseClaude("x", []byte("{\"type\":\"result\",\"result\":\"a\xffb\"}"))
	if err != nil || r.Text != "a\ufffdb" {
		t.Errorf("text = %q, %v", r.Text, err)
	}
}

func TestParseClaude_NamesEachModelOnceAndTrustsNoBadClock(t *testing.T) {
	r, _ := parseClaude("x", []byte(`{"type":"assistant","timestamp":"2026-12-22T16:00:05Z","message":{"id":"1","model":"m1","content":[{"type":"tool_use","id":"back","name":"A","input":{}}]}}
{"type":"user","timestamp":"2026-12-22T16:00:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"back","content":""}]}}
{"type":"assistant","message":{"id":"2","model":"m2","content":[{"type":"tool_use","id":"untimed","name":"B","input":{}}]}}
{"type":"user","timestamp":"2026-12-22T16:00:06Z","message":{"content":[{"type":"tool_result","tool_use_id":"untimed","content":""}]}}
{"type":"assistant","timestamp":"2026-12-22T16:00:07Z","message":{"id":"3","model":"m1","content":[{"type":"tool_use","id":"unended","name":"C","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"unended","content":""}]}}`))
	if r.Trace.ReportedModel != "m1, m2" {
		t.Errorf("models = %q", r.Trace.ReportedModel)
	}
	c := r.Trace.Calls
	if len(c) != 3 || c[0].MS == nil || *c[0].MS != 0 || c[1].MS != nil || c[2].MS != nil {
		t.Errorf("trace = %s, want 0 ms for the clock set back and none without both times", show(t, r.Trace))
	}
}

func TestRun_AsksClaudeForEveryEvent(t *testing.T) {
	args := fakeCLI(t, "claude", "", "")
	if _, err := (Claude{}).Run(t.Context(), Request{WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "--output-format stream-json --verbose") {
		t.Errorf("args = %s, want --verbose, which stream-json needs", got)
	}
}

func TestFinish_SaysWhyTheCLIFailed(t *testing.T) {
	exit, bad := errors.New("exit status 1"), errors.New("limit reached")
	long := "START" + strings.Repeat("x", 400) + "END"
	for _, tc := range []struct {
		name           string
		run, parse     error
		stderr, stdout string
		want           string
	}{
		{"stderr before the result's error", exit, bad, "boom", "out", "cli: exit status 1: boom"},
		{"the result's error", exit, bad, "", "out", "cli: exit status 1: limit reached"},
		{"the output without a result", exit, errNoResult, "", "out", "cli: exit status 1: out"},
		{"a result without an error", exit, nil, "", "out", "cli: exit status 1: out"},
		{"no result on success", nil, errNoResult, "", "out", "cli: no result event in the output: out"},
		{"the end of a long output", exit, errNoResult, "", long, "cli: exit status 1: …" + long[len(long)-300:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := finish("cli", tc.run, tc.stderr, []byte(tc.stdout), func() (Response, error) { return Response{}, tc.parse })
			if err == nil || err.Error() != tc.want {
				t.Errorf("err = %v, want %s", err, tc.want)
			}
		})
	}
}
