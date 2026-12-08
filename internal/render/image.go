package render

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math"
	"net/http"
	"time"

	xdraw "golang.org/x/image/draw"

	// Register decoders for image.Decode.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

const maxImageBytes = 10 << 20 // 10 MB

var httpClient = &http.Client{Timeout: time.Second * 15}

// FetchImage downloads and decodes an image (PNG, JPEG or GIF).
func FetchImage(ctx context.Context, url string) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: %s", url, resp.Status)
	}

	img, _, err := image.Decode(io.LimitReader(resp.Body, maxImageBytes))
	if err != nil {
		return nil, err
	}

	return img, nil
}

// coverSquare crops img to a centred square and scales it to size×size pixels.
func coverSquare(img image.Image, size int) *image.RGBA {
	return cover(img, size, size)
}

// cover scales img to fill w×h pixels, cropping the overflow evenly (CSS background-size: cover).
func cover(img image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	b := img.Bounds()
	if b.Empty() || w <= 0 || h <= 0 {
		return dst
	}

	s := math.Max(float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy()))
	srcW, srcH := float64(w)/s, float64(h)/s
	x0 := float64(b.Min.X) + (float64(b.Dx())-srcW)/2
	y0 := float64(b.Min.Y) + (float64(b.Dy())-srcH)/2
	src := image.Rect(int(x0), int(y0), int(x0+srcW+0.5), int(y0+srcH+0.5)).Intersect(b)

	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, src, xdraw.Src, nil)
	return dst
}

// roundCorners makes the corners of img transparent outside a radius of r pixels, anti-aliased.
// It's used instead of clipping, which tdewolff doesn't support.
func roundCorners(img *image.RGBA, r float64) *image.RGBA {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	r = math.Min(r, math.Min(w, h)/2)

	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			px, py := float64(x)+0.5, float64(y)+0.5

			// distance from the nearest corner's circle centre, only inside the corner squares.
			cx, cy := px, py
			switch {
			case px < r:
				cx = r
			case px > w-r:
				cx = w - r
			}
			switch {
			case py < r:
				cy = r
			case py > h-r:
				cy = h - r
			}
			if cx == px || cy == py {
				continue
			}

			coverage := math.Max(0, math.Min(1, r-math.Hypot(px-cx, py-cy)+0.5))
			if coverage >= 1 {
				continue
			}

			// RGBA is premultiplied, so every channel scales with the coverage.
			i := img.PixOffset(b.Min.X+x, b.Min.Y+y)
			for c := range 4 {
				img.Pix[i+c] = uint8(float64(img.Pix[i+c])*coverage + 0.5)
			}
		}
	}

	return img
}

// greyOut turns img to greyscale and fades it to opacity, in place.
func greyOut(img *image.RGBA, opacity float64) *image.RGBA {
	for i := 0; i+3 < len(img.Pix); i += 4 {
		p := img.Pix[i : i+4 : i+4]
		// Rec. 601 luma. RGBA is premultiplied, so the grey stays within the alpha.
		grey := 0.299*float64(p[0]) + 0.587*float64(p[1]) + 0.114*float64(p[2])
		g := uint8(grey*opacity + 0.5)
		p[0], p[1], p[2] = g, g, g
		p[3] = uint8(float64(p[3])*opacity + 0.5)
	}
	return img
}

// blur approximates a gaussian blur of the given radius in pixels with three box blurs. The
// result has the same bounds as img; pixels past its edges repeat the nearest edge pixel.
func blur(img *image.RGBA, radius int) *image.RGBA {
	b := img.Bounds()
	src := image.NewRGBA(b)
	draw.Draw(src, b, img, b.Min, draw.Src)
	if radius < 1 || b.Empty() {
		return src
	}

	// each pass is a box a third of the radius wide, so three add up to about the radius.
	r := max(1, radius/3)
	tmp := image.NewRGBA(b)
	for range 3 {
		boxBlur(tmp, src, r, true)
		boxBlur(src, tmp, r, false)
	}
	return src
}

// boxBlur averages each pixel of src with the r pixels either side of it, along rows when
// horizontal or columns otherwise, into dst.
func boxBlur(dst, src *image.RGBA, r int, horizontal bool) {
	b := src.Bounds()
	lines, length := b.Dy(), b.Dx()
	if !horizontal {
		lines, length = b.Dx(), b.Dy()
	}
	at := func(img *image.RGBA, line, i int) int {
		i = max(0, min(length-1, i))
		if horizontal {
			return img.PixOffset(b.Min.X+i, b.Min.Y+line)
		}
		return img.PixOffset(b.Min.X+line, b.Min.Y+i)
	}

	n := 2*r + 1
	for line := range lines {
		var sum [4]int
		for i := -r; i <= r; i++ {
			p := at(src, line, i)
			for c := range 4 {
				sum[c] += int(src.Pix[p+c])
			}
		}
		for i := range length {
			o := at(dst, line, i)
			for c := range 4 {
				dst.Pix[o+c] = uint8((sum[c] + n/2) / n)
			}
			in, out := at(src, line, i+r+1), at(src, line, i-r)
			for c := range 4 {
				sum[c] += int(src.Pix[in+c]) - int(src.Pix[out+c])
			}
		}
	}
}

// fillVertical paints dst with a top-to-bottom gradient over what's already there.
func fillVertical(dst *image.RGBA, stops []gradientStop) {
	b := dst.Bounds()
	h := float64(b.Dy())
	for y := 0; y < b.Dy(); y++ {
		c := sampleStops(stops, (float64(y)+0.5)/h)
		line := image.Rect(b.Min.X, b.Min.Y+y, b.Max.X, b.Min.Y+y+1)
		draw.Draw(dst, line, image.NewUniform(c), image.Point{}, draw.Over)
	}
}

// sampleStops returns the gradient's colour at t (0–1), interpolating premultiplied values.
func sampleStops(stops []gradientStop, t float64) color.RGBA {
	if len(stops) == 0 {
		return transparent
	}
	if t <= stops[0].t {
		return stops[0].c
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].t {
			a, b := stops[i-1], stops[i]
			k := (t - a.t) / (b.t - a.t)
			lerp := func(x, y uint8) uint8 { return uint8(float64(x)*(1-k) + float64(y)*k + 0.5) }
			return color.RGBA{lerp(a.c.R, b.c.R), lerp(a.c.G, b.c.G), lerp(a.c.B, b.c.B), lerp(a.c.A, b.c.A)}
		}
	}
	return stops[len(stops)-1].c
}
