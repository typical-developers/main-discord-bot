package render

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/tdewolff/canvas"
)

// LeaderboardCard is one page of a server's activity leaderboard, built from the
// "leaderboard_default" frame in Figma.
type LeaderboardCard struct {
	// GuildIcon is the server's icon; a placeholder is drawn when nil.
	GuildIcon image.Image
	GuildName string
	// GuildBanner is the server's banner, drawn across the top of the card behind the header and
	// blended into the card. Nothing is drawn when nil.
	GuildBanner image.Image

	// Period describes the leaderboard's time period, e.g. "This Week (11/23/2026 - 11/29/2026)".
	Period string
	// ResetsIn is the time left until the leaderboard resets, e.g. "07d 12h 10m". The reset pill
	// is left out when it's empty (all time leaderboards).
	ResetsIn string

	// ValueLabel heads the value column, e.g. "Points".
	ValueLabel string

	Rows []LeaderboardRow

	// Page is the page being shown, and TotalEntries how many members are on the whole
	// leaderboard; they make up the footer's "Page 1 • Showing 15 of 1,234".
	Page         int
	TotalEntries int
	// UpdatedAt is when the leaderboard was last updated, e.g. "11/26/2026 20:25 UTC".
	UpdatedAt string

	// memberHeading replaces the "Member" column heading when it's set.
	memberHeading string
}

type LeaderboardRow struct {
	Rank int
	// Avatar is the member's avatar; a placeholder is drawn when nil.
	Avatar image.Image
	Name   string
	Value  int
	// Left is set for members who are no longer in the server. Their row is greyed out.
	Left bool
	// Inactive is set for members who haven't been active in a long time. Their row is greyed out
	// like a member who left, but their name is still shown.
	Inactive bool
}

// leaderboard_default's geometry, in Figma pixels.
const (
	leaderboardWidth   = 793
	leaderboardPadding = 30
	leaderboardRadius  = 30
	leaderboardGap     = 25

	// the server banner, like osu!'s page banners: the art stays sharp but is washed toward the
	// card's colour (a little more at the left and right edges), then blends into the card from
	// bannerFadeFrom of the way down until it's gone at bannerHeight, just above the first row.
	//
	// Banners vary a lot, so each one is evened out first: its colours are kept at
	// bannerSaturation, and it's washed just enough that it averages bannerLuminance (0–1). A
	// bright banner is washed more than a dark one, between bannerMinTint and bannerMaxTint.
	bannerHeight     = 165
	bannerFadeFrom   = 0.35
	bannerSaturation = 0.7
	bannerLuminance  = 0.3
	bannerMinTint    = 0.3
	bannerMaxTint    = 0.85
	bannerEdgeTint   = 0.15

	// header
	serverIconSize   = 80
	serverIconRadius = 20
	headerGap        = 17 // between the icon, the server info and the reset pill

	resetPillHeight = 44
	resetPillPadX   = 15
	resetPillGap    = 10

	// table
	tableHeaderHeight = 27
	tableGap          = 10 // between the column headings and the first row
	rowHeight         = 48
	rowGap            = 5
	rowPadX           = 15
	rowPadY           = 12
	rowAvatar         = 24

	// footer
	footerHeight = 17
	footerPadX   = rowPadX // lines up with the table's columns
	footerGap    = 10      // between the page, the dot and the row count
	footerDot    = 4
)

var (
	serverNameStyle = textStyle{displayExtraBold, 24}
	periodStyle     = textStyle{displaySemiBold, 18}
	resetStyle      = textStyle{displaySemiBold, 18}
	columnStyle     = textStyle{displaySemiBold, 20}
	rowRankStyle    = textStyle{displayBlack, 20}
	rowStyle        = textStyle{displaySemiBold, 20}
	footerStyle     = textStyle{displaySemiBold, 14}

	rowHighlight = hex("#17181e")
	resetFill    = hex("#0e0f18")
	resetBorder  = hex("#2a2b3b")
)

// fadedRowOpacity is how visible the rows of members who left the server, or who haven't been
// active in a long time, are.
const fadedRowOpacity = 0.4

// margin gives the leaderboard an extra unit of padding on the left and right.
func (l LeaderboardCard) margin() (x, y float64) {
	return Margin + 1, Margin
}

func (l LeaderboardCard) Layout(f *Fonts) (float64, float64, func(ctx *canvas.Context)) {
	n := float64(len(l.Rows))
	tableH := tableHeaderHeight + tableGap + n*rowHeight + math.Max(0, n-1)*rowGap
	h := leaderboardPadding + serverIconSize + leaderboardGap + tableH + leaderboardGap + footerHeight + leaderboardPadding
	w := float64(leaderboardWidth)

	return w, h, func(ctx *canvas.Context) {
		card := Rect{0, 0, w, h}
		bg, backdrop := bannerBackground(w, h, l.GuildBanner, bannerHeight)
		drawImage(ctx, bg, card)
		strokeRoundRect(ctx, card, leaderboardRadius, 1, cardBorder)

		inner := card.Inset(leaderboardPadding)
		l.drawHeader(ctx, f, Rect{inner.X, inner.Y, inner.W, serverIconSize}, backdrop)
		tableY := inner.Y + serverIconSize + leaderboardGap
		l.drawTable(ctx, f, Rect{inner.X, tableY, inner.W, tableH})
		l.drawFooter(ctx, f, Rect{inner.X, tableY + tableH + leaderboardGap, inner.W, footerHeight})
	}
}

// bannerBackground is a w×h card's background with a server banner drawn across its top, fading
// out by bannerH (see bannerHeight). It also returns the background as the header's backdrop,
// which the header's pill blurs behind itself, or nil when there's no banner.
func bannerBackground(w, h float64, banner image.Image, bannerH float64) (bg, backdrop *image.RGBA) {
	bg = cardBackground(w, h, leaderboardRadius, 0.5)
	if banner == nil {
		return bg, nil
	}

	washed := washedBanner(banner, w, math.Min(bannerH, h), leaderboardRadius)
	draw.Draw(bg, washed.Bounds(), washed, image.Point{}, draw.Over)
	return bg, bg
}

// washedBanner crops a banner to cover w×h with its top corners rounded to radius, evens it out,
// washes it toward the card's colour and fades it out toward the bottom (see bannerHeight).
func washedBanner(banner image.Image, w, h, radius float64) *image.RGBA {
	pw, ph := int(math.Ceil(w*bgScale)), int(math.Ceil(h*bgScale))
	img := cover(banner, pw, ph)
	base := [3]float64{float64(cardBase.R), float64(cardBase.G), float64(cardBase.B)}
	luma := func(r, g, b float64) float64 { return 0.299*r + 0.587*g + 0.114*b }

	// desaturate, and find how bright the banner is on average.
	var sum float64
	for i := 0; i+3 < len(img.Pix); i += 4 {
		p := img.Pix[i : i+3 : i+3]
		r, g, b := float64(p[0]), float64(p[1]), float64(p[2])
		l := luma(r, g, b)
		for c, v := range [3]float64{r, g, b} {
			p[c] = uint8(math.Max(0, math.Min(255, l+(v-l)*bannerSaturation)) + 0.5)
		}
		sum += l
	}
	mean := sum / float64(pw*ph)

	// wash it just enough to average bannerLuminance: mean*(1-k) + baseLuma*k = target.
	tint := bannerMinTint
	if baseLuma, target := luma(base[0], base[1], base[2]), bannerLuminance*255; mean > baseLuma {
		tint = math.Max(bannerMinTint, math.Min(bannerMaxTint, (mean-target)/(mean-baseLuma)))
	}

	// how far each column is washed, easing up toward the edges.
	tints := make([]float64, pw)
	for x := range tints {
		dx := (float64(x)+0.5)/float64(pw)*2 - 1
		tints[x] = math.Min(1, tint+bannerEdgeTint*dx*dx)
	}

	for y := 0; y < ph; y++ {
		// solid at the top, then eases out to clear.
		t := math.Max(0, math.Min(1, ((float64(y)+0.5)/float64(ph)-bannerFadeFrom)/(1-bannerFadeFrom)))
		a := 1 - t*t*(3-2*t)

		for x := 0; x < pw; x++ {
			i := img.PixOffset(x, y)
			k := tints[x]
			// RGBA is premultiplied, so the colour scales with the opacity too.
			for c := range 3 {
				img.Pix[i+c] = uint8((float64(img.Pix[i+c])*(1-k)+base[c]*k)*a + 0.5)
			}
			img.Pix[i+3] = uint8(255*a + 0.5)
		}
	}

	return roundCorners(img, radius*bgScale)
}

// drawFooter draws "Page 1 • Showing 15 of 1,234" on the left and when it was last updated on the right.
func (l LeaderboardCard) drawFooter(ctx *canvas.Context, f *Fonts, r Rect) {
	left := []string{
		fmt.Sprintf("Page %s", commas(l.Page)),
		fmt.Sprintf("Showing %s of %s", commas(len(l.Rows)), commas(l.TotalEntries)),
	}

	updated := ""
	if l.UpdatedAt != "" {
		updated = "Last Updated: " + l.UpdatedAt
	}

	drawCardFooter(ctx, f, r, left, updated)
}

// drawHeader draws the server icon, name and period on the left and the reset pill on the right.
// backdrop is the card's background with the banner drawn in, or nil when there's no banner.
func (l LeaderboardCard) drawHeader(ctx *canvas.Context, f *Fonts, r Rect, backdrop *image.RGBA) {
	loadImages()

	h := cardHeader{icon: l.GuildIcon, title: l.GuildName, subtitle: l.Period, backdrop: backdrop}
	if l.ResetsIn != "" {
		h.pill = &headerPill{text: l.ResetsIn, image: images.clock}
	}
	h.draw(ctx, f, r)
}

// drawTable draws the column headings and the rows, highlighting every other row from the first.
func (l LeaderboardCard) drawTable(ctx *canvas.Context, f *Fonts, r Rect) {
	// columns, from the left edge of the table. The "Member" heading lines up with the avatars.
	const (
		memberX    = 135
		valueRight = 718
		nameMaxW   = 257.5
	)

	headingBase := f.baseline(r.Y-1, 24, columnStyle)
	f.text(ctx, "#", r.X+rowPadX, headingBase, columnStyle, white, alignLeft)
	memberHeading := l.memberHeading
	if memberHeading == "" {
		memberHeading = "Member"
	}
	f.text(ctx, memberHeading, r.X+memberX, headingBase, columnStyle, white, alignLeft)
	f.text(ctx, l.ValueLabel, r.X+valueRight, headingBase, columnStyle, white, alignRight)

	y := r.Y + tableHeaderHeight + tableGap
	for i, row := range l.Rows {
		box := Rect{r.X, y, r.W, rowHeight}
		if i%2 == 0 {
			fillRoundRect(ctx, box, rowHeight/2, solid(rowHighlight))
		}

		// members who left or have been inactive for a long time are faded out, with a greyscale
		// avatar.
		faded := row.Left || row.Inactive
		textCol, avatarOpacity := color.Color(white), 1.0
		if faded {
			textCol, avatarOpacity = alpha(white, fadedRowOpacity), fadedRowOpacity
		}

		textTop := y + rowPadY
		f.text(ctx, rankText(row.Rank), r.X+rowPadX, f.centredBaseline(y, rowHeight, rowRankStyle), rowRankStyle, textCol, alignLeft)

		avatar := Rect{r.X + memberX, textTop, rowAvatar, rowAvatar}
		if row.Avatar != nil {
			img := roundCorners(coverSquare(row.Avatar, rowAvatar*Scale), rowAvatar/2*Scale)
			if faded {
				img = greyOut(img, avatarOpacity)
			}
			drawImage(ctx, img, avatar)
		} else {
			fillRoundRect(ctx, avatar, rowAvatar/2, solid(alpha(hex("#5865f2"), avatarOpacity)))
		}

		base := f.centredBaseline(y, rowHeight, rowStyle)
		f.text(ctx, f.truncate(row.Name, rowStyle, nameMaxW), avatar.Right()+5, base, rowStyle, textCol, alignLeft)
		f.text(ctx, commas(row.Value), r.X+valueRight, base, rowStyle, textCol, alignRight)

		y += rowHeight + rowGap
	}
}
