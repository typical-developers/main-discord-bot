package render

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tdewolff/canvas"
)

// Emoji are drawn with Twemoji (graphics CC-BY 4.0, https://github.com/jdecked/twemoji),
// downloaded from its CDN the first time each one is needed and kept in memory. The version is
// pinned, so an image never changes once it's downloaded.
const twemojiURL = "https://cdn.jsdelivr.net/gh/jdecked/twemoji@v17.0.3/assets/72x72/%s.png"

const (
	// how many different emoji are remembered. Twemoji has about 3,800; past this, emoji that
	// haven't been downloaded yet are drawn as plain text.
	maxEmoji = 1000
	// how many emoji are downloaded at once.
	emojiDownloads = 8
)

// An emoji's size relative to the font size: the image's side, and how much of the line it takes
// up. Its centre sits emojiRaise above the baseline, about half of Fixel's cap height.
const (
	emojiSize    = 1.15
	emojiAdvance = 1.3
	emojiRaise   = 0.36
)

// emojiImages holds the downloaded emoji, by Twemoji code. A nil image means Twemoji has no image
// for that code (e.g. ★), so it's drawn as text without asking again. Entries are never removed,
// so text measures the same every time it's laid out.
var emojiImages = struct {
	sync.RWMutex
	m map[string]image.Image
}{m: map[string]image.Image{}}

func lookupEmoji(code string) (img image.Image, known bool) {
	emojiImages.RLock()
	defer emojiImages.RUnlock()
	img, known = emojiImages.m[code]
	return img, known
}

func storeEmoji(code string, img image.Image) {
	emojiImages.Lock()
	defer emojiImages.Unlock()
	if len(emojiImages.m) < maxEmoji {
		emojiImages.m[code] = img
	}
}

// PrefetchEmoji downloads the images for the emoji in texts that haven't been downloaded yet.
// Cards draw emoji from what's already been downloaded, and draw any others (including ones that
// failed to download) as plain text. Prefetch does this along with fetching fallback fonts.
func PrefetchEmoji(ctx context.Context, texts ...string) {
	need := map[string]struct{}{}
	for _, text := range texts {
		for _, seg := range splitEmoji(text) {
			if seg.code == "" {
				continue
			}
			if _, known := lookupEmoji(seg.code); !known {
				need[seg.code] = struct{}{}
			}
		}
	}

	var wg sync.WaitGroup
	slots := make(chan struct{}, emojiDownloads)
	for code := range need {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()

			img, err := fetchTwemoji(ctx, code)
			if err != nil {
				// not remembered, so it's tried again next time.
				slog.Warn("failed to fetch emoji", slog.String("code", code), slog.Any("err", err))
				return
			}
			storeEmoji(code, img)
		})
	}
	wg.Wait()
}

var errNoTwemoji = errors.New("twemoji has no image for this emoji")

// fetchTwemoji downloads an emoji's image, or returns nil when Twemoji has none. ZWJ sequences
// are named with their variation selectors, but a few are only published without them, so those
// are tried both ways.
func fetchTwemoji(ctx context.Context, code string) (image.Image, error) {
	img, err := fetchTwemojiFile(ctx, code)
	if errors.Is(err, errNoTwemoji) {
		if stripped := strings.ReplaceAll(code, "-fe0f", ""); stripped != code {
			img, err = fetchTwemojiFile(ctx, stripped)
		}
	}

	if errors.Is(err, errNoTwemoji) {
		return nil, nil
	}
	return img, err
}

func fetchTwemojiFile(ctx context.Context, code string) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(twemojiURL, code), nil)
	if err != nil {
		return nil, err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errNoTwemoji
	default:
		return nil, fmt.Errorf("fetch emoji %s: %s", code, resp.Status)
	}

	img, _, err := image.Decode(io.LimitReader(resp.Body, maxImageBytes))
	return img, err
}

// emojiSegment is a piece of text: either plain text, or one emoji with its Twemoji code (the
// code points in hex, joined with dashes, e.g. "1f44d-1f3fd" for 👍🏽).
type emojiSegment struct {
	text string
	code string
}

// splitEmoji splits s into plain text and emoji. Emoji include skin tones, flags, keycaps and
// ZWJ sequences (👨‍👩‍👧), each kept whole.
func splitEmoji(s string) []emojiSegment {
	// most text has no emoji at all.
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= 0xA9 }) &&
		!strings.ContainsRune(s, 0x20E3) {
		return []emojiSegment{{text: s}}
	}

	rs := []rune(s)
	var segs []emojiSegment
	plain := 0
	for i := 0; i < len(rs); {
		n := emojiLen(rs[i:])
		if n == 0 {
			i++
			continue
		}

		if i > plain {
			segs = append(segs, emojiSegment{text: string(rs[plain:i])})
		}
		segs = append(segs, emojiSegment{text: string(rs[i : i+n]), code: twemojiCode(rs[i : i+n])})
		i += n
		plain = i
	}
	if plain < len(rs) {
		segs = append(segs, emojiSegment{text: string(rs[plain:])})
	}

	return segs
}

const (
	zwj               = 0x200D
	textPresentation  = 0xFE0E
	emojiPresentation = 0xFE0F
	keycap            = 0x20E3
)

// emojiLen returns how many runes the emoji at the start of rs takes, or 0 if it doesn't start
// with one.
func emojiLen(rs []rune) int {
	at := func(i int) rune {
		if i < len(rs) {
			return rs[i]
		}
		return 0
	}

	switch r := rs[0]; {
	case isRegionalIndicator(r):
		// flags are pairs of regional indicators: 🇺🇸.
		if isRegionalIndicator(at(1)) {
			return 2
		}
		return 0
	case r == '#' || r == '*' || (r >= '0' && r <= '9'):
		// keycaps: 1️⃣.
		if at(1) == emojiPresentation && at(2) == keycap {
			return 3
		}
		if at(1) == keycap {
			return 2
		}
		return 0
	case r == 0xA9 || r == 0xAE || r == 0x2122:
		// ©, ® and ™ are only emoji with the emoji variation selector: ©️.
		if at(1) != emojiPresentation {
			return 0
		}
	case !isPictographic(r):
		return 0
	}

	// the text variation selector asks for the symbol, not the emoji: ☺︎.
	if at(1) == textPresentation {
		return 0
	}

	n := 1
	for n < len(rs) {
		c := rs[n]
		if c == emojiPresentation || c == keycap || isSkinTone(c) || isTag(c) {
			n++
			continue
		}
		if c == zwj && isPictographic(at(n+1)) {
			n += 2
			continue
		}
		break
	}
	return n
}

// twemojiCode names an emoji the way Twemoji does: its code points in lowercase hex, joined with
// dashes, leaving out emoji variation selectors unless it's a ZWJ sequence.
func twemojiCode(emoji []rune) string {
	keepVS := slices.Contains(emoji, zwj)

	parts := make([]string, 0, len(emoji))
	for _, r := range emoji {
		if r == emojiPresentation && !keepVS {
			continue
		}
		parts = append(parts, strconv.FormatInt(int64(r), 16))
	}
	return strings.Join(parts, "-")
}

func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }
func isSkinTone(r rune) bool          { return r >= 0x1F3FB && r <= 0x1F3FF }

// isTag is for the tag characters in subdivision flags: 🏴󠁧󠁢󠁳󠁣󠁴󠁿.
func isTag(r rune) bool { return r >= 0xE0020 && r <= 0xE007F }

// isPictographic reports whether r can start an emoji. It's a little broader than Unicode's
// emoji list (most of the Miscellaneous Symbols and Dingbats blocks are included), since anything
// Twemoji has no image for is drawn as text anyway.
func isPictographic(r rune) bool {
	if r >= 0x1F000 && r <= 0x1FAFF {
		return !isRegionalIndicator(r)
	}
	for _, rg := range bmpEmoji {
		if r >= rg[0] && r <= rg[1] {
			return true
		}
	}
	return false
}

// bmpEmoji are the emoji below U+1F000, other than ©, ®, ™ and keycaps.
var bmpEmoji = [][2]rune{
	{0x203C, 0x203C}, {0x2049, 0x2049}, {0x2139, 0x2139}, {0x2194, 0x2199}, {0x21A9, 0x21AA},
	{0x231A, 0x231B}, {0x2328, 0x2328}, {0x23CF, 0x23CF}, {0x23E9, 0x23F3}, {0x23F8, 0x23FA},
	{0x24C2, 0x24C2}, {0x25AA, 0x25AB}, {0x25B6, 0x25B6}, {0x25C0, 0x25C0}, {0x25FB, 0x25FE},
	{0x2600, 0x27BF}, {0x2934, 0x2935}, {0x2B05, 0x2B07}, {0x2B1B, 0x2B1C}, {0x2B50, 0x2B50},
	{0x2B55, 0x2B55}, {0x3030, 0x3030}, {0x303D, 0x303D}, {0x3297, 0x3297}, {0x3299, 0x3299},
}

// textRun is a piece of a line of text: plain text in one font, or an emoji drawn as an image.
type textRun struct {
	text  string
	font  *loadedFont
	emoji image.Image
}

// textRuns splits str into the emoji that have images, and plain text split by font (see
// splitFonts). Emoji without an image stay in the text.
func (f *Fonts) textRuns(str string, s textStyle) []textRun {
	var (
		runs  []textRun
		plain strings.Builder
	)
	flush := func() {
		if plain.Len() > 0 {
			runs = append(runs, f.splitFonts(plain.String(), s)...)
			plain.Reset()
		}
	}

	for _, seg := range splitEmoji(str) {
		if seg.code != "" {
			if img, _ := lookupEmoji(seg.code); img != nil {
				flush()
				runs = append(runs, textRun{text: seg.text, emoji: img})
				continue
			}
		}
		plain.WriteString(seg.text)
	}
	flush()
	return runs
}

// drawEmoji draws an emoji image as a square of side size, centred on (cx, cy).
func drawEmoji(ctx *canvas.Context, img image.Image, cx, cy, size float64) {
	px := int(math.Round(size * Scale))
	drawImage(ctx, coverSquare(img, px), Rect{cx - size/2, cy - size/2, size, size})
}
