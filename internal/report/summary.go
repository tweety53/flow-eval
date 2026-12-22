package report

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/tweety53/flow-eval/internal/cases"
)

// setup is one model on one side in one role: its latest scored result of each case, by case id.
type setup map[string]*cell

func (s setup) passed() int {
	n := 0
	for _, c := range s {
		if c.pass {
			n++
		}
	}
	return n
}

// spend averages the price and time of one trial of each of the ids. The price is 0, for unknown,
// when that of any of them was not recorded.
func (s setup) spend(ids []string) (usd, sec float64) {
	unpriced := false
	for _, id := range ids {
		usd += s[id].costPerTrial()
		sec += s[id].sec
		unpriced = unpriced || s[id].unpriced
	}
	if unpriced {
		usd = 0
	}
	n := float64(max(len(ids), 1))
	return usd / n, sec / n
}

// unpriced counts the cases whose price was not recorded.
func (s setup) unpriced() int {
	n := 0
	for _, c := range s {
		if c.unpriced {
			n++
		}
	}
	return n
}

// price averages the price of one trial of each case. It is 0 when any of them is unknown.
func (s setup) price() float64 {
	usd, _ := s.spend(slices.Collect(maps.Keys(s)))
	return usd
}

func (s setup) time() float64 {
	_, sec := s.spend(slices.Collect(maps.Keys(s)))
	return sec
}

// modelResult is one model's results in one role.
type modelResult struct {
	model modelOption
	name  string // with the effort only when the role has the model at several
	sides [sides]setup
}

func (m modelResult) flow() setup { return m.sides[withFlow] }

// verdictOnly reports whether m holds results whose visual defects were not graded.
func (m modelResult) verdictOnly() bool {
	for _, s := range m.sides {
		for _, c := range s {
			if c.verdictOnly {
				return true
			}
		}
	}
	return false
}

// roleResults lists the models that have a result in role, the cheapest with flow first. Models
// without every price recorded, then those without a flow result, come last.
func roleResults(h *health, models map[string]modelOption, role string) []modelResult {
	bySeries := map[string]*modelResult{}
	efforts := map[string]int{} // by family
	for k, c := range h.latest {
		if k.key.suite != role {
			continue
		}
		m := bySeries[k.series]
		if m == nil {
			o := models[k.series]
			m = &modelResult{model: o, name: o.family, sides: [sides]setup{{}, {}}}
			bySeries[k.series] = m
			efforts[o.family]++
		}
		m.sides[k.side][k.key.id] = c
	}
	var out []modelResult
	for _, series := range slices.Sorted(maps.Keys(bySeries)) {
		m := bySeries[series]
		if efforts[m.model.family] > 1 {
			m.name = series
		}
		out = append(out, *m)
	}
	last := func(m modelResult) int {
		switch {
		case len(m.flow()) == 0:
			return 2
		case m.flow().unpriced() > 0:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(out, func(a, b modelResult) int {
		return cmp.Or(cmp.Compare(last(a), last(b)), cmp.Compare(a.flow().price(), b.flow().price()))
	})
	return out
}

// adviceView says which model to use for a role, and how far the results support it.
type adviceView struct {
	Title string
	Note  string
}

// newAdvice picks the cheapest of the models that pass the most cases with flow. Only models with
// a flow result for every case that any model has one for are compared. models is in the order of
// roleResults; total is how many cases the role has.
func newAdvice(models []modelResult, total int) adviceView {
	tried := map[string]bool{}
	for _, m := range models {
		for id := range m.flow() {
			tried[id] = true
		}
	}
	n := len(tried)
	if n == 0 {
		return adviceView{"No verdict yet: nothing has run with flow", "The results without flow are below."}
	}

	var full []modelResult
	var partial []string
	for _, m := range models {
		switch ran := len(m.flow()); ran {
		case n:
			full = append(full, m)
		case 0:
			partial = append(partial, fmt.Sprintf("%s has not run with flow, so it is not compared.", m.name))
		default:
			of := plural(n, "case")
			if n < total {
				of = fmt.Sprintf("the %s run with flow", of)
			}
			partial = append(partial, fmt.Sprintf("%s has a flow result for only %d of %s, so it is not compared.", m.name, ran, of))
		}
	}
	limits := strings.Join(partial, " ")
	if missing := total - n; missing == 1 {
		limits += " 1 case has no flow result yet."
	} else if missing > 1 {
		limits += fmt.Sprintf(" %d cases have no flow result yet.", missing)
	}
	note := func(parts ...string) string {
		return strings.Join(strings.Fields(strings.Join(append(parts, limits, signal(models, total)), " ")), " ")
	}

	switch len(full) {
	case 0:
		return adviceView{"No verdict yet: no model has run every case with flow", note()}
	case 1:
		title := "No verdict yet: only " + full[0].name + " has run with flow"
		switch {
		case len(partial) > 0 && n < total:
			title = fmt.Sprintf("No verdict yet: only %s has run as many as %d of %d cases with flow", full[0].name, n, total)
		case len(partial) > 0 && total > 1:
			title = "No verdict yet: only " + full[0].name + " has run every case with flow"
		}
		return adviceView{title, note("It " + passes(full[0], n, total) + ".")}
	}

	best := 0
	for _, m := range full {
		best = max(best, m.flow().passed())
	}
	if best == 0 {
		if total == 1 {
			return adviceView{"No model passes the only case with flow", note()}
		}
		return adviceView{"No model passes a case with flow", note()}
	}
	var top, rest []modelResult
	for _, m := range full {
		if m.flow().passed() == best {
			top = append(top, m)
		} else {
			rest = append(rest, m)
		}
	}
	pick := top[0]
	slow := slowest(pick, full, models)
	if len(top) == 1 {
		next := slices.MaxFunc(rest, func(a, b modelResult) int { return cmp.Compare(a.flow().passed(), b.flow().passed()) })
		prices := unpriced([]modelResult{pick, next})
		if prices == "" {
			prices = fmt.Sprintf("It costs %s per case, %s %s.", casePrice(pick.flow().price()), next.name, casePrice(next.flow().price()))
		}
		title := fmt.Sprintf("Use %s: passes %d of %d, the next best %d", pick.name, best, n, next.flow().passed())
		if total == 1 {
			title = "Use " + pick.name + ": the only model that passes the case"
		}
		return adviceView{title, note(prices, slow)}
	}
	if unknown := unpriced(top); unknown != "" {
		return adviceView{
			fmt.Sprintf("No verdict yet: %d models pass as many, but not every price is recorded", len(top)),
			note(quality(models, top, rest, best, n, total), unknown),
		}
	}

	same := "passes as many"
	if best == n {
		same = "same result"
	}
	if len(rest) > 0 {
		same += " as " + names(top[1:])
	}
	return adviceView{
		"Use " + pick.name + ": " + same + ", " + priceMargin(top),
		note(quality(models, top, rest, best, n, total), slow),
	}
}

// quality says whether passing cases tells the compared models apart; top pass best of the n cases
// run with flow, and rest fewer. total is how many cases the role has.
func quality(models, top, rest []modelResult, best, n, total int) string {
	if len(rest) > 0 {
		var fewer []string
		for _, m := range rest {
			fewer = append(fewer, m.name+" "+passes(m, n, total)+".")
		}
		return strings.Join(fewer, " ")
	}
	const tie = ", so quality cannot separate them."
	perfect := func(m modelResult) bool {
		return !slices.ContainsFunc(m.sides[:], func(s setup) bool { return len(s) != total || s.passed() != total })
	}
	if len(top) == len(models) && !slices.ContainsFunc(models, func(m modelResult) bool { return !perfect(m) }) {
		if total == 1 {
			return "Every setup passes the only case" + tie
		}
		return fmt.Sprintf("Every setup passes all %d cases", total) + tie
	}
	who := "Every model"
	if len(top) < len(models) {
		who = "Every compared model"
	}
	return who + " " + passes(top[0], n, total) + " with flow" + tie
}

// passes says how many of the n cases run with flow m passes. total is how many cases the role has.
func passes(m modelResult, n, total int) string {
	passed := m.flow().passed()
	switch {
	case total > 1:
		return fmt.Sprintf("passes %d of %d", passed, n)
	case passed == 0:
		return "fails the only case"
	}
	return "passes the only case"
}

// unpriced names the models whose price with flow is not recorded for every case; "" when there is
// none.
func unpriced(models []modelResult) string {
	unknown := slices.DeleteFunc(slices.Clone(models), func(m modelResult) bool { return m.flow().unpriced() == 0 })
	switch len(unknown) {
	case 0:
		return ""
	case 1:
		return "The price of " + unknown[0].name + " is not fully recorded."
	}
	return "The prices of " + names(unknown) + " are not fully recorded."
}

// priceMargin says how much cheaper the first of top, which are all priced, is than the others.
func priceMargin(top []modelResult) string {
	base := top[0].flow().price()
	// top is in order of price.
	lo, hi := top[1].flow().price()/base, top[len(top)-1].flow().price()/base
	if lo >= 2 {
		return span(math.Round(lo), math.Round(hi), "×") + " cheaper"
	}
	less := func(ratio float64) float64 { return math.Round(100 * (1 - 1/ratio)) }
	switch {
	case less(hi) == 0:
		return "same price"
	case less(lo) == 0:
		return fmt.Sprintf("up to %.0f%% cheaper", less(hi))
	}
	return span(less(lo), less(hi), "%") + " cheaper"
}

// span writes a range of whole numbers, or one when both ends are the same.
func span(lo, hi float64, unit string) string {
	if lo == hi {
		return fmt.Sprintf("%.0f%s", lo, unit)
	}
	return fmt.Sprintf("%.0f–%.0f%s", lo, hi, unit)
}

// slowest warns when pick with flow takes _driftPercent longer than every other setup of models, or
// at least than every other compared model with flow.
func slowest(pick modelResult, compared, models []modelResult) string {
	slower := func(than setup) bool { return driftPercent(pick.flow().time(), than.time()) > 0 }
	for _, m := range compared {
		if m.name != pick.name && !slower(m.flow()) {
			return ""
		}
	}
	for _, m := range models {
		for side, s := range m.sides {
			if len(s) > 0 && (m.name != pick.name || side != withFlow) && !slower(s) {
				return pick.name + " is the slowest of the compared models with flow."
			}
		}
	}
	return pick.name + " with flow is the slowest."
}

// signal says how little one round of runs proves. total is how many cases the role has.
func signal(models []modelResult, total int) string {
	latest, once := "Only the latest run of each case counts", "One run per case"
	if total == 1 {
		latest, once = "Only the latest run of the case counts", "One run of one case"
	}
	const proof = ": an early signal, not proof."
	for _, m := range models {
		for _, s := range m.sides {
			for _, c := range s {
				if c.trials-c.infra > 1 {
					return latest + proof
				}
			}
		}
	}
	return once + proof
}

func names(models []modelResult) string {
	var out []string
	for _, m := range models {
		out = append(out, m.name)
	}
	if len(out) < 2 {
		return strings.Join(out, "")
	}
	return strings.Join(out[:len(out)-1], ", ") + " and " + out[len(out)-1]
}

// casePrice shows the price of one case, which is often below a cent.
func casePrice(usd float64) string {
	if usd < 0.0005 {
		return "<$0.001"
	}
	return fmt.Sprintf("$%.3f", usd)
}

// setupPrice shows the price of one case of s, or how much of it is unknown.
func setupPrice(s setup) string {
	switch n := s.unpriced(); n {
	case 0:
		return casePrice(s.price())
	case len(s):
		return "not recorded"
	default:
		return "not recorded for " + plural(n, "case")
	}
}

// summaryPage is the Generic or Prod summary's data.
type summaryPage struct {
	Kind  string
	Count int        // cases of the kind
	Roles []roleView // empty while nothing is scored
}

type roleView struct {
	Name    string
	Verdict adviceView
	Models  []modelView
	Total   int    // cases of the role
	Ran     int    // those with a result
	All     string // where the role's cases are
	Open    []openCase
}

type modelView struct {
	Name, Effort string
	Short        string // heads the model's columns among the cases worth opening
	Setups       [sides]setupView
}

type setupView struct {
	Ran, Passed     int
	Missing         int // cases without a result
	Changes         []changeView
	Shared          string // set when the comparison leaves out cases
	Price, Time     string
	PriceUp, TimeUp changeView // against no flow; Text is "" below _driftPercent
}

// changeView is a difference from the no-flow side, coloured by Class unless that is "".
type changeView struct{ Text, Class string }

// openCase is a case some setup did not get perfectly.
type openCase struct {
	ID, Path, Why string
	Full          string     // the reason in full, "" when Why holds it all
	Marks         []markView // per model, both sides
}

type markView struct {
	Setup              string // names the column where there is no table head
	Ran, Pass, Perfect bool
	Score              string
}

// newSummaryPage reads the launches of one kind, oldest first; all holds the kind's current cases.
func newSummaryPage(kind string, all []cases.Case, launches []*launch) summaryPage {
	h := newHealth(all)
	models := map[string]modelOption{}
	for _, l := range launches {
		h.add(l)
		models[l.series] = l.passed
	}
	page := summaryPage{Kind: kind, Count: len(all)}
	if len(h.latest) == 0 {
		return page
	}
	for _, role := range cases.Roles {
		var own []cases.Case
		for _, c := range all {
			if c.Role == role {
				own = append(own, c)
			}
		}
		if len(own) > 0 {
			page.Roles = append(page.Roles, newRoleView(role, own, roleResults(h, models, role)))
		}
	}
	return page
}

func newRoleView(role string, own []cases.Case, models []modelResult) roleView {
	v := roleView{Name: role, Total: len(own), All: casePath(own[0].Kind, caseKey{role, own[0].ID})}
	if len(models) == 0 {
		v.Verdict = adviceView{"No results yet", fmt.Sprintf("Nothing has run the %s yet.", plural(len(own), role+" case"))}
		return v
	}
	v.Verdict = newAdvice(models, len(own))
	if slices.ContainsFunc(models, modelResult.verdictOnly) {
		v.Verdict.Note += " " + _verdictOnlyNote
	}
	for _, m := range models {
		view := modelView{Name: m.model.family, Effort: m.model.effort, Short: m.name}
		for side := range sides {
			view.Setups[side] = newSetupView(m.sides[side], m.sides[noFlow], side, len(own))
		}
		v.Models = append(v.Models, view)
	}
	for _, c := range own {
		open, ran, perfect := newOpenCase(c, models)
		if ran {
			v.Ran++
		}
		if !perfect {
			v.Open = append(v.Open, open)
		}
	}
	return v
}

func newSetupView(s, base setup, side, total int) setupView {
	v := setupView{Ran: len(s), Passed: s.passed(), Missing: total - len(s), Price: setupPrice(s), Time: seconds(s.time())}
	if side == noFlow || len(s) == 0 {
		return v
	}
	var shared []string
	better, worse := 0, 0
	for id, c := range s {
		b := base[id]
		if b == nil {
			continue
		}
		shared = append(shared, id)
		switch {
		case c.pass && !b.pass:
			better++
		case !c.pass && b.pass:
			worse++
		}
	}
	if len(shared) == 0 {
		v.Changes = []changeView{{Text: "no baseline"}}
		return v
	}
	if len(shared) < len(s) || len(shared) < len(base) {
		v.Shared = "over " + plural(len(shared), "shared case")
	}
	change := func(n int, sign, word, class string) {
		if n == 0 {
			return
		}
		if n*100 < _driftPercent*len(shared) {
			class = ""
		}
		v.Changes = append(v.Changes, changeView{fmt.Sprintf("%s%d %s", sign, n, word), class})
	}
	change(better, "+", "better", "better")
	change(worse, "−", "worse", "worse")
	if len(v.Changes) == 0 {
		v.Changes = []changeView{{Text: "same"}}
	}
	usd, sec := s.spend(shared)
	usdBefore, secBefore := base.spend(shared)
	if s.price() > 0 {
		v.PriceUp = newDrift(usd, usdBefore)
	}
	v.TimeUp = newDrift(sec, secBefore)
	return v
}

func newDrift(now, before float64) changeView {
	switch p := driftPercent(now, before); {
	case p > 0:
		return changeView{fmt.Sprintf("+%d%%", p), "worse"}
	case p < 0:
		return changeView{fmt.Sprintf("−%d%%", -p), "better"}
	}
	return changeView{}
}

// newOpenCase shows c's result on every setup, and explains the worst one.
func newOpenCase(c cases.Case, models []modelResult) (open openCase, ran, perfect bool) {
	open = openCase{ID: c.ID, Path: casePath(c.Kind, caseKey{c.Role, c.ID})}
	perfect = true
	var worst *cell
	for _, m := range models {
		for side, s := range m.sides {
			r, name := s[c.ID], m.name+" "+strings.ToLower(_sideNames[side])
			if r == nil {
				open.Marks = append(open.Marks, markView{Setup: name})
				continue
			}
			ran = true
			mark := markView{Setup: name, Ran: true, Pass: r.pass, Score: fmt.Sprintf("%.0f", r.score)}
			mark.Perfect = r.pass && math.Round(r.score) >= 100
			open.Marks = append(open.Marks, mark)
			if mark.Perfect {
				continue
			}
			perfect = false
			if worst == nil || r.score < worst.score {
				worst = r
				open.Why = fmt.Sprintf("%s, score %s: %s", name, mark.Score, r.why)
				open.Full = r.rest()
			}
		}
	}
	return open, ran, perfect
}
