package render

import (
	"image/color"
	"math"
	"strconv"

	"github.com/tdewolff/canvas"
)

// textStyle is a font and a size in drawing units (Figma pixels).
type textStyle struct {
	Font fontID
	Size float64
}

// One drawing unit is one pixel, but tdewolff takes font sizes in points and treats units as
// millimetres: px → pt is ×72/25.4.
const ptPerUnit = 72 / 25.4

// face returns style s's Fixel face in a colour.
func (f *Fonts) face(s textStyle, col color.Color) *canvas.FontFace {
	return f.fontFace(f.primary[s.Font], s.Size, col)
}

// fontFace returns a face of lf at a size (in drawing units) and colour.
func (f *Fonts) fontFace(lf *loadedFont, size float64, col color.Color) *canvas.FontFace {
	key := faceKey{lf, size, toRGBA(col)}

	f.mu.Lock()
	defer f.mu.Unlock()

	if face, ok := f.faces[key]; ok {
		return face
	}

	face := lf.family.Face(size*ptPerUnit, key.color, canvas.FontRegular)
	f.faces[key] = face
	return face
}

// width returns the advance width of str, including its emoji and any characters drawn with
// fallback fonts.
func (f *Fonts) width(str string, s textStyle) float64 {
	return f.runsWidth(f.textRuns(str, s), s)
}

func (f *Fonts) runsWidth(runs []textRun, s textStyle) float64 {
	w := 0.0
	for _, run := range runs {
		if run.emoji != nil {
			w += emojiAdvance * s.Size
			continue
		}
		w += f.fontFace(run.font, s.Size, color.Black).TextWidth(run.text)
	}
	return w
}

// baseline returns the baseline y for a line of text in a Figma text layer whose box starts at
// top and is boxH tall.
//
// Figma centres the font's Windows ascent and descent (750 and 250 units for Fixel) in the box
// and rounds the baseline down the page to a whole pixel. Measured against Frame 327's text
// layers, this lands on the same pixel at every size used.
func (f *Fonts) baseline(top, boxH float64, s textStyle) float64 {
	const winAscent, winDescent = 0.75, 0.25
	return top + math.Ceil(boxH/2+(winAscent-winDescent)/2*s.Size-1e-9)
}

// capHeight is Fixel's cap height, which figures share, as a fraction of the font size.
const capHeight = 0.7

// centredBaseline returns the baseline that centres a line's capitals and figures in a box that
// starts at top and is boxH tall. Descenders hang below the centre, as in any line of text.
//
// It's for text inside a shape (a pill, a chip or a row): baseline's Figma placement centres the
// font's ascent and descent, which leaves the capitals sitting about a tenth of the size high.
func (f *Fonts) centredBaseline(top, boxH float64, s textStyle) float64 {
	return snap(top + boxH/2 + capHeight*s.Size/2)
}

// capTop returns the top of the capitals of a line whose baseline is at base.
func capTop(base float64, s textStyle) float64 {
	return base - capHeight*s.Size
}

// snap rounds y to a whole output pixel.
func snap(y float64) float64 {
	return math.Round(y*Scale) / Scale
}

type align int

const (
	alignLeft align = iota
	alignCenter
	alignRight
)

// anchor moves x so text of width w is aligned at x.
func anchor(x, w float64, a align) float64 {
	switch a {
	case alignCenter:
		return x - w/2
	case alignRight:
		return x - w
	}
	return x
}

// text draws str in a solid colour with its baseline at y, anchored at x. Emoji are drawn as
// images and characters Fixel doesn't have are drawn with fallback fonts (see Prefetch).
func (f *Fonts) text(ctx *canvas.Context, str string, x, y float64, s textStyle, col color.Color, a align) {
	f.drawRuns(ctx, str, x, y, s, col, a, true)
}

// drawRuns draws str's text and, when withEmoji is set, its emoji images. Without them the emoji
// still take up their space, e.g. so a text shadow lines up with the text drawn over it.
func (f *Fonts) drawRuns(ctx *canvas.Context, str string, x, y float64, s textStyle, col color.Color, a align, withEmoji bool) {
	runs := f.textRuns(str, s)
	x = anchor(x, f.runsWidth(runs, s), a)

	for _, run := range runs {
		if run.emoji != nil {
			advance := emojiAdvance * s.Size
			if withEmoji {
				drawEmoji(ctx, run.emoji, x+advance/2, y-emojiRaise*s.Size, emojiSize*s.Size)
			}
			x += advance
			continue
		}

		face := f.fontFace(run.font, s.Size, col)
		ctx.DrawText(x, y, canvas.NewTextLine(face, run.text, canvas.Left))
		x += face.TextWidth(run.text)
	}
}

// paintText draws str filled with p (a solid colour or a gradient across the text's width).
// Gradient text is drawn as one outline in Fixel, so emoji and fallback fonts aren't used in it;
// it's only used for ranks.
func (f *Fonts) paintText(ctx *canvas.Context, str string, x, y float64, s textStyle, p paint, a align) {
	if !p.isGradient() {
		f.text(ctx, str, x, y, s, p.solid, a)
		return
	}

	w := f.face(s, color.Black).TextWidth(str)
	x = anchor(x, w, a)

	path, _ := f.face(s, color.White).ToPath(str)
	if path == nil {
		return
	}

	// Paths here are y-down. Glyph outlines need their ascenders above the baseline (negative y),
	// so flip the outline if it came back the other way up.
	if b := path.Bounds(); b.Y1 > -b.Y0 {
		path = path.Scale(1, -1)
	}
	path = path.Translate(x, y)

	m := f.face(s, color.Black).Metrics()
	setFill(ctx, p, Rect{X: x, Y: y - m.Ascent, W: w, H: m.Ascent + m.Descent})
	ctx.SetStrokeColor(transparent)
	ctx.DrawPath(0, 0, path)
}

// blurredShadow draws a soft black shadow of str, like a Figma drop shadow: opacity is the
// shadow's strength and spread is roughly its blur radius divided by two. It's approximated by
// drawing the text faintly at a ring of offsets, since tdewolff has no blur.
func (f *Fonts) blurredShadow(ctx *canvas.Context, str string, x, y float64, s textStyle, opacity, spread float64, a align) {
	const rings, steps = 2, 8

	// each layer's alpha, so that all of them stacked reach the requested opacity.
	layers := 1 + rings*steps
	each := 1 - math.Pow(1-opacity, 1/float64(layers))
	col := alpha(color.Black, each)

	// emoji are left out: drawing them faintly at every offset would smear them.
	f.drawRuns(ctx, str, x, y, s, col, a, false)
	for ring := 1; ring <= rings; ring++ {
		r := spread * float64(ring) / rings
		for i := range steps {
			angle := 2 * math.Pi * float64(i) / steps
			f.drawRuns(ctx, str, x+r*math.Cos(angle), y+r*math.Sin(angle), s, col, a, false)
		}
	}
}

// truncate shortens str with an ellipsis so it fits within maxW. Emoji are never cut in half.
func (f *Fonts) truncate(str string, s textStyle, maxW float64) string {
	if f.width(str, s) <= maxW {
		return str
	}

	// where str can be cut, in bytes: between any two characters, except inside an emoji.
	cuts := []int{0}
	pos := 0
	for _, seg := range splitEmoji(str) {
		if seg.code == "" {
			for i, r := range seg.text {
				// accents and joiners stay with the character before them.
				if i > 0 && !isMark(r) && !ignorable(r) {
					cuts = append(cuts, pos+i)
				}
			}
		}
		pos += len(seg.text)
		cuts = append(cuts, pos)
	}

	// the last cut is the whole string, which doesn't fit.
	lo, hi := 0, len(cuts)-2
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if f.width(str[:cuts[mid]]+"…", s) <= maxW {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return str[:cuts[lo]] + "…"
}

// compact shortens numbers from 1,000 up: 999 stays "999", 1,250 is "1.2K", 86,000 is "86K",
// 123,456 is "123K" and 2,500,000 is "2.5M". Numbers are truncated rather than rounded, so
// 999,999 is "999K" and never "1000K".
func compact(n int) string {
	if n < 0 {
		return "-" + compact(-n)
	}
	if n < 1_000 {
		return strconv.Itoa(n)
	}

	units := []struct {
		size   int
		suffix string
	}{
		{1_000_000_000, "B"},
		{1_000_000, "M"},
		{1_000, "K"},
	}

	for _, u := range units {
		if n < u.size {
			continue
		}

		whole := n / u.size
		// one decimal only while it fits in three digits: "12.3K", but "123K".
		tenth := (n % u.size) / (u.size / 10)
		if whole >= 100 || tenth == 0 {
			return strconv.Itoa(whole) + u.suffix
		}

		return strconv.Itoa(whole) + "." + strconv.Itoa(tenth) + u.suffix
	}

	return strconv.Itoa(n)
}

// pointsText formats a points value for the profile: full with commas below 10 million
// ("9,876,543"), and compact from there on ("12.3M").
func pointsText(n int) string {
	if n > -10_000_000 && n < 10_000_000 {
		return commas(n)
	}
	return compact(n)
}

// Commas formats 86000 as "86,000".
func Commas(n int) string {
	return commas(n)
}

// commas formats 86000 as "86,000".
func commas(n int) string {
	s := strconv.Itoa(n)
	neg := n < 0
	if neg {
		s = s[1:]
	}
	out := make([]byte, 0, len(s)+len(s)/3)
	for i := range len(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}
