package report

import (
	"cmp"
	"fmt"
	"html"
	"html/template"
	"math"
	"slices"
	"strings"
	"time"
)

// The panels drawn for each side, from top to bottom.
const (
	passing = iota
	pricing
	timing
	metrics
)

// _panels is how each metric is drawn beside the other side's.
var _panels = [metrics]panel{
	passing: {name: "Passing", h: 176, names: true, format: wholePercent},
	pricing: {name: "Price", h: 92, format: price},
	timing:  {name: "Time", h: 108, dates: true, format: seconds},
}

// chartPoint is one launch on a line: its index among the launches drawn, the value after it, and a tooltip.
type chartPoint struct {
	launch int
	value  float64
	tip    string
}

// chartLine is one line of a chart. A line with a name gets an end label.
type chartLine struct {
	name   string
	color  string
	mark   int  // 0 circle, 1 square, 2 triangle
	exact  bool // one exact version of a model: dashed, with hollow marks
	points []chartPoint
}

// panel is one chart: its box in SVG units, its axis, and what it writes beside its lines.
type panel struct {
	name     string
	w, h     float64
	padRight float64
	dateGap  float64 // least distance between two date labels
	dates    bool    // date labels below
	names    bool    // line names in the end labels
	axis     axis
	format   func(float64) string
}

type axis struct{ low, high, step float64 }

// sideLines holds the lines of every metric on every side.
type sideLines [sides][metrics][]chartLine

// chartView is one column of panels.
type chartView struct {
	Title  string
	Panels []panelView
}

type panelView struct {
	Name string
	SVG  template.HTML
}

// styled gives l the colour and mark of the model at place i in order of first run.
func (l chartLine) styled(i int) chartLine {
	l.color = fmt.Sprintf("var(--m%d)", i%3)
	l.mark = (i + i/3) % 3 // a fourth model reuses a colour, not its mark
	return l
}

// hasTrend tells whether a line covers more than one day. Anything less is told better by numbers.
func hasTrend(launches []*launch, lines []chartLine) bool {
	day := func(p chartPoint) string { return launches[p.launch].when.Format(time.DateOnly) }
	return slices.ContainsFunc(lines, func(l chartLine) bool {
		return len(l.points) > 0 && day(l.points[0]) != day(l.points[len(l.points)-1])
	})
}

// latestRow is a model's latest numbers on each side, for when there is no trend to draw.
type latestRow struct {
	Model string
	Sides [sides]*latestCell // nil when the side did not run
}

type latestCell struct{ Passing, Spend string }

// newLatest reads the last point of every line. Prices and times are per unit, a case or a trial.
func newLatest(lines sideLines, unit string) []latestRow {
	var out []latestRow
	for side := range sides {
		for i, l := range lines[side][passing] {
			last := func(m int) float64 {
				points := lines[side][m][i].points
				return points[len(points)-1].value
			}
			at := slices.IndexFunc(out, func(r latestRow) bool { return r.Model == l.name })
			if at < 0 {
				at = len(out)
				out = append(out, latestRow{Model: l.name})
			}
			out[at].Sides[side] = &latestCell{
				Passing: wholePercent(last(passing)),
				Spend:   seconds(last(timing)) + " · " + casePrice(last(pricing)) + " per " + unit,
			}
		}
	}
	return out
}

// drawSides draws a column of panels per side, and tells whether they show a trend. Both sides share
// each metric's axis. Prices and times are per unit, a case or a trial.
func drawSides(launches []*launch, lines sideLines, unit string) (out []chartView, trend bool) {
	for side := range sides {
		view := chartView{Title: _sideNames[side]}
		for m, p := range _panels {
			both := slices.Concat(lines[noFlow][m], lines[withFlow][m])
			switch m {
			case passing:
				p.axis = percentAxis(both)
			case pricing:
				p.axis = amountAxis(both, 0.01)
			case timing:
				p.axis = amountAxis(both, 1)
			}
			if m != passing {
				p.name += " per " + unit
			}
			p.w, p.padRight, p.dateGap = 416, 166, 48
			trend = trend || hasTrend(launches, lines[side][m])
			view.Panels = append(view.Panels, panelView{Name: p.name, SVG: drawChart(launches, lines[side][m], p)})
		}
		out = append(out, view)
	}
	return out, trend
}

// percentAxis starts below the lowest value drawn.
func percentAxis(lines []chartLine) axis {
	low := 100.0
	for _, l := range lines {
		for _, p := range l.points {
			low = min(low, p.value)
		}
	}
	if low >= 80 {
		return axis{low: 80, high: 100, step: 10}
	}
	return axis{low: math.Floor(low/25) * 25, high: 100, step: 25}
}

// amountAxis starts at zero and has at most three steps of 1, 2, or 5 times a power of ten, none
// smaller than least.
func amountAxis(lines []chartLine, least float64) axis {
	top := 0.0
	for _, l := range lines {
		for _, p := range l.points {
			top = max(top, p.value)
		}
	}
	for unit := least; ; unit *= 10 {
		for _, k := range []float64{1, 2, 5} {
			if step := k * unit; top <= step*3 {
				return axis{high: max(1, math.Ceil(top/step-1e-9)) * step, step: step}
			}
		}
	}
}

// drawChart renders lines over the launches as SVG.
func drawChart(launches []*launch, lines []chartLine, p panel) template.HTML {
	const left, top = 36.0, 10.0
	bottom := 8.0
	if p.dates {
		bottom = 24
	}
	span := max(1, float64(len(launches)-1))
	x := func(i int) float64 { return left + 8 + float64(i)*(p.w-left-p.padRight-8)/span }
	y := func(v float64) float64 {
		return top + (p.axis.high-v)*(p.h-top-bottom)/(p.axis.high-p.axis.low)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %g %g" role="group" aria-label="%s after each run">`, p.w, p.h, p.name)
	for i := range int(math.Round((p.axis.high-p.axis.low)/p.axis.step)) + 1 {
		v := p.axis.low + float64(i)*p.axis.step
		fmt.Fprintf(&b, `<line class="grid" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/><text x="%g" y="%.1f" text-anchor="end">%s</text>`,
			left, p.w-p.padRight+8, y(v), y(v), left-6, y(v)+4, html.EscapeString(p.format(v)))
	}
	if p.dates {
		last, lastX := "", -p.dateGap
		for i, l := range launches {
			day := l.when.Format("2 Jan")
			if day != last && x(i)-lastX > p.dateGap {
				fmt.Fprintf(&b, `<text x="%.1f" y="%g" text-anchor="middle">%s</text>`, x(i), p.h-4, day)
				lastX = x(i)
			}
			last = day
		}
	}
	for _, l := range lines {
		var path []string
		for _, pt := range l.points {
			path = append(path, fmt.Sprintf("%.1f %.1f", x(pt.launch), y(pt.value)))
		}
		stroke := `stroke-width="2"`
		if l.exact {
			stroke = `stroke-width="1.5" stroke-dasharray="4 4"`
		}
		fmt.Fprintf(&b, `<path d="M%s" fill="none" stroke="%s" %s stroke-linejoin="round"/>`, strings.Join(path, "L"), l.color, stroke)
	}
	for _, l := range lines {
		for _, pt := range l.points {
			tip := strings.ReplaceAll(html.EscapeString(pt.tip), "\n", "&#10;")
			fmt.Fprintf(&b, `<a href="#%s" data-run="%[1]s" data-tip="%[2]s" aria-label="%[2]s"><circle cx="%.1[3]f" cy="%.1[4]f" r="13" fill="transparent"/>%[5]s</a>`,
				html.EscapeString(launches[pt.launch].id), tip, x(pt.launch), y(pt.value), drawMark(l, x(pt.launch), y(pt.value)))
		}
	}
	drawEndLabels(&b, lines, p, p.h-bottom, y)
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// drawEndLabels writes each line's last value beside it, moved apart where two would overlap and kept
// above lowest where there is room.
func drawEndLabels(b *strings.Builder, lines []chartLine, p panel, lowest float64, y func(float64) float64) {
	const gap = 15
	type label struct {
		line chartLine
		last float64
		y    float64
	}
	var labels []label
	for _, l := range lines {
		if l.name != "" {
			last := l.points[len(l.points)-1].value
			labels = append(labels, label{line: l, last: last, y: y(last)})
		}
	}
	slices.SortStableFunc(labels, func(a, b label) int { return cmp.Compare(a.y, b.y) })
	for i := 1; i < len(labels); i++ {
		labels[i].y = max(labels[i].y, labels[i-1].y+gap)
	}
	for i := len(labels) - 1; i >= 0; i-- {
		labels[i].y = min(labels[i].y, lowest-float64(len(labels)-1-i)*gap)
	}
	x := p.w - p.padRight + 16
	for _, l := range labels {
		fmt.Fprintf(b, `%s<text class="end" x="%g" y="%.1f">%s</text>`,
			drawMark(l.line, x, l.y), x+10, l.y+4, html.EscapeString(p.format(l.last)))
		if p.names {
			fmt.Fprintf(b, `<text x="%g" y="%.1f">%s</text>`, x+46, l.y+4, html.EscapeString(truncate(l.line.name, 18)))
		}
	}
}

func drawMark(l chartLine, x, y float64) string {
	paint := fmt.Sprintf(`fill="%s"`, l.color)
	if l.exact {
		paint = fmt.Sprintf(`fill="var(--bg)" stroke="%s" stroke-width="1.5"`, l.color)
	}
	switch l.mark {
	case 1:
		return fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="8" height="8" %s/>`, x-4, y-4, paint)
	case 2:
		return fmt.Sprintf(`<path d="M%.1f %.1fl5.2 9.5h-10.4z" %s/>`, x, y-5.5, paint)
	default:
		return fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="4" %s/>`, x, y, paint)
	}
}
