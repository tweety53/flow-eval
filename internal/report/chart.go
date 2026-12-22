package report

import (
	"cmp"
	"fmt"
	"html"
	"html/template"
	"math"
	"slices"
	"strings"
)

// chartPoint is one launch on a line: its index in the history, the health after it, and a tooltip.
type chartPoint struct {
	launch int
	value  float64
	tip    string
}

// chartLine is one line of a chart. A line with a name gets an end label.
type chartLine struct {
	name   string
	color  string
	mark   int // 0 circle, 1 square, 2 triangle
	points []chartPoint
}

// chartSize is a chart's box in SVG units.
type chartSize struct {
	w, h       float64
	padRight   float64
	dateGap    float64 // least distance between two date labels
	axisBottom float64 // lowest percentage shown
}

// axisBottom picks the lowest percentage to show for the lowest value drawn.
func axisBottom(lines []chartLine) float64 {
	low := 100.0
	for _, l := range lines {
		for _, p := range l.points {
			low = min(low, p.value)
		}
	}
	if low >= 80 {
		return 80
	}
	return math.Floor(low/25) * 25
}

// drawChart renders lines over the launches as SVG.
func drawChart(launches []*launch, lines []chartLine, size chartSize) template.HTML {
	const left, top, bottom = 36.0, 10.0, 24.0
	span := max(1, float64(len(launches)-1))
	x := func(i int) float64 { return left + 8 + float64(i)*(size.w-left-size.padRight-8)/span }
	y := func(v float64) float64 {
		return top + (100-v)*(size.h-top-bottom)/(100-size.axisBottom)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %g %g" role="group" aria-label="Health after each run">`, size.w, size.h)
	step := 25.0
	if size.axisBottom == 80 {
		step = 10
	}
	for v := size.axisBottom; v <= 100; v += step {
		fmt.Fprintf(&b, `<line class="grid" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/><text x="%g" y="%.1f" text-anchor="end">%g%%</text>`,
			left, size.w-size.padRight+8, y(v), y(v), left-6, y(v)+4, v)
	}
	last, lastX := "", -size.dateGap
	for i, l := range launches {
		day := l.when.Format("2 Jan")
		if day != last && x(i)-lastX > size.dateGap {
			fmt.Fprintf(&b, `<text x="%.1f" y="%g" text-anchor="middle">%s</text>`, x(i), size.h-4, day)
			lastX = x(i)
		}
		last = day
	}
	for _, l := range lines {
		var path []string
		for _, p := range l.points {
			path = append(path, fmt.Sprintf("%.1f %.1f", x(p.launch), y(p.value)))
		}
		fmt.Fprintf(&b, `<path d="M%s" fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round"/>`, strings.Join(path, "L"), l.color)
	}
	for _, l := range lines {
		for _, p := range l.points {
			tip := strings.ReplaceAll(html.EscapeString(p.tip), "\n", "&#10;")
			fmt.Fprintf(&b, `<a href="#%s" data-run="%[1]s" data-tip="%[2]s" aria-label="%[2]s"><circle cx="%.1[3]f" cy="%.1[4]f" r="13" fill="transparent"/>%[5]s</a>`,
				html.EscapeString(launches[p.launch].id), tip, x(p.launch), y(p.value), drawMark(l, x(p.launch), y(p.value)))
		}
	}
	drawEndLabels(&b, lines, size.w-size.padRight+16, y)
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// drawEndLabels names each line at its last value, pushed down where two would overlap.
func drawEndLabels(b *strings.Builder, lines []chartLine, x float64, y func(float64) float64) {
	type label struct {
		line chartLine
		last float64
		y    float64
	}
	var labels []label
	for _, l := range lines {
		if l.name != "" {
			last := l.points[len(l.points)-1].value
			labels = append(labels, label{l, last, y(last)})
		}
	}
	slices.SortStableFunc(labels, func(a, b label) int { return cmp.Compare(a.y, b.y) })
	for i := range labels {
		l := &labels[i]
		if i > 0 {
			l.y = max(l.y, labels[i-1].y+15)
		}
		fmt.Fprintf(b, `%s<text class="end" x="%g" y="%.1f">%s</text><text x="%g" y="%.1f">%s</text>`,
			drawMark(l.line, x, l.y), x+10, l.y+4, wholePercent(l.last), x+46, l.y+4, html.EscapeString(truncate(l.line.name, 15)))
	}
}

func drawMark(l chartLine, x, y float64) string {
	switch l.mark {
	case 1:
		return fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="8" height="8" fill="%s"/>`, x-4, y-4, l.color)
	case 2:
		return fmt.Sprintf(`<path d="M%.1f %.1fl5.2 9.5h-10.4z" fill="%s"/>`, x, y-5.5, l.color)
	default:
		return fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="4" fill="%s"/>`, x, y, l.color)
	}
}
