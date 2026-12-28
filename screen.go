package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// ink is a colour as 0xRRGGBB, or none for the terminal's own.
type ink int32

const none ink = -1

func (c ink) parts() (r, g, b float64) {
	return float64(c >> 16 & 255), float64(c >> 8 & 255), float64(c & 255)
}

func toInk(r, g, b float64) ink {
	f := func(v float64) ink { return ink(math.Round(min(max(v, 0), 255))) }
	return f(r)<<16 | f(g)<<8 | f(b)
}

// mix goes from a to b as t goes from 0 to 1.
func mix(a, b ink, t float64) ink {
	ar, ag, ab := a.parts()
	br, bg, bb := b.parts()
	return toInk(ar+(br-ar)*t, ag+(bg-ag)*t, ab+(bb-ab)*t)
}

func light(c ink) float64 {
	r, g, b := c.parts()
	return (0.299*r + 0.587*g + 0.114*b) / 255
}

// theme is worked out from the terminal's own two colours, so the program looks
// at home in any of them.
type theme struct {
	fg, bg ink
	soft   ink // secondary text
	faint  ink // hints, tracks and rules
	panel  ink // a surface just off the background
	leave  ink // what is going away
	bad    ink
	ramp   [256]ink // cold to warm
	coarse bool     // only 256 colours, so no fine shading
}

// The ramp is the colour of cooling metal. Lightness rises (or on a light
// background, falls) all the way, so it also reads without telling hues apart.
var (
	darkRamp  = []stop{{0, 0x33455f}, {.22, 0x57587a}, {.42, 0x9a5a6e}, {.6, 0xd66f50}, {.78, 0xf0a04b}, {1, 0xffe3a3}}
	lightRamp = []stop{{0, 0xc3d0e0}, {.22, 0xbfb0c8}, {.42, 0xd99a96}, {.6, 0xe07a4a}, {.78, 0xbf4a17}, {1, 0x7c2705}}
)

// With 256 colours, blending lands on odd neighbours. These are in the palette.
var (
	darkSteps  = []ink{0x5f5f87, 0x875f87, 0xaf5f5f, 0xd75f5f, 0xd7875f, 0xffaf5f, 0xffd787}
	lightSteps = []ink{0xd7d7ff, 0xd7afd7, 0xd7afaf, 0xd78787, 0xd7875f, 0xaf5f00, 0x870000}
)

type stop struct {
	at float64
	c  ink
}

func newTheme(fg, bg ink, coarse bool) theme {
	t := theme{fg: fg, bg: bg, coarse: coarse, soft: mix(bg, fg, .62), faint: mix(bg, fg, .36), panel: mix(bg, fg, .09), leave: 0x8fb6dc, bad: 0xf2777a}
	stops, steps := darkRamp, darkSteps
	if light(bg) > .5 {
		stops, steps = lightRamp, lightSteps
		t.leave, t.bad = 0x2f6394, 0xb3261e
		t.soft, t.faint = mix(bg, fg, .72), mix(bg, fg, .5)
	}
	for i := range t.ramp {
		v, k := float64(i)/255, 0
		for k < len(stops)-2 && v > stops[k+1].at {
			k++
		}
		a, b := stops[k], stops[k+1]
		t.ramp[i] = mix(a.c, b.c, (v-a.at)/(b.at-a.at))
		if coarse {
			t.ramp[i] = steps[i*len(steps)/256]
		}
	}
	return t
}

// shaded darkens (or on a light background, lightens) a colour a little.
func (t *theme) shaded(c ink, by float64) ink {
	if t.coarse {
		return c
	}
	return mix(c, t.bg, by)
}

func (t *theme) warm(v float64) ink { return t.ramp[int(min(max(v, 0), 1)*255)] }

// shades stand in for the ramp when the terminal shows no colour.
var shades = []rune("░▒▓█")

func shade(v float64) rune { return shades[int(min(max(v, 0), .999)*4)] }

type cell struct {
	ch     rune // 0 is blank; -1 is the second half of a wide character
	fg, bg ink
	bold   bool
}

type screen struct {
	w, h  int
	cells []cell
	mono  bool
}

func newScreen(w, h int, mono bool) *screen {
	s := &screen{w: w, h: h, cells: make([]cell, w*h), mono: mono}
	for i := range s.cells {
		s.cells[i].fg, s.cells[i].bg = none, none
	}
	return s
}

func (s *screen) at(x, y int) *cell {
	if x < 0 || y < 0 || x >= s.w || y >= s.h {
		return &cell{}
	}
	return &s.cells[y*s.w+x]
}

// text writes one line, keeps whatever background is there, and returns the
// column after it.
func (s *screen) text(x, y int, str string, fg ink, bold bool) int {
	for _, r := range str {
		n := ansi.StringWidth(string(r))
		if n == 0 {
			continue
		}
		if x+n > s.w {
			break
		}
		c := s.at(x, y)
		c.ch, c.fg, c.bold = r, fg, bold
		if n == 2 {
			next := s.at(x+1, y)
			next.ch, next.bg = -1, c.bg
		}
		x += n
	}
	return x
}

// right writes text that ends just before column x.
func (s *screen) right(x, y int, str string, fg ink, bold bool) {
	s.text(x-width(str), y, str, fg, bold)
}

func (s *screen) fill(x, y, w, h int, bg ink) {
	for j := y; j < y+h; j++ {
		for i := x; i < x+w; i++ {
			*s.at(i, j) = cell{fg: none, bg: bg}
		}
	}
}

func width(s string) int { return ansi.StringWidth(s) }

// fit shortens text to a width.
func fit(s string, w int) string {
	if w < 1 {
		return ""
	}
	return ansi.Truncate(s, w, "…")
}

// fitMiddle shortens text by its middle: the ends of a path tell most.
func fitMiddle(s string, w int) string {
	if width(s) <= w || w < 9 || width(s) != len(s) {
		return fit(s, w)
	}
	head := w / 3
	return s[:head] + "…" + s[len(s)-(w-head-1):]
}

func (s *screen) String() string {
	var b strings.Builder
	b.Grow(s.w * s.h * 8)
	for y := range s.h {
		if y > 0 {
			b.WriteByte('\n')
		}
		last := cell{fg: none, bg: none}
		for x := range s.w {
			c := s.cells[y*s.w+x]
			if c.ch < 0 {
				continue
			}
			if c.fg != last.fg || c.bg != last.bg || c.bold != last.bold {
				b.WriteString("\x1b[0")
				if c.bold {
					b.WriteString(";1")
				}
				if c.fg != none {
					fmt.Fprintf(&b, ";38;2;%d;%d;%d", c.fg>>16&255, c.fg>>8&255, c.fg&255)
				}
				if c.bg != none {
					fmt.Fprintf(&b, ";48;2;%d;%d;%d", c.bg>>16&255, c.bg>>8&255, c.bg&255)
				}
				b.WriteByte('m')
				last = c
			}
			if c.ch == 0 {
				c.ch = ' '
			}
			b.WriteRune(c.ch)
		}
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

// px is half a character cell, which is about square.
type px struct {
	c    ink
	v    float64 // warmth, for terminals without colour
	kind pxKind
}

type pxKind uint8

const (
	empty pxKind = iota
	dust         // a place that is going to be empty
	solid
)

type pixels struct {
	w, h int
	p    []px
}

func newPixels(w, h int) *pixels { return &pixels{w, h, make([]px, w*h)} }

func (p *pixels) set(x, y int, v px) {
	if x >= 0 && y >= 0 && x < p.w && y < p.h {
		p.p[y*p.w+x] = v
	}
}

func (p *pixels) get(x, y int) px {
	if x < 0 || y < 0 || x >= p.w || y >= p.h {
		return px{}
	}
	return p.p[y*p.w+x]
}

// draw puts the pixels on the screen, two to a cell.
func (s *screen) draw(p *pixels, left, top int) {
	for y := 0; y < p.h; y += 2 {
		for x := range p.w {
			a, b := p.get(x, y), p.get(x, y+1)
			c := s.at(left+x, top+y/2)
			switch {
			case a.kind == solid && b.kind == solid && s.mono:
				c.ch = shade((a.v + b.v) / 2)
			case a.kind == solid && b.kind == solid && a.c == b.c:
				c.ch, c.fg = '█', a.c
			case a.kind == solid && b.kind == solid:
				c.ch, c.fg, c.bg = '▀', a.c, b.c
			case a.kind == solid:
				c.ch, c.fg = '▀', a.c
			case b.kind == solid:
				c.ch, c.fg = '▄', b.c
			case (a.kind == dust || b.kind == dust) && (x+y/2)%2 == 1:
				c.ch, c.fg = '·', max(a.c, b.c)
				if s.mono {
					c.fg = none
				}
			}
		}
	}
}

// Digits three wide and five high, for the one number that matters most.
var bigDigits = map[rune][5]string{
	'0': {"###", "# #", "# #", "# #", "###"}, '1': {" # ", "## ", " # ", " # ", "###"},
	'2': {"###", "  #", "###", "#  ", "###"}, '3': {"###", "  #", " ##", "  #", "###"},
	'4': {"# #", "# #", "###", "  #", "  #"}, '5': {"###", "#  ", "###", "  #", "###"},
	'6': {"###", "#  ", "###", "# #", "###"}, '7': {"###", "  #", "  #", "  #", "  #"},
	'8': {"###", "# #", "###", "# #", "###"}, '9': {"###", "# #", "###", "  #", "###"},
	'.': {" ", " ", " ", " ", "#"},
}

func bigWidth(s string) int {
	n := -1
	for _, r := range s {
		n += len(bigDigits[r][0]) + 1
	}
	return n
}

// big draws a number in the big digits, coloured by how far along it is.
func (s *screen) big(x, y int, str string, colour func(t float64) ink) {
	p := newPixels(bigWidth(str), 6)
	at := 0
	for _, r := range str {
		glyph := bigDigits[r]
		for j, row := range glyph {
			for i, on := range row {
				if on == '#' {
					p.set(at+i, j+1, px{colour(float64(at+i) / float64(p.w)), 1, solid})
				}
			}
		}
		at += len(glyph[0]) + 1
	}
	s.draw(p, x, y)
}

// spring moves a value to where it should be, with a little life in it.
type spring struct{ at, to, v float64 }

func (s *spring) jump(to float64) { *s = spring{at: to, to: to} }

// step moves on by dt seconds and reports whether it is still moving.
func (s *spring) step(dt, stiffness, damping float64) bool {
	const slice = 1.0 / 240
	for ; dt > 0; dt -= slice {
		h := min(dt, slice)
		s.v += (stiffness*(s.to-s.at) - damping*s.v) * h
		s.at += s.v * h
	}
	if math.Abs(s.to-s.at) < .0008 && math.Abs(s.v) < .02 {
		s.at, s.v = s.to, 0
		return false
	}
	return true
}

// grain is a fixed random value from 0 to 1 for a place.
func grain(x, y int) float64 {
	h := uint32(x)*374761393 + uint32(y)*668265263
	h = (h ^ h>>13) * 1274126177
	return float64((h^h>>16)&0xffff) / 0xffff
}

// inSteps rounds a share to one of n steps. Colours that change in steps leave
// most of the screen as it is while something moves, and a terminal can only
// keep up when most of it stays.
func inSteps(v float64, n int) float64 { return math.Round(v*float64(n)) / float64(n) }

type box struct{ x, y, w, h float64 }

// treemap splits an area into boxes as large as their sizes, as square as it
// can. Sizes must be largest first.
func treemap(sizes []float64, area box) []box {
	out := make([]box, 0, len(sizes))
	left := 0.0
	for _, s := range sizes {
		left += s
	}
	for len(sizes) > 0 && left > 0 {
		short := min(area.w, area.h)
		scale := area.w * area.h / left
		worst := func(row []float64) float64 {
			sum := 0.0
			for _, s := range row {
				sum += s * scale
			}
			return max(short*short*row[0]*scale/(sum*sum), sum*sum/(short*short*row[len(row)-1]*scale))
		}
		n := 1
		for n < len(sizes) && sizes[n] > 0 && worst(sizes[:n+1]) <= worst(sizes[:n]) {
			n++
		}
		sum := 0.0
		for _, s := range sizes[:n] {
			sum += s
		}
		thick := sum * scale / short
		along := 0.0
		for _, s := range sizes[:n] {
			long := s / sum * short
			if area.w >= area.h {
				out = append(out, box{area.x, area.y + along, thick, long})
			} else {
				out = append(out, box{area.x + along, area.y, long, thick})
			}
			along += long
		}
		if area.w >= area.h {
			area.x, area.w = area.x+thick, area.w-thick
		} else {
			area.y, area.h = area.y+thick, area.h-thick
		}
		sizes, left = sizes[n:], left-sum
	}
	for range sizes {
		out = append(out, box{area.x, area.y, 0, 0})
	}
	return out
}
