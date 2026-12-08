package render

import (
	"fmt"
	"image"
	"math"
	"time"

	"github.com/tdewolff/canvas"
)

// ActivityChartCard is a line graph of the activity points granted per day, in the leaderboard
// card's style: the same header, footer and rows, with stat tiles above the graph, the peak hours
// under it and, for a server, its top members under those.
type ActivityChartCard struct {
	// Icon is the server icon or the member's avatar; a placeholder is drawn when nil.
	Icon  image.Image
	Title string
	// Banner is the server's banner, drawn across the top of the card like on the leaderboard.
	// Nothing is drawn when nil.
	Banner image.Image
	// Subtitle describes what's charted, e.g. "Chat Activity • Last 14 Days".
	Subtitle string

	// Stats are drawn as tiles above the graph, e.g. today, the last 7 days and the last 30 days.
	// They're left out when empty.
	Stats []ChartStat

	// Days are the days charted, oldest first. The last day is today, which is still going, so
	// the line to it is dashed and its point is hollow.
	Days []ChartDay

	// Hours are the points granted in each hour of the day (UTC, index 0 is midnight to 1am) over
	// the same days, drawn under the graph with the busiest hour picked out. They're left out
	// when there are no points.
	Hours [24]int

	// TopMembers are listed under the graph in the leaderboard's row style, under a "Top Members"
	// heading. They're left out when empty.
	TopMembers []LeaderboardRow

	// UpdatedAt is when the data was read, e.g. "11/26/2026 20:25 UTC".
	UpdatedAt string
}

// ChartStat is one stat tile of an activity chart, e.g. "Today: 3,740 points, 93 members".
type ChartStat struct {
	Label  string
	Points int
	// Detail is the line under the points, e.g. "93 members". It's left out when empty.
	Detail string
}

// ChartDay is one point of an activity chart.
type ChartDay struct {
	// Date is the day (UTC); it's labelled "01/02" under the point.
	Date   time.Time
	Points int
}

// activity chart geometry, in drawing units. The card is the leaderboard's width, and shares its
// padding, gaps, header, rows and footer.
const (
	chartSectionGap = 15 // between the stat tiles and the graph

	chartTileHeight = 110
	chartTileGap    = 15
	chartTileRadius = 20
	chartTilePadX   = 20

	chartPanelHeight = 280
	chartPanelRadius = 20
	chartPanelPad    = 20

	chartGridLines = 4  // above the baseline
	chartAxisGap   = 12 // between the value labels and the plot, and the plot and the date labels
	chartLabelH    = 17
	chartTopPad    = 10 // room above the plot for the top gridline's value
	chartLineInset = 8  // keeps the first and last points off the plot's edges

	hoursPanelHeight = 186
	hoursHeaderH     = 20
	hoursHeaderGap   = 16
	hoursLabelGap    = 10
	hoursBarFill     = 0.6
	hoursBarRadius   = 4
	hoursLabelEvery  = 3 // hours between labels

	chartLineWidth = 3
	chartDotRadius = 3.5
	// points are only marked when they're at least this far apart.
	chartMinDotSpacing = 18
)

var (
	chartAxisStyle       = textStyle{displaySemiBold, 14}
	chartEmptyStyle      = textStyle{displaySemiBold, 18}
	chartTileLabelStyle  = textStyle{displaySemiBold, 16}
	chartTileValueStyle  = textStyle{displayBlack, 28}
	chartTileUnitStyle   = textStyle{displaySemiBold, 18}
	chartTileDetailStyle = textStyle{displaySemiBold, 14}
	hoursPeakStyle       = textStyle{displayBlack, 16}
)

// margin gives the chart the leaderboard's extra unit of padding on the left and right.
func (c ActivityChartCard) margin() (x, y float64) {
	return Margin + 1, Margin
}

func (c ActivityChartCard) Layout(f *Fonts) (float64, float64, func(ctx *canvas.Context)) {
	w := float64(leaderboardWidth)

	h := float64(leaderboardPadding + serverIconSize + leaderboardGap)
	if len(c.Stats) > 0 {
		h += chartTileHeight + chartSectionGap
	}
	h += chartPanelHeight
	if c.hasHours() {
		h += chartSectionGap + hoursPanelHeight
	}
	tableH := 0.0
	if n := float64(len(c.TopMembers)); n > 0 {
		tableH = tableHeaderHeight + tableGap + n*rowHeight + (n-1)*rowGap
		h += leaderboardGap + tableH
	}
	h += leaderboardGap + footerHeight + leaderboardPadding

	return w, h, func(ctx *canvas.Context) {
		card := Rect{0, 0, w, h}
		// the stat tiles start higher than the leaderboard's rows, so the banner is gone by them.
		bg, backdrop := bannerBackground(w, h, c.Banner, leaderboardPadding+serverIconSize+leaderboardGap)
		drawImage(ctx, bg, card)
		strokeRoundRect(ctx, card, leaderboardRadius, 1, cardBorder)

		inner := card.Inset(leaderboardPadding)

		total := 0
		for _, d := range c.Days {
			total += d.Points
		}

		cardHeader{
			icon:     c.Icon,
			title:    c.Title,
			subtitle: c.Subtitle,
			pill: &headerPill{
				text:      pointsLabel(total),
				path:      chatIcon,
				pathPaint: chatAccent.paint(),
			},
			backdrop: backdrop,
		}.draw(ctx, f, Rect{inner.X, inner.Y, inner.W, serverIconSize})

		y := inner.Y + serverIconSize + leaderboardGap
		if len(c.Stats) > 0 {
			c.drawStats(ctx, f, Rect{inner.X, y, inner.W, chartTileHeight})
			y += chartTileHeight + chartSectionGap
		}

		c.drawChart(ctx, f, Rect{inner.X, y, inner.W, chartPanelHeight})
		y += chartPanelHeight

		if c.hasHours() {
			y += chartSectionGap
			c.drawHours(ctx, f, Rect{inner.X, y, inner.W, hoursPanelHeight})
			y += hoursPanelHeight
		}

		if len(c.TopMembers) > 0 {
			y += leaderboardGap
			LeaderboardCard{ValueLabel: "Points", Rows: c.TopMembers, memberHeading: "Top Members"}.drawTable(ctx, f, Rect{inner.X, y, inner.W, tableH})
			y += tableH
		}

		updated := ""
		if c.UpdatedAt != "" {
			updated = "Last Updated: " + c.UpdatedAt
		}
		drawCardFooter(ctx, f, Rect{inner.X, y + leaderboardGap, inner.W, footerHeight}, nil, updated)
	}
}

// drawStats draws the stat tiles side by side: the label, the points with a smaller "points"
// after them, and the detail under them.
func (c ActivityChartCard) drawStats(ctx *canvas.Context, f *Fonts, r Rect) {
	n := float64(len(c.Stats))
	tileW := (r.W - (n-1)*chartTileGap) / n

	const (
		labelH  = 20
		valueH  = 34
		detailH = 17
		lineGap = 4
	)
	blockH := float64(labelH + lineGap + valueH + lineGap + detailH)

	for i, stat := range c.Stats {
		tile := Rect{r.X + float64(i)*(tileW+chartTileGap), r.Y, tileW, r.H}
		fillRoundRect(ctx, tile, chartTileRadius, solid(rowHighlight))

		x := tile.X + chartTilePadX
		maxW := tile.W - 2*chartTilePadX
		top := tile.Y + (tile.H-blockH)/2

		f.text(ctx, f.truncate(stat.Label, chartTileLabelStyle, maxW), x, f.baseline(top, labelH, chartTileLabelStyle), chartTileLabelStyle, alpha(white, 0.5), alignLeft)

		valueBase := f.baseline(top+labelH+lineGap, valueH, chartTileValueStyle)
		value := pointsText(stat.Points)
		f.text(ctx, value, x, valueBase, chartTileValueStyle, white, alignLeft)

		unit := " points"
		if stat.Points == 1 {
			unit = " point"
		}
		unitX := x + f.width(value, chartTileValueStyle)
		if unitX+f.width(unit, chartTileUnitStyle) <= x+maxW {
			f.text(ctx, unit, unitX, valueBase, chartTileUnitStyle, alpha(white, 0.5), alignLeft)
		}

		if stat.Detail != "" {
			detailTop := top + labelH + lineGap + valueH + lineGap
			f.text(ctx, f.truncate(stat.Detail, chartTileDetailStyle, maxW), x, f.baseline(detailTop, detailH, chartTileDetailStyle), chartTileDetailStyle, alpha(white, 0.5), alignLeft)
		}
	}
}

// drawChart draws the line graph, with value gridlines and date labels, in a panel the colour of
// the leaderboard's highlighted rows.
func (c ActivityChartCard) drawChart(ctx *canvas.Context, f *Fonts, r Rect) {
	fillRoundRect(ctx, r, chartPanelRadius, solid(rowHighlight))

	in := r.Inset(chartPanelPad)

	most := 0
	for _, d := range c.Days {
		most = max(most, d.Points)
	}
	if most == 0 {
		f.text(ctx, "No points were granted in this period.", in.X+in.W/2, f.centredBaseline(in.Y, in.H, chartEmptyStyle), chartEmptyStyle, alpha(white, 0.5), alignCenter)
		return
	}

	top, step := niceScale(most, chartGridLines)

	// the value labels sit in a gutter as wide as the widest of them.
	gutter := 0.0
	for i := 0; i <= chartGridLines; i++ {
		gutter = math.Max(gutter, f.width(compact(i*step), chartAxisStyle))
	}

	plot := Rect{in.X + gutter + chartAxisGap, in.Y + chartTopPad, 0, 0}
	plot.W = in.Right() - plot.X
	plot.H = in.Bottom() - chartLabelH - chartAxisGap - plot.Y

	// gridlines, from the baseline up, with their values on the left.
	for i := 0; i <= chartGridLines; i++ {
		y := snap(plot.Bottom() - plot.H*float64(i)/chartGridLines)
		lineAlpha := 0.06
		if i == 0 {
			lineAlpha = 0.15
		}
		fillRoundRect(ctx, Rect{plot.X, y - 0.5, plot.W, 1}, 0, solid(alpha(white, lineAlpha)))
		f.text(ctx, compact(i*step), plot.X-chartAxisGap, f.centredBaseline(y, 0, chartAxisStyle), chartAxisStyle, alpha(white, 0.5), alignRight)
	}

	// the points, spread across the plot from the first day to today.
	n := len(c.Days)
	line := Rect{plot.X + chartLineInset, plot.Y, plot.W - 2*chartLineInset, plot.H}
	xs := make([]float64, n)
	ys := make([]float64, n)
	for i, d := range c.Days {
		xs[i] = line.X + line.W/2
		if n > 1 {
			xs[i] = line.X + line.W*float64(i)/float64(n-1)
		}
		ys[i] = plot.Bottom() - plot.H*float64(d.Points)/float64(top)
	}

	stops := chatAccent.stops

	// the area under the line fades from the accent to nothing at the baseline.
	if n > 1 {
		area := smoothLine(xs, ys, 0, n-1)
		area.LineTo(xs[n-1], plot.Bottom())
		area.LineTo(xs[0], plot.Bottom())
		area.Close()

		setFill(ctx, vgrad(
			gradientStop{0, toRGBA(alpha(stops[0], 0.35))},
			gradientStop{1, toRGBA(alpha(stops[0], 0))},
		), plot)
		ctx.SetStrokeColor(transparent)
		ctx.DrawPath(0, 0, area)
	}

	// the line runs through the accent from left to right. The last stretch is dashed because
	// today is still going.
	linePaint := chatAccent.paint()
	ctx.SetStrokeColor(transparent)
	if n > 2 {
		setFill(ctx, linePaint, plot)
		ctx.DrawPath(0, 0, smoothLine(xs, ys, 0, n-2).Stroke(chartLineWidth, canvas.RoundCap, canvas.RoundJoin, canvas.Tolerance))
	}
	if n > 1 {
		setFill(ctx, linePaint, plot)
		ctx.DrawPath(0, 0, smoothLine(xs, ys, n-2, n-1).Dash(0, 6, 6).Stroke(chartLineWidth, canvas.RoundCap, canvas.RoundJoin, canvas.Tolerance))
	}

	// the points, when there's room to tell them apart, each with a ring of the panel's colour
	// around it. Today's is always drawn, and hollow.
	dots := n == 1 || line.W/float64(n-1) >= chartMinDotSpacing
	for i := range n {
		today := i == n-1
		if !dots && !today {
			continue
		}

		radius := chartDotRadius
		if today {
			radius += 1
		}

		setFill(ctx, solid(rowHighlight), plot)
		ctx.DrawPath(0, 0, circlePath(xs[i], ys[i], radius+2))

		setFill(ctx, linePaint, plot)
		dot := circlePath(xs[i], ys[i], radius)
		if today {
			dot = dot.Append(circlePath(xs[i], ys[i], radius-2).Reverse())
		}
		ctx.DrawPath(0, 0, dot)
	}

	c.drawDateLabels(ctx, f, xs, plot)
}

func (c ActivityChartCard) hasHours() bool {
	for _, points := range c.Hours {
		if points > 0 {
			return true
		}
	}
	return false
}

// drawHours draws the peak hours panel: "Peak Hours (UTC)" with the busiest hour on the right,
// over a bar for each hour of the day on a faint column. The busiest hour's bar is the accent's
// gradient and the rest are a softer flat colour, so the peak stands out.
func (c ActivityChartCard) drawHours(ctx *canvas.Context, f *Fonts, r Rect) {
	fillRoundRect(ctx, r, chartPanelRadius, solid(rowHighlight))
	in := r.Inset(chartPanelPad)

	peak := 0
	for hour, points := range c.Hours {
		if points > c.Hours[peak] {
			peak = hour
		}
	}

	headerBase := f.centredBaseline(in.Y, hoursHeaderH, chartTileLabelStyle)
	f.text(ctx, "Peak Hours (UTC)", in.X, headerBase, chartTileLabelStyle, alpha(white, 0.5), alignLeft)
	busiest := fmt.Sprintf("%02d:00 – %02d:00", peak, (peak+1)%24)
	f.text(ctx, busiest, in.Right(), f.centredBaseline(in.Y, hoursHeaderH, hoursPeakStyle), hoursPeakStyle, white, alignRight)
	f.text(ctx, "Busiest ", in.Right()-f.width(busiest, hoursPeakStyle), headerBase, chartTileLabelStyle, alpha(white, 0.5), alignRight)

	plot := Rect{in.X, in.Y + hoursHeaderH + hoursHeaderGap, in.W, 0}
	plot.H = in.Bottom() - chartLabelH - hoursLabelGap - plot.Y

	slot := plot.W / 24
	barW := slot * hoursBarFill
	// the busiest hour gets the accent's gradient; the rest are its first colour, toned down.
	stops := chatAccent.stops
	peakPaint := vgrad(
		gradientStop{0, toRGBA(stops[len(stops)-1])},
		gradientStop{1, toRGBA(stops[0])},
	)
	restPaint := solid(alpha(stops[0], 0.45))

	ctx.SetStrokeColor(transparent)
	for hour, points := range c.Hours {
		column := Rect{plot.X + slot*float64(hour) + (slot-barW)/2, plot.Y, barW, plot.H}
		fillRoundRect(ctx, column, hoursBarRadius, solid(alpha(white, 0.04)))

		if points <= 0 {
			continue
		}
		h := math.Max(barW, plot.H*float64(points)/float64(c.Hours[peak]))
		bar := Rect{column.X, plot.Bottom() - h, barW, h}

		if hour == peak {
			setFill(ctx, peakPaint, plot)
		} else {
			setFill(ctx, restPaint, plot)
		}
		ctx.DrawPath(0, 0, roundRect(bar, hoursBarRadius))
	}

	base := f.centredBaseline(plot.Bottom()+hoursLabelGap, chartLabelH, chartAxisStyle)
	for hour := 0; hour < 24; hour += hoursLabelEvery {
		x := plot.X + slot*(float64(hour)+0.5)
		f.text(ctx, fmt.Sprintf("%02d", hour), x, base, chartAxisStyle, alpha(white, 0.5), alignCenter)
	}
}

// smoothLine returns a smooth line through the points from index from to index to. It's a
// monotone cubic curve (Fritsch–Carlson), so it never overshoots the points: it doesn't dip below
// the baseline or rise above a peak.
func smoothLine(xs, ys []float64, from, to int) *canvas.Path {
	n := len(xs)
	path := &canvas.Path{}
	path.MoveTo(xs[from], ys[from])
	if n < 2 {
		return path
	}

	// the slope of each segment, then of the curve at each point.
	d := make([]float64, n-1)
	for i := range d {
		d[i] = (ys[i+1] - ys[i]) / (xs[i+1] - xs[i])
	}

	m := make([]float64, n)
	m[0], m[n-1] = d[0], d[n-2]
	for i := 1; i < n-1; i++ {
		if d[i-1]*d[i] > 0 {
			m[i] = (d[i-1] + d[i]) / 2
		}
	}
	for i := range d {
		if d[i] == 0 {
			m[i], m[i+1] = 0, 0
			continue
		}
		a, b := m[i]/d[i], m[i+1]/d[i]
		if s := a*a + b*b; s > 9 {
			t := 3 / math.Sqrt(s)
			m[i], m[i+1] = t*a*d[i], t*b*d[i]
		}
	}

	for i := from; i < to; i++ {
		h := (xs[i+1] - xs[i]) / 3
		path.CubeTo(xs[i]+h, ys[i]+m[i]*h, xs[i+1]-h, ys[i+1]-m[i+1]*h, xs[i+1], ys[i+1])
	}

	return path
}

func circlePath(x, y, radius float64) *canvas.Path {
	return canvas.Circle(radius).Translate(x, y)
}

// drawDateLabels labels the points with their dates, as many as fit without overlapping, counting
// back from today so today is always labelled. Labels at the ends are kept inside the plot, and
// any that would then overlap the one after them are left out.
func (c ActivityChartCard) drawDateLabels(ctx *canvas.Context, f *Fonts, xs []float64, plot Rect) {
	const (
		format = "01/02"
		minGap = 12
	)

	n := len(c.Days)
	labelW := f.width("00/00", chartAxisStyle)
	every := 1
	if n > 1 {
		spacing := (xs[n-1] - xs[0]) / float64(n-1)
		every = max(1, int(math.Ceil((labelW+minGap)/spacing)))
	}

	base := f.centredBaseline(plot.Bottom()+chartAxisGap, chartLabelH, chartAxisStyle)
	nextLeft := math.Inf(1) // the left edge of the label drawn after this one
	for i := n - 1; i >= 0; i -= every {
		label := c.Days[i].Date.Format(format)
		w := f.width(label, chartAxisStyle)
		x := math.Max(plot.X+w/2, math.Min(plot.Right()-w/2, xs[i]))
		if x+w/2+minGap > nextLeft {
			continue
		}

		f.text(ctx, label, x, base, chartAxisStyle, alpha(white, 0.5), alignCenter)
		nextLeft = x - w/2
	}
}

// niceScale picks the value at the top of a chart with the given number of gridlines, so every
// gridline lands on a round number: steps of 1, 2 or 5 times a power of ten. It returns the top
// value and the step between gridlines.
func niceScale(maxValue, lines int) (top, step int) {
	if maxValue <= 0 {
		return lines, 1
	}

	raw := float64(maxValue) / float64(lines)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step = 1
	for _, m := range []float64{1, 2, 5, 10} {
		if s := m * mag; s >= raw {
			step = max(1, int(math.Ceil(s)))
			break
		}
	}

	return step * lines, step
}

// pointsLabel is "1 Point" or "1,234 Points".
func pointsLabel(n int) string {
	if n == 1 {
		return "1 Point"
	}
	return pointsText(n) + " Points"
}
