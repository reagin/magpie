package admin

import (
	"bytes"
	"cmp"
	"fmt"
	"html"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/settings"
)

// The page's look follows magpie's own settings, as the window's did: the
// theme (system, light or dark) and the accent picked as #rrggbb. Each
// theme draws the accent as dark or light as its text needs, and tints
// its grounds with a breath of the accent's hue. The colours are worked
// out here, where the page's first paint is served, so it never shows
// magpie's own graphite before the user's.

// appearance is the look as the page reads it, before signing in too:
// the theme, the accent and the stylesheet that draws it ("" for
// magpie's own colours).
type appearance struct {
	Theme  string `json:"theme"`
	Accent string `json:"accent"`
	CSS    string `json:"css"`
}

// defaultAccent is the accent without one of the user's: graphite, worked
// out as a colour picked is, so the default shows just what picking it
// would (globals.css keeps the same colours for a page drawn before).
const defaultAccent = "#52525b"

func appearanceOf(s settings.Settings) appearance {
	a := appearance{Theme: s.Theme, Accent: s.Accent}
	if a.Theme != "light" && a.Theme != "dark" {
		a.Theme = "system"
	}
	accent := cmp.Or(s.Accent, defaultAccent)
	if c, ok := parseHex(accent); ok {
		light := accentVars(c, false) + ";" + tintVars(c, lightSurfaces, false)
		dark := accentVars(c, true) + ";" + tintVars(c, darkSurfaces, true) + ";" + popVar(c)
		// above the page's own :root and .dark (globals.css) whatever
		// order the stylesheets come in
		a.CSS = fmt.Sprintf(":root:not(.dark){%s}\n:root.dark{%s}\n", light, dark)
	}
	return a
}

func (a *Admin) appearance(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, appearanceOf(settings.Load()))
}

// themeScript puts the theme on the page before it paints: dark for
// dark, and for system whatever the system says now and later.
const themeScript = `(function(){var d=document.documentElement,m=matchMedia("(prefers-color-scheme: dark)"),s=function(){var t=d.dataset.theme;d.classList.toggle("dark",t==="dark"||(t!=="light"&&m.matches))};s();m.addEventListener("change",s)})()`

// withAppearance is the page's index.html with a's look in its head: the
// theme on <html> and the accent's stylesheet, so its first paint is the
// user's.
func withAppearance(page []byte, a appearance) []byte {
	class := ""
	if a.Theme == "dark" {
		class = ` class="dark"`
	}
	out := bytes.Replace(page, []byte("<html"), []byte(fmt.Sprintf(`<html data-theme="%s"%s`, html.EscapeString(a.Theme), class)), 1)
	head := fmt.Sprintf(`<script>%s</script><style id="magpie-appearance">%s</style>`, themeScript, a.CSS)
	return bytes.Replace(out, []byte("</head>"), []byte(head+"</head>"), 1)
}

type rgb [3]float64

func parseHex(s string) (rgb, bool) {
	if len(s) != 7 || s[0] != '#' {
		return rgb{}, false
	}
	n, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return rgb{}, false
	}
	return rgb{float64(n >> 16 & 255), float64(n >> 8 & 255), float64(n & 255)}, true
}

func (c rgb) hex() string {
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round(c[0])), int(math.Round(c[1])), int(math.Round(c[2])))
}

// mix is c moved p of the way to o.
func (c rgb) mix(o rgb, p float64) rgb {
	return rgb{c[0] + (o[0]-c[0])*p, c[1] + (o[1]-c[1])*p, c[2] + (o[2]-c[2])*p}
}

// luminance is WCAG's relative luminance.
func (c rgb) luminance() float64 {
	ch := func(v float64) float64 {
		v /= 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c[0]) + 0.7152*ch(c[1]) + 0.0722*ch(c[2])
}

// contrast is WCAG's contrast ratio of a and b.
func contrast(a, b rgb) float64 {
	la, lb := a.luminance(), b.luminance()
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

var (
	white = rgb{255, 255, 255}
	black = rgb{0, 0, 0}
	// the themes' backgrounds (app.css --bg and --card), what the accent
	// is read against as text
	lightBg   = rgb{0xf4, 0xf4, 0xf6}
	darkBg    = rgb{0x1a, 0x1a, 0x1e}
	darkCard  = rgb{0x23, 0x23, 0x27}
	accentInk = 4.5 // WCAG AA for text: the accent is a link's colour too
	// the surfaces a chosen option's text sits on (--mark): the light
	// theme's darkest, a tab's --pill-hover, and the dark theme's lightest,
	// the segmented control's thumb as it reads over the page
	lightPick = rgb{0xe9, 0xe9, 0xee}
	darkPick  = rgb{0x4c, 0x4c, 0x52}
	// the dark theme's chosen thumb before it is tinted (--mark-fill): the
	// header switch's thumb as it reads over the page
	darkFill = rgb{0x3a, 0x3a, 0x3f}
)

// how much of the accent its soft fill takes over the theme's ground: the
// tinted primary action's and a chosen menu item's fill
const (
	lightSoft = 0.09
	darkSoft  = 0.14
)

// accentOn is c, darkened (light theme) or lightened (dark theme) just
// enough to read as text on that theme's background and cards, grey or
// tinted with c, and on its own soft fill: the primary action writes the
// accent there, and in the dark theme the fill is a step lighter than
// the cards, which left the default's word at 4.2:1.
func accentOn(c rgb, dark bool) rgb {
	var out, toward, ground0 rgb
	var k float64
	if dark {
		out = inkOn(lifted(c, true), white, darkCard, ground(darkCard, c, true), ground(darkBg, c, true))
		toward, ground0, k = white, ground(darkBg, c, true), darkSoft
	} else {
		out = inkOn(lifted(c, false), black, lightBg, ground(lightBg, c, false))
		toward, ground0, k = black, white, lightSoft
	}
	base := out
	for p := 0.02; p <= 1 && contrast(out, ground0.mix(out, k)) < accentInk; p += 0.02 {
		out = base.mix(toward, p)
	}
	return out
}

// inkOn is c moved toward toward just enough to read as text on each of
// against.
func inkOn(c, toward rgb, against ...rgb) rgb {
	reads := func(o rgb) bool {
		for _, bg := range against {
			if contrast(o, bg) < accentInk {
				return false
			}
		}
		return true
	}
	out := c
	for p := 0.0; p <= 1 && !reads(out); p += 0.02 {
		out = c.mix(toward, p)
	}
	return out
}

// accentVars are the theme's --accent, its soft fill, the text on it, the
// selection, --mark and --mark-fill, from c. --mark is the ink of what is
// chosen (the open page's sidebar icon, a switch's or tab's chosen
// option): without it a colour picked showed nowhere on Settings, nor on
// most pages (CHENGJIAHEGOXIS on X, 「选中任意强调色没反应」). --mark-fill
// is the ground under it, a segmented control's thumb or a chosen tab's,
// tinted with the colour: a grey thumb under a coloured word still read as
// grey in the dark theme (「主题深色依然还是灰色」). The default accent
// takes them as any other does, so it never looks like another one.
func accentVars(c rgb, dark bool) string {
	a := accentOn(c, dark)
	fg := white
	if contrast(a, rgb{0x14, 0x14, 0x1a}) > contrast(a, white) {
		fg = rgb{0x14, 0x14, 0x1a}
	}
	soft, sel := white.mix(a, lightSoft), white.mix(a, 0.11)
	fill := white.mix(a, 0.12)
	mark := inkOn(lifted(c, false), black, lightPick, ground(lightPick, c, false), fill)
	if dark {
		bg := ground(darkBg, c, true)
		soft, sel = bg.mix(a, darkSoft), bg.mix(a, 0.2)
		fill = ground(darkFill, c, true).mix(a, 0.26)
		mark = inkOn(lifted(c, true), white, darkPick, ground(darkPick, c, true), fill)
	}
	return fmt.Sprintf("--primary:%s;--primary-soft:%s;--primary-foreground:%s;--selection:%s;--mark:%s;--mark-fill:%s", a.hex(), soft.hex(), fg.hex(), sel.hex(), mark.hex(), fill.hex())
}

// surface is one of a theme's grounds, as app.css draws it without an
// accent: its token and colour.
type surface struct {
	name string
	base rgb
}

// The themes' grounds (app.css :root and its dark blocks, and body.panel's
// own in each theme). The light theme's cards stay white, as on a Mac.
var (
	lightSurfaces = []surface{{"--background", lightBg}, {"--surface-2", rgb{0xf9, 0xf9, 0xfb}}, {"--pill", rgb{0xf1, 0xf1, 0xf4}}, {"--pill-hover", lightPick}, {"--border", rgb{0xe3, 0xe3, 0xe8}}, {"--hairline", rgb{0xec, 0xec, 0xf0}}}
	darkSurfaces  = []surface{{"--background", darkBg}, {"--card", darkCard}, {"--surface-2", rgb{0x1f, 0x1f, 0x23}}, {"--pill", rgb{0x2d, 0x2d, 0x33}}, {"--pill-hover", rgb{0x36, 0x36, 0x3d}}, {"--border", rgb{0x33, 0x33, 0x39}}, {"--hairline", rgb{0x2c, 0x2c, 0x32}}}
	// --pop-bg, a menu's ground, is translucent: rgba(38, 38, 43, .96)
	darkPop = rgb{38, 38, 43}
	// how much of the colour's hue the grounds take: enough that the dark
	// theme reads as the colour's, not grey (CHENGJIAHEGOXIS on X, 「目前我
	// 个人感觉深色比较灰」), and only a breath of it on the light theme
	lightTint = 0.05
	darkTint  = 0.08
)

// tint is base with k of c's hue added: c less its own grey, so the ground
// keeps its lightness (text on it reads as before) and a grey pick leaves
// it as it was.
func tint(base, c rgb, k float64) rgb {
	g := (c[0] + c[1] + c[2]) / 3
	var out rgb
	for i := range out {
		out[i] = min(255, max(0, base[i]+(c[i]-g)*k))
	}
	return out
}

// depth is how far past the dark theme's background c is toward black,
// 0 for a colour as light as it or lighter, 1 for black, where lifted
// starts its ink (CHENGJIAHEGOXIS on X: black's ink was Graphite's grey,
// 「尤其是黑色始终一直是灰色」). On the light theme, the same for a pick
// lighter than its background, toward white. The dark grounds go down by
// darkness, which reads a colour's lightness as the eye does.
func depth(c rgb, dark bool) float64 {
	g := (c[0] + c[1] + c[2]) / 3
	if dark {
		ref := (darkBg[0] + darkBg[1] + darkBg[2]) / 3
		return max(0, ref-g) / ref
	}
	ref := (lightBg[0] + lightBg[1] + lightBg[2]) / 3
	return max(0, g-ref) / (255 - ref)
}

// lightness is c's OKLab lightness, 0 for black and 1 for white: how
// light a colour looks, whatever its hue. A deep navy's mean channel is
// as high as the dark theme's grey, but it looks far darker than it.
func lightness(c rgb) float64 {
	lin := func(v float64) float64 {
		v /= 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	r, g, b := lin(c[0]), lin(c[1]), lin(c[2])
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s
}

// darkLight is the lightness under which a pick is a dark colour, one
// the dark theme's grounds go down toward: Graphite (#52525b) and every
// preset are lighter, a deep navy or a near black are darker.
const darkLight = 0.4

// darkness is how far c is toward black past darkLight: 0 for Graphite
// or any lighter colour, 1 for black (CHENGJIAHEGOXIS on X: the darkest
// navy of the system's picker drew the same grey page as Graphite, 「感觉
// 是有浅灰存在，所以导致深变浅」).
func darkness(c rgb) float64 {
	return max(0, darkLight-lightness(c)) / darkLight
}

// ground is one of the theme's grounds once c is picked: tinted with c's
// hue, and, on the dark theme, as much darker as c is a dark colour
// (darkness), so black draws a black page with its cards, menus and
// lines the same steps above it, and a deep navy a near-black navy one.
// As it goes down the ground loses app.css's own cool grey, so black's
// page is #000000, Chrome's and the system's black, not a blue-black
// (「纯黑……感觉色对不上」), and the pick's hue counts for more, so a dark
// colour's page is that colour's and not grey. The light theme's grounds
// keep their lightness: a white pick there would melt its white cards
// into the page.
func ground(base, c rgb, dark bool) rgb {
	if !dark {
		return tint(base, c, lightTint)
	}
	d := darkness(c)
	mean := (base[0] + base[1] + base[2]) / 3
	out := tint(base.mix(rgb{mean, mean, mean}, d), c, darkTint+d*0.25)
	step := d * (darkBg[0] + darkBg[1] + darkBg[2]) / 3
	for i := range out {
		out[i] = max(0, out[i]-step)
	}
	return out
}

// lifted is where c's ink starts on a theme: c itself, or, for a pick
// past the theme's background (black on the dark theme, white on the
// light one), most of the way to the other end, so black reads as the
// dark theme's light ink and not as a grey that is Graphite's (and white
// as the light theme's dark ink). A colour that reads as it is starts
// as it is.
func lifted(c rgb, dark bool) rgb {
	if dark {
		return c.mix(white, 0.88*depth(c, true))
	}
	return c.mix(black, 0.88*depth(c, false))
}

// tintVars are surfaces as ground draws them, the theme's grounds once
// the user picked a colour of their own. Without one each keeps app.css's
// grey.
func tintVars(c rgb, surfaces []surface, dark bool) string {
	parts := make([]string, 0, len(surfaces))
	for _, s := range surfaces {
		parts = append(parts, s.name+":"+ground(s.base, c, dark).hex())
	}
	return strings.Join(parts, ";")
}

// popVar is the dark theme's menu ground, tinted as its other grounds are.
func popVar(c rgb) string {
	p := ground(darkPop, c, true)
	return fmt.Sprintf("--popover:rgba(%d,%d,%d,.96)", int(math.Round(p[0])), int(math.Round(p[1])), int(math.Round(p[2])))
}

// appearanceRoutes serve the look's stylesheet and the wallpaper, and take
