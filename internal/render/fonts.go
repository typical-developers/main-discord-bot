package render

import (
	"embed"
	"fmt"
	"image/color"
	"sync"

	"github.com/tdewolff/canvas"
)

// The cards use Fixel (SIL Open Font License, assets/fonts/LICENSE). Go can't pick weights out
// of a variable font, so static instances of FixelVariable.ttf are embedded, one per weight used.
// "Display" is the wide (wdth 100) cut and "Text" the narrow (wdth 75) cut.
//
//go:embed assets/fonts/*.ttf
var fontFiles embed.FS

type fontID string

const (
	displaySemiBold  fontID = "FixelDisplay-SemiBold"
	displayBold      fontID = "FixelDisplay-Bold"
	displayExtraBold fontID = "FixelDisplay-ExtraBold"
	displayBlack     fontID = "FixelDisplay-Black"
	textRegular      fontID = "FixelText-Regular"
	textBold         fontID = "FixelText-Bold"
	textBlack        fontID = "FixelText-Black"
)

var allFonts = []fontID{
	displaySemiBold, displayBold, displayExtraBold, displayBlack,
	textRegular, textBold, textBlack,
}

// Fonts holds the loaded fonts plus a cache of font faces, so each
// font/size/colour is only set up once. Safe for concurrent use.
//
// Characters Fixel doesn't have are drawn with fallback fonts (see fallback.go).
type Fonts struct {
	primary map[fontID]*loadedFont

	mu    sync.Mutex
	faces map[faceKey]*canvas.FontFace
}

type faceKey struct {
	font  *loadedFont
	size  float64
	color color.RGBA
}

// loadedFont is a font file ready to draw with: Fixel or a fallback font.
type loadedFont struct {
	name   string
	family *canvas.FontFamily
	// font is used to look up which characters the font has.
	font *canvas.Font
}

func loadFont(name string, b []byte) (*loadedFont, error) {
	fam := canvas.NewFontFamily(name)
	if err := fam.LoadFont(b, 0, canvas.FontRegular); err != nil {
		return nil, fmt.Errorf("render: load font %s: %w", name, err)
	}
	return &loadedFont{
		name:   name,
		family: fam,
		font:   fam.Face(12, color.Black, canvas.FontRegular).Font,
	}, nil
}

// has reports whether the font has a glyph for r.
func (lf *loadedFont) has(r rune) bool {
	return lf.font.GlyphIndex(r) != 0
}

// primaryHas reports whether every Fixel font has a glyph for r.
func (f *Fonts) primaryHas(r rune) bool {
	for _, lf := range f.primary {
		if !lf.has(r) {
			return false
		}
	}
	return true
}

// LoadFonts loads the embedded fonts.
func LoadFonts() (*Fonts, error) {
	f := &Fonts{
		primary: make(map[fontID]*loadedFont, len(allFonts)),
		faces:   map[faceKey]*canvas.FontFace{},
	}

	for _, id := range allFonts {
		b, err := fontFiles.ReadFile("assets/fonts/" + string(id) + ".ttf")
		if err != nil {
			return nil, fmt.Errorf("render: read font %s: %w", id, err)
		}

		lf, err := loadFont(string(id), b)
		if err != nil {
			return nil, err
		}
		f.primary[id] = lf
	}

	return f, nil
}

var defaultFonts struct {
	once sync.Once
	f    *Fonts
	err  error
}

// DefaultFonts returns the embedded fonts, loading them on first use.
func DefaultFonts() (*Fonts, error) {
	defaultFonts.once.Do(func() {
		defaultFonts.f, defaultFonts.err = LoadFonts()
	})
	return defaultFonts.f, defaultFonts.err
}
