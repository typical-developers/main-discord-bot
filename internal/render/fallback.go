package render

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Fixel only covers Latin and Cyrillic. Anything else (Greek, Arabic, Hebrew, Thai, Indic scripts,
// Chinese, Japanese, Korean, symbols, the "𝓯𝓪𝓷𝓬𝔂" letters people put in their names...) is drawn
// with a Noto fallback font (SIL Open Font License, https://notofonts.github.io).
//
// Like Twemoji, the fallback fonts are downloaded the first time they're needed and kept in memory,
// so the binary stays small: Noto Sans CJK alone is ~17 MB per weight. The URLs are pinned to a
// commit, so a font never changes once it's downloaded.
const (
	notoCommit = "4272183ef30d39ced259afe9a8bc647ede14ceaf" // notofonts/notofonts.github.io
	cjkCommit  = "f8d157532fbfaeda587e826d4cd5b21a49186f7c" // notofonts/noto-cjk

	// how many fonts are downloaded at once.
	fontDownloads = 4
	// the largest font file accepted. Noto Sans CJK Black is the biggest used, at ~17.8 MB.
	maxFontBytes = 32 << 20
	// how long a single font download may take. It's independent of the request that started
	// it, so a slow CJK download still finishes (and is cached) if that request gives up.
	fontDownloadTimeout = 2 * time.Minute
)

// fontClient has no overall timeout of its own: the CJK fonts are large, so each download is
// bounded by fontDownloadTimeout instead.
var fontClient = &http.Client{}

type weight int

const (
	regular   weight = 400
	semiBold  weight = 600
	bold      weight = 700
	extraBold weight = 800
	black     weight = 900
)

var weightNames = map[weight]string{
	regular:   "Regular",
	semiBold:  "SemiBold",
	bold:      "Bold",
	extraBold: "ExtraBold",
	black:     "Black",
}

// fontWeights is each Fixel font's weight, which fallback fonts are matched to.
var fontWeights = map[fontID]weight{
	displaySemiBold:  semiBold,
	displayBold:      bold,
	displayExtraBold: extraBold,
	displayBlack:     black,
	textRegular:      regular,
	textBold:         bold,
	textBlack:        black,
}

// fallbackFont is a font used for characters Fixel doesn't have.
type fallbackFont struct {
	name    string
	url     func(w weight) string
	weights []weight
	// covers reports whether the font is worth trying for r. Only fonts that cover a character
	// are downloaded for it, and the font's own character map then has the final say.
	covers func(r rune) bool
}

var allWeights = []weight{regular, semiBold, bold, extraBold, black}

// noto is a font from notofonts.github.io, which publishes every weight of most fonts.
func noto(name string, weights []weight, covers func(r rune) bool) *fallbackFont {
	return &fallbackFont{
		name: name,
		url: func(w weight) string {
			return fmt.Sprintf("https://raw.githubusercontent.com/notofonts/notofonts.github.io/%s/fonts/%s/hinted/ttf/%s-%s.ttf",
				notoCommit, name, name, weightNames[w])
		},
		weights: weights,
		covers:  covers,
	}
}

// script covers the characters of the given Unicode scripts.
func script(tables ...*unicode.RangeTable) func(r rune) bool {
	return func(r rune) bool { return unicode.In(r, tables...) }
}

// ranges covers the characters in the given inclusive ranges.
func ranges(rs ...[2]rune) func(r rune) bool {
	return func(r rune) bool {
		for _, rg := range rs {
			if r >= rg[0] && r <= rg[1] {
				return true
			}
		}
		return false
	}
}

// fallbacks are tried in order: the first that has a character draws it.
var fallbacks = []*fallbackFont{
	// Greek, Vietnamese, IPA, combining accents and the rest of Latin.
	noto("NotoSans", allWeights, func(r rune) bool {
		return unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Inherited) ||
			ranges([2]rune{0x00A0, 0x00FF}, [2]rune{0x2000, 0x20CF}, [2]rune{0x2100, 0x218F})(r)
	}),

	noto("NotoSansArabic", allWeights, script(unicode.Arabic)),
	noto("NotoSansHebrew", allWeights, script(unicode.Hebrew)),
	noto("NotoSansThai", allWeights, script(unicode.Thai)),
	noto("NotoSansLao", allWeights, script(unicode.Lao)),
	noto("NotoSansKhmer", allWeights, script(unicode.Khmer)),
	noto("NotoSansMyanmar", allWeights, script(unicode.Myanmar)),
	noto("NotoSansDevanagari", allWeights, script(unicode.Devanagari)),
	noto("NotoSansBengali", allWeights, script(unicode.Bengali)),
	noto("NotoSansGurmukhi", allWeights, script(unicode.Gurmukhi)),
	noto("NotoSansGujarati", allWeights, script(unicode.Gujarati)),
	noto("NotoSansTamil", allWeights, script(unicode.Tamil)),
	noto("NotoSansTelugu", allWeights, script(unicode.Telugu)),
	noto("NotoSansKannada", allWeights, script(unicode.Kannada)),
	noto("NotoSansMalayalam", allWeights, script(unicode.Malayalam)),
	noto("NotoSansSinhala", allWeights, script(unicode.Sinhala)),
	noto("NotoSansArmenian", allWeights, script(unicode.Armenian)),
	noto("NotoSansGeorgian", allWeights, script(unicode.Georgian)),
	noto("NotoSansEthiopic", allWeights, script(unicode.Ethiopic)),

	// Chinese, Japanese and Korean. One font covers all three; it's the Japanese edition, so
	// shared Han characters take their Japanese forms. Each weight is ~17 MB, so only two are
	// used: everything up to SemiBold gets Bold, and heavier text gets Black.
	{
		name: "NotoSansCJKjp",
		url: func(w weight) string {
			return fmt.Sprintf("https://raw.githubusercontent.com/notofonts/noto-cjk/%s/Sans/OTF/Japanese/NotoSansCJKjp-%s.otf",
				cjkCommit, weightNames[w])
		},
		weights: []weight{bold, black},
		covers: func(r rune) bool {
			return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo) ||
				ranges([2]rune{0x3000, 0x303F}, [2]rune{0x3200, 0x33FF}, [2]rune{0xFF00, 0xFFEF})(r)
		},
	},

	// arrows, technical symbols, circled letters (ⓐ), box drawing, shapes, ★ and dingbats.
	noto("NotoSansSymbols", allWeights, ranges(
		[2]rune{0x2190, 0x21FF}, [2]rune{0x2300, 0x23FF}, [2]rune{0x2460, 0x27BF}, [2]rune{0x1F100, 0x1F1FF},
	)),
	// mathematical letters (𝓯𝓪𝓷𝓬𝔂, 𝐛𝐨𝐥𝐝, 𝕕𝕠𝕦𝕓𝕝𝕖) and operators. Only published in Regular.
	noto("NotoSansMath", []weight{regular}, ranges(
		[2]rune{0x1D400, 0x1D7FF}, [2]rune{0x2100, 0x214F}, [2]rune{0x2190, 0x22FF},
		[2]rune{0x27C0, 0x27FF}, [2]rune{0x2900, 0x2AFF},
	)),
	// everything else symbolic: braille, more arrows and shapes, game pieces, legacy computing.
	noto("NotoSansSymbols2", []weight{regular}, ranges(
		[2]rune{0x2190, 0x2BFF}, [2]rune{0x1F000, 0x1FBFF},
	)),
}

// nearestWeight returns the weight of fb closest to w, preferring the heavier on a tie.
func (fb *fallbackFont) nearestWeight(w weight, available func(weight) bool) (weight, bool) {
	best, found := weight(0), false
	for _, cand := range fb.weights {
		if available != nil && !available(cand) {
			continue
		}
		if !found || absWeight(cand-w) < absWeight(best-w) || (absWeight(cand-w) == absWeight(best-w) && cand > best) {
			best, found = cand, true
		}
	}
	return best, found
}

func absWeight(w weight) weight {
	if w < 0 {
		return -w
	}
	return w
}

type fallbackKey struct {
	font   *fallbackFont
	weight weight
}

// fallbackFonts holds the downloaded fallback fonts. A key in missing has no file to download
// (e.g. a weight that isn't published), so it isn't asked for again. Fonts are never removed, so
// text measures the same every time it's laid out.
var fallbackFonts = struct {
	sync.RWMutex
	loaded   map[fallbackKey]*loadedFont
	missing  map[fallbackKey]bool
	inflight map[fallbackKey]chan struct{}
}{
	loaded:   map[fallbackKey]*loadedFont{},
	missing:  map[fallbackKey]bool{},
	inflight: map[fallbackKey]chan struct{}{},
}

// fallbackFor returns the downloaded fallback font, closest to weight w, that has r, or nil if
// none does.
func fallbackFor(r rune, w weight) *loadedFont {
	fallbackFonts.RLock()
	defer fallbackFonts.RUnlock()

	for _, fb := range fallbacks {
		if !fb.covers(r) {
			continue
		}
		near, ok := fb.nearestWeight(w, func(cand weight) bool {
			return fallbackFonts.loaded[fallbackKey{fb, cand}] != nil
		})
		if !ok {
			continue
		}
		if lf := fallbackFonts.loaded[fallbackKey{fb, near}]; lf.has(r) {
			return lf
		}
	}
	return nil
}

// hasFallback reports whether a downloaded weight of fb has r.
func hasFallback(fb *fallbackFont, r rune) bool {
	fallbackFonts.RLock()
	defer fallbackFonts.RUnlock()
	for _, w := range fb.weights {
		if lf := fallbackFonts.loaded[fallbackKey{fb, w}]; lf != nil && lf.has(r) {
			return true
		}
	}
	return false
}

// Prefetch downloads what's needed to draw texts that hasn't been downloaded yet: emoji images
// and fallback fonts. Call it before drawing a card with those texts.
func Prefetch(ctx context.Context, texts ...string) {
	var wg sync.WaitGroup
	wg.Go(func() { PrefetchEmoji(ctx, texts...) })
	wg.Go(func() { PrefetchFonts(ctx, texts...) })
	wg.Wait()
}

// PrefetchFonts downloads the fallback fonts for the characters in texts that Fixel doesn't have.
// Cards draw with the fonts that have already been downloaded, and draw any other characters with
// Fixel (as a missing-glyph box), so call it before drawing a card with those texts.
//
// It returns once the fonts are downloaded or ctx is done. Downloads carry on after ctx is done,
// so the fonts are ready for the next card.
func PrefetchFonts(ctx context.Context, texts ...string) {
	fonts, err := DefaultFonts()
	if err != nil {
		return
	}

	need := map[fallbackKey]struct{}{}
	seen := map[rune]bool{}
	for _, text := range texts {
		for _, seg := range splitEmoji(text) {
			for _, r := range seg.text {
				// emoji are drawn as images, and the rest aren't drawn at all.
				if seen[r] || ignorable(r) || unicode.IsSpace(r) || (seg.code != "" && r >= 0x1F000) {
					continue
				}
				seen[r] = true

				if fonts.primaryHas(r) {
					continue
				}
				for _, fb := range fallbacks {
					if !fb.covers(r) {
						continue
					}
					// an earlier font that's already downloaded has it, so later ones aren't needed.
					if hasFallback(fb, r) {
						break
					}
					for _, w := range allWeights {
						if near, ok := fb.nearestWeight(w, nil); ok {
							need[fallbackKey{fb, near}] = struct{}{}
						}
					}
				}
			}
		}
	}

	var waits []chan struct{}
	for key := range need {
		if done := startFontDownload(key); done != nil {
			waits = append(waits, done)
		}
	}
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			return
		}
	}
}

var fontSlots = make(chan struct{}, fontDownloads)

// startFontDownload starts downloading a fallback font unless it's already downloaded, known to be
// missing, or being downloaded. It returns a channel that's closed when the download is over, or
// nil if there's nothing to wait for.
func startFontDownload(key fallbackKey) chan struct{} {
	fallbackFonts.Lock()
	defer fallbackFonts.Unlock()

	if fallbackFonts.loaded[key] != nil || fallbackFonts.missing[key] {
		return nil
	}
	if done, ok := fallbackFonts.inflight[key]; ok {
		return done
	}

	done := make(chan struct{})
	fallbackFonts.inflight[key] = done
	go func() {
		defer close(done)
		lf, err := downloadFont(key)

		fallbackFonts.Lock()
		delete(fallbackFonts.inflight, key)
		switch {
		case errors.Is(err, errNoFontFile):
			fallbackFonts.missing[key] = true
		case err == nil:
			fallbackFonts.loaded[key] = lf
		}
		fallbackFonts.Unlock()

		switch {
		case errors.Is(err, errNoFontFile):
			slog.Warn("fallback font has no such weight", slog.String("font", key.font.name), slog.Int("weight", int(key.weight)))
			// Regular is always published, so text still gets drawn.
			if key.weight != regular {
				if more := startFontDownload(fallbackKey{key.font, regular}); more != nil {
					<-more
				}
			}
		case err != nil:
			// not remembered, so it's tried again next time.
			slog.Warn("failed to fetch fallback font", slog.String("font", key.font.name), slog.Int("weight", int(key.weight)), slog.Any("err", err))
		}
	}()
	return done
}

var errNoFontFile = errors.New("font file not found")

func downloadFont(key fallbackKey) (*loadedFont, error) {
	fontSlots <- struct{}{}
	defer func() { <-fontSlots }()

	ctx, cancel := context.WithTimeout(context.Background(), fontDownloadTimeout)
	defer cancel()

	url := key.font.url(key.weight)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := fontClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errNoFontFile
	default:
		return nil, fmt.Errorf("fetch font %s: %s", url, resp.Status)
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, maxFontBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFontBytes {
		return nil, fmt.Errorf("fetch font %s: larger than %d bytes", url, maxFontBytes)
	}

	return loadFont(fmt.Sprintf("%s-%s", key.font.name, weightNames[key.weight]), b)
}

// ignorable reports whether r is invisible on its own and belongs with the character before it:
// joiners, variation selectors, emoji modifiers and tags, and control characters.
func ignorable(r rune) bool {
	switch {
	case r == 0x200C || r == 0x200D: // ZWNJ, ZWJ
		return true
	case r >= 0xFE00 && r <= 0xFE0F: // variation selectors
		return true
	case r >= 0xE0000 && r <= 0xE007F: // tags
		return true
	case r >= 0xE0100 && r <= 0xE01EF: // variation selectors supplement
		return true
	case isSkinTone(r):
		return true
	}
	return unicode.IsControl(r)
}

// isMark reports whether r is a combining mark (an accent that goes on the character before it).
func isMark(r rune) bool { return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) }

// isASCII reports whether s is entirely ASCII, which Fixel always has.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// splitFonts splits plain text (no emoji images) into runs that each use one font: Fixel wherever
// it has the character, and otherwise the first downloaded fallback font that does. Combining
// marks, joiners and spaces stay in the run they're in where its font has them, so accents stay
// on their letters and a phrase in another script is shaped as a whole.
func (f *Fonts) splitFonts(str string, s textStyle) []textRun {
	primary := f.primary[s.Font]
	if isASCII(str) {
		return []textRun{{text: str, font: primary}}
	}

	w := fontWeights[s.Font]
	var (
		runs  []textRun
		cur   *loadedFont
		start int
	)
	for i, r := range str {
		var font *loadedFont
		switch {
		case cur != nil && ignorable(r):
			font = cur
		case cur != nil && (isMark(r) || unicode.IsSpace(r)) && cur.has(r):
			font = cur
		case primary.has(r):
			font = primary
		default:
			if font = fallbackFor(r, w); font == nil {
				font = primary
			}
		}

		if font != cur {
			if cur != nil {
				runs = append(runs, textRun{text: str[start:i], font: cur})
			}
			cur, start = font, i
		}
	}
	if cur != nil {
		runs = append(runs, textRun{text: str[start:], font: cur})
	}
	return runs
}
