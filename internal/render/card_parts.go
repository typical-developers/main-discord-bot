package render

import (
	"image"
	"image/draw"
	"math"

	"github.com/tdewolff/canvas"
)

// cardHeader is the header shared by the leaderboard and activity chart cards: a square icon with
// a title and a subtitle (with a calendar icon) beside it on the left, and an optional pill on the
// right. It's drawn in a box serverIconSize tall.
type cardHeader struct {
	// icon is the server icon or member avatar; a placeholder is drawn when nil.
	icon     image.Image
	title    string
	subtitle string
	// pill is left out when nil.
	pill *headerPill
	// backdrop is set when the header is drawn over a banner: the card's background with the
	// banner drawn in, at bgScale from the card's top-left. The pill is frosted glass then, blurring
	// the banner behind it, so it takes on the banner's colours instead of sitting on it as a
	// solid block.
	backdrop *image.RGBA
}

// pillBlur is how much the pill blurs the banner behind it, in drawing units.
const pillBlur = 8

// headerPill is the pill on the right of a card header, e.g. how long is left until a
// leaderboard resets.
type headerPill struct {
	text string
	// the icon left of the text: image when it's set, otherwise path filled with pathPaint.
	image     image.Image
	path      *canvas.Path
	pathPaint paint
}

func (h cardHeader) draw(ctx *canvas.Context, f *Fonts, r Rect) {
	loadImages()

	icon := Rect{r.X, r.Y, serverIconSize, serverIconSize}
	if h.icon != nil {
		drawImage(ctx, roundCorners(coverSquare(h.icon, serverIconSize*Scale), serverIconRadius*Scale), icon)
	} else {
		fillRoundRect(ctx, icon, serverIconRadius, solid(hex("#5865f2")))
	}

	infoX := icon.Right() + headerGap
	infoRight := r.Right()

	if p := h.pill; p != nil {
		tw := f.width(p.text, resetStyle)
		pill := Rect{0, r.Y + (r.H-resetPillHeight)/2, resetPillPadX + 20 + resetPillGap + tw + resetPillPadX, resetPillHeight}
		pill.X = r.Right() - pill.W
		infoRight = pill.X - headerGap

		fill, border := paint(solid(resetFill)), paint(solid(resetBorder))
		if h.backdrop != nil {
			drawImage(ctx, frosted(h.backdrop, pill, pill.H/2), pill)
			fill, border = solid(alpha(resetFill, 0.55)), solid(alpha(white, 0.12))
		}
		fillRoundRect(ctx, pill, pill.H/2, fill)
		strokeRoundRect(ctx, pill, pill.H/2, 1, border)
		iconRect := Rect{pill.X + resetPillPadX, pill.Y + 12, 20, 20}
		switch {
		case p.image != nil:
			drawImage(ctx, p.image, iconRect)
		case p.path != nil:
			drawIcon(ctx, p.path, iconViewBox, iconRect, p.pathPaint)
		}
		f.text(ctx, p.text, pill.Right()-resetPillPadX, f.centredBaseline(pill.Y, pill.H, resetStyle), resetStyle, white, alignRight)
	}

	// the title, then the subtitle with a calendar icon, centred on the icon.
	const (
		titleH    = 29
		gap       = 5
		subtitleH = 22
	)
	maxW := infoRight - infoX
	top := r.Y + (r.H-(titleH+gap+subtitleH))/2

	titleBase := f.baseline(top, titleH, serverNameStyle)
	subtitleTop := top + titleH + gap
	subtitleBase := f.baseline(subtitleTop, subtitleH, periodStyle)
	calendar := Rect{infoX, subtitleTop + 1, 20, 20}

	// the text boxes leave space above the title's capitals, so the block is moved to centre what's
	// drawn (the title's capitals down to the calendar icon) on the icon instead.
	shift := snap(r.Y + r.H/2 - (capTop(titleBase, serverNameStyle)+math.Max(calendar.Bottom(), subtitleBase))/2)

	title := f.truncate(h.title, serverNameStyle, maxW)
	f.text(ctx, title, infoX, titleBase+shift, serverNameStyle, white, alignLeft)

	if images.calendar != nil {
		drawImage(ctx, images.calendar, calendar.Offset(0, shift))
	}
	subtitle := f.truncate(h.subtitle, periodStyle, maxW-25)
	f.text(ctx, subtitle, infoX+25, subtitleBase+shift, periodStyle, alpha(white, 0.5), alignLeft)
}

// frosted returns the part of backdrop behind r, blurred and rounded to radius. The blur reaches
// past r's edges, so the edges blur into what's around them instead of fading out.
func frosted(backdrop *image.RGBA, r Rect, radius float64) *image.RGBA {
	blurPx := int(pillBlur * bgScale)
	area := image.Rect(
		int(r.X*bgScale), int(r.Y*bgScale),
		int(math.Ceil(r.Right()*bgScale)), int(math.Ceil(r.Bottom()*bgScale)),
	)

	src := backdrop.SubImage(area.Inset(-blurPx * 2).Intersect(backdrop.Bounds())).(*image.RGBA)
	blurred := blur(src, blurPx)

	out := image.NewRGBA(image.Rect(0, 0, area.Dx(), area.Dy()))
	draw.Draw(out, out.Bounds(), blurred, area.Min, draw.Src)
	return roundCorners(out, radius*bgScale)
}

// drawCardFooter draws a card's footer: the left items separated by dots, e.g. "Page 1 • Showing
// 15 of 1,234", and the right text (when it isn't empty) on the right.
func drawCardFooter(ctx *canvas.Context, f *Fonts, r Rect, left []string, right string) {
	col := alpha(white, 0.5)
	base := f.baseline(r.Y, r.H, footerStyle)

	x := r.X + footerPadX
	for i, item := range left {
		if i > 0 {
			x += footerGap
			fillRoundRect(ctx, Rect{x, r.Y + (r.H-footerDot)/2, footerDot, footerDot}, footerDot/2, solid(alpha(white, 0.25)))
			x += footerDot + footerGap
		}
		f.text(ctx, item, x, base, footerStyle, col, alignLeft)
		x += f.width(item, footerStyle)
	}

	if right != "" {
		f.text(ctx, right, r.Right()-footerPadX, base, footerStyle, col, alignRight)
	}
}
