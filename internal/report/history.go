package report

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/tweety53/flow-eval/internal/cases"
	"github.com/tweety53/flow-eval/internal/prompts"
	"github.com/tweety53/flow-eval/internal/store"
	"github.com/tweety53/flow-eval/internal/trace"
)

const (
	_historyLaunches = 200                 // launches a page reads and shows
	_modelExpiry     = 30 * 24 * time.Hour // a model not run for this long no longer counts
	_scoreMargin     = 2                   // points a score must move by to count as a change
	_driftPercent    = 20                  // time or price change worth naming
)

// The two sides of a launch, in column order.
const (
	noFlow = iota
	withFlow
	sides
)

var _sideNames = [sides]string{"No flow", "Flow"}

// sideOf returns the column of a run.
func sideOf(r store.Run) int {
	if r.FlowRole != "" {
		return withFlow
	}
	return noFlow
}

type caseKey struct{ suite, id string }

// cellStatus says how a case's result compares with the previous scored result of the same case,
// model, and side.
type cellStatus int

const (
	statusUnscored cellStatus = iota
	statusFirst
	statusFirstFail
	statusSame
	statusStillFailing
	statusWorse
	statusBetter
)

// cell is one case's result on one side of a launch.
type cell struct {
	runID       string
	when        time.Time
	scored      bool
	pass        bool // more than half of the scored trials passed
	score       float64
	sec         float64    // average per trial
	cost        float64    // all trials
	infra       int        // trials lost to an infra error, which are not scored
	infraCost   float64    // what those cost
	unpriced    bool       // a scored trial has no recorded price
	judge       store.Cost // what the judge of those trials cost
	trials      int
	totals      trace.Totals // all trials
	why         string       // the reason for the score, or for having none, in a line
	full        string       // the same in full
	verdictOnly bool         // a scored trial's visual defects were not graded
	status      cellStatus
	prev        *cell // previous scored result; nil when there is none
	pastScores  []string
}

// costPerTrial returns the average price of a scored trial, without its judge's. Only a scored cell
// has one.
func (c *cell) costPerTrial() float64 { return (c.cost - c.infraCost) / float64(c.trials-c.infra) }

// launch is one row of the history: every run one `run` command recorded for one case kind.
type launch struct {
	id     string
	when   time.Time
	passed modelOption
	model  string // model and effort, as passed
	series string // results are compared and counted within one series
	health bool   // false for a run of a custom prompt or a flow role other than its suite's default
	note   string
	// variant is what sets the launch apart from a stock one: its custom prompts and flow roles.
	variant []string
	cells   [sides]map[caseKey]*cell
	runs    [sides]map[string]string // suite -> run id
	ids     map[string][]string      // suite -> case ids run or requested, sorted
}

// newHistory turns stored launches, oldest first, into rows. all holds the kind's current cases.
func newHistory(stored []store.Launch, all []cases.Case) []*launch {
	suiteHasCases := map[string]bool{}
	for _, c := range all {
		suiteHasCases[c.Role] = true
	}
	latest := map[resultKey]*cell{}
	var out []*launch
	for _, s := range stored {
		l := newLaunch(s, suiteHasCases)
		l.compare(latest)
		out = append(out, l)
	}
	return out
}

// compare sets the status of l's results against latest, the last scored ones before it, and adds
// its own to them.
func (l *launch) compare(latest map[resultKey]*cell) {
	for side := range sides {
		for key, c := range l.cells[side] {
			k := resultKey{l.series, side, key}
			prev := latest[k]
			if prev != nil && prev.verdictOnly != c.verdictOnly { // graded by another rule
				prev = nil
			}
			c.compare(prev)
			if c.scored {
				latest[k] = c
			}
		}
	}
}

// anyVerdictOnly reports whether launches hold a result in suite, or in any when it is "", whose
// visual defects were not graded.
func anyVerdictOnly(launches []*launch, suite string) bool {
	return slices.ContainsFunc(launches, func(l *launch) bool {
		return slices.ContainsFunc(l.keys(suite), func(key caseKey) bool {
			return slices.ContainsFunc(l.cells[:], func(cells map[caseKey]*cell) bool {
				return cells[key] != nil && cells[key].verdictOnly
			})
		})
	})
}

func newLaunch(s store.Launch, suiteHasCases map[string]bool) *launch {
	first := s.Runs[0]
	passed := passedModel(first.Harness, first.Model, first.Effort)
	l := &launch{
		id: s.ID, when: first.StartedAt, passed: passed, model: passed.row(), series: passed.series(), health: true,
		ids: map[string][]string{},
	}
	for side := range sides {
		l.cells[side], l.runs[side] = map[caseKey]*cell{}, map[string]string{}
	}
	ids := map[string]map[string]bool{}
	var partial, interrupted, unfinished bool
	for _, r := range s.Runs {
		side := sideOf(r.Run)
		if side == withFlow && r.FlowRole != prompts.DefaultFlowRole(r.Role) {
			l.variant = append(l.variant, r.FlowRole)
		}
		if prompts.IsCustom(r.Role, r.PromptName) {
			l.variant = append(l.variant, "prompt "+r.PromptName)
		}
		l.runs[side][r.Role] = r.ID
		if ids[r.Role] == nil {
			ids[r.Role] = map[string]bool{}
		}
		for _, id := range r.RequestedCases {
			ids[r.Role][id] = true
		}
		byCase := map[string][]store.Trial{}
		for _, t := range r.Trials {
			byCase[t.CaseID] = append(byCase[t.CaseID], t)
		}
		for id, trials := range byCase {
			ids[r.Role][id] = true
			l.cells[side][caseKey{r.Role, id}] = newCell(r.Run, trials)
		}
		partial = partial || len(r.RequestedCases) < r.SuiteCases
		interrupted = interrupted || r.Interrupted
		unfinished = unfinished || r.FinishedAt.IsZero()
	}

	var ran, notes []string
	total, missing := 0, false
	for _, suite := range cases.Roles {
		if set, ok := ids[suite]; ok {
			ran = append(ran, suite)
			l.ids[suite] = slices.Sorted(maps.Keys(set))
			total += len(set)
		} else if suiteHasCases[suite] {
			missing = true
		}
	}
	switch {
	case partial:
		notes = append(notes, plural(total, "case"))
	case missing:
		notes = append(notes, strings.Join(ran, " and ")+" only")
	}
	if len(l.variant) > 0 {
		l.health = false
		l.series = strings.Join(append([]string{l.series}, l.variant...), ", ")
		notes = append(notes, l.variant...)
	}
	switch {
	case interrupted:
		notes = append(notes, "interrupted")
	case unfinished:
		notes = append(notes, "not finished")
	}
	l.note = strings.Join(notes, ", ")
	return l
}

// newCell sums up one case's trials in run r.
func newCell(r store.Run, trials []store.Trial) *cell {
	c := &cell{runID: r.ID, when: r.StartedAt, trials: len(trials)}
	var scored, passed int
	totals := make([]trace.Totals, 0, len(trials))
	var worst *store.Trial // explains the result better than the trial that ran first
	for i, t := range trials {
		c.cost += t.CostUSD
		c.judge.Add(t.Cost)
		totals = append(totals, t.Totals)
		if t.InfraError {
			c.infra++
			c.infraCost += t.CostUSD
			continue
		}
		scored++
		c.unpriced = c.unpriced || t.CostUSD == 0
		c.score += t.Score
		c.verdictOnly = c.verdictOnly || verdictOnly(t)
		c.sec += float64(t.WallMS) / 1000
		if t.Passed {
			passed++
		}
		if worst == nil || t.Score < worst.Score {
			worst = &trials[i]
		}
	}
	c.totals = trace.Sum(totals)
	if scored == 0 {
		c.sec = float64(trials[0].WallMS) / 1000
		c.why, c.full = clip(trials[0].Error), trials[0].Error
		return c
	}
	c.scored = true
	c.score /= float64(scored)
	c.sec /= float64(scored)
	c.pass = passed*2 > scored
	c.why, c.full = reason(*worst), cmp.Or(worst.Summary, worst.Error)
	return c
}

// rest is the full reason, unless why holds it all.
func (c *cell) rest() string {
	if c.why == oneLine(c.full) {
		return ""
	}
	return c.full
}

// reason says in a line why t scored as it did: the defects it missed or invented, or else the
// start of the trial's summary.
func reason(t store.Trial) string {
	if v := newVerdict(t, nil); v != nil {
		var faults []string
		if n := len(v.Missed); n > 0 {
			faults = append(faults, fmt.Sprintf("missed %d of %s", n, plural(n+len(v.Found), "defect")))
		}
		if n := len(v.FalsePositives); n > 0 {
			faults = append(faults, plural(n, "false positive"))
		}
		if len(faults) > 0 {
			return strings.Join(faults, ", ")
		}
	}
	return clip(cmp.Or(t.Summary, t.Error))
}

// compare sets c's status against prev, the previous scored result or nil.
func (c *cell) compare(prev *cell) {
	c.prev = prev
	if prev != nil {
		c.pastScores = append(slices.Clone(prev.pastScores), fmt.Sprintf("%s: %.0f", shortTime(prev.when), prev.score))
		c.pastScores = c.pastScores[max(0, len(c.pastScores)-5):]
	}
	switch {
	case !c.scored:
		c.status = statusUnscored
	case prev == nil && c.pass:
		c.status = statusFirst
	case prev == nil:
		c.status = statusFirstFail
	case prev.pass && !c.pass:
		c.status = statusWorse
	case !prev.pass && c.pass:
		c.status = statusBetter
	case c.score-prev.score < -_scoreMargin:
		c.status = statusWorse
	case c.score-prev.score > _scoreMargin:
		c.status = statusBetter
	case c.pass:
		c.status = statusSame
	default:
		c.status = statusStillFailing
	}
}

// resultKey names one case's results for a model on a side.
type resultKey struct {
	series string
	side   int
	key    caseKey
}

// health tells which cases pass by each one's latest scored result, as launches are added oldest
// first. Only stock launches and cases that still exist count, and a model drops out _modelExpiry
// after its last launch.
type health struct {
	current map[caseKey]bool
	latest  map[resultKey]*cell
	lastRun map[string]time.Time
}

func newHealth(all []cases.Case) *health {
	h := &health{current: map[caseKey]bool{}, latest: map[resultKey]*cell{}, lastRun: map[string]time.Time{}}
	for _, c := range all {
		h.current[caseKey{c.Role, c.ID}] = true
	}
	return h
}

func (h *health) add(l *launch) {
	if !l.health {
		return
	}
	h.lastRun[l.series] = l.when
	for side := range sides {
		for key, c := range l.cells[side] {
			if c.scored && h.current[key] {
				h.latest[resultKey{l.series, side, key}] = c
			}
		}
	}
	maps.DeleteFunc(h.lastRun, func(_ string, last time.Time) bool { return l.when.Sub(last) > _modelExpiry })
	maps.DeleteFunc(h.latest, func(k resultKey, _ *cell) bool { return h.lastRun[k.series].IsZero() })
}

// share is the percentage of the wanted results that pass; ok is false when there is none.
func (h *health) share(want func(resultKey) bool) (percent float64, ok bool) {
	n, passed := 0, 0
	for k, c := range h.latest {
		if !want(k) {
			continue
		}
		n++
		if c.pass {
			passed++
		}
	}
	if n == 0 {
		return 0, false
	}
	return 100 * float64(passed) / float64(n), true
}

// spend averages what one trial of each wanted result took.
func (h *health) spend(want func(resultKey) bool) (usd, sec float64) {
	n := 0
	for k, c := range h.latest {
		if !want(k) {
			continue
		}
		n++
		usd += c.costPerTrial()
		sec += c.sec
	}
	if n == 0 {
		return 0, 0
	}
	return usd / float64(n), sec / float64(n)
}

// modelLabel joins model and effort, unless the model name already ends in the effort.
func modelLabel(model, effort string) string {
	if effort == "" || strings.HasSuffix(model, "-"+effort) {
		return model
	}
	return model + " " + effort
}

func shortTime(t time.Time) string { return t.Format("2 Jan 15:04") }

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func wholePercent(v float64) string { return fmt.Sprintf("%.0f%%", math.Round(v)) }
