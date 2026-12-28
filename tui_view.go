package main

import (
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

type area struct{ x, y, w, h int }

// layout says where everything is. The rows of the table never move while the
// program is used, so the eye and the mouse can rely on them.
type layout struct {
	head         int
	field        area
	legend       int // -1 when there's no room for the map
	table, rows  int
	barX, barW   int
	limitX, goX  int // right edges
	detail, foot int
}

const (
	minW, minH = 60, 15
	nameW      = 12
	sizeW      = 9
)

func (a *app) layout() layout {
	rows := 4
	for _, s := range a.sides { // the same for both tabs
		rows = max(rows, len(s.lanes)+1, s.expect+1)
	}
	spare := a.h - (3 + 1 + rows + 2 + 1) // head, column names, rows, details, keys
	l := layout{legend: -1}
	gaps := [5]int{} // top, under head, under legend, over details, over keys
	mapH := spare - 1
	if mapH < 4 {
		mapH = 0
		spare++
	} else {
		for _, i := range []int{1, 2, 4, 3, 0} {
			if mapH > 6 {
				mapH--
				gaps[i] = 1
			}
		}
	}
	l.head = gaps[0]
	l.field = area{2, l.head + 3 + gaps[1], a.w - 4, mapH}
	l.table = l.field.y
	if mapH > 0 {
		l.legend = l.field.y + mapH
		l.table = l.legend + 1 + gaps[2]
	}
	l.rows = l.table + 1
	l.detail = l.rows + rows + gaps[3]
	l.foot = a.h - 1
	l.goX = a.w - 2
	l.limitX = l.goX - 11
	l.barX = 2 + nameW + sizeW + 2
	l.barW = l.limitX - 11 - l.barX
	return l
}

func (a *app) listHeight() int {
	l := a.layout()
	return max(l.foot-1-l.rows, 3)
}

func (a *app) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.WindowTitle = "cachecap"
	v.MouseMode = tea.MouseModeCellMotion
	if a.w == 0 {
		return v
	}
	if a.phase == trimming {
		var burnt int64
		for _, n := range a.burning {
			burnt += n.Load()
		}
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarDefault, int(100*burnt/max(a.total.drop, 1)))
	} else if a.phase == scanning {
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarDefault, int(100*a.loaded.at))
	}
	v.SetContent(a.draw().String())
	return v
}

func (a *app) draw() *screen {
	s := newScreen(a.w, a.h, a.mono)
	t := &a.theme
	if a.w < minW || a.h < minH {
		s.text(1, 0, "cachecap", t.fg, true)
		s.text(1, 2, fit(fmt.Sprintf("Needs a window of %d by %d; this is %d by %d.", minW, minH, a.w, a.h), a.w-2), t.fg, false)
		s.text(1, 3, fit("Or use: cachecap status", a.w-2), t.soft, false)
		return s
	}
	l := a.layout()
	a.drawHead(s, l)
	if l.legend >= 0 {
		a.drawField(s, l)
		a.drawLegend(s, l)
	}
	if a.inside != nil {
		a.drawList(s, l)
		if a.ask != "" || a.note != "" { // over the end of the list
			l.detail = l.foot - 3
			s.fill(0, l.detail-1, a.w, 4, none)
			a.drawDetails(s, l)
		}
	} else {
		a.drawTable(s, l)
		a.drawDetails(s, l)
	}
	a.drawSparks(s)
	a.drawKeys(s, l)
	if a.help {
		a.drawHelp(s)
	}
	return s
}

func (a *app) drawHead(s *screen, l layout) {
	t := &a.theme
	if a.w >= 76 {
		s.text(2, l.head, "cachecap", t.fg, true)
	}
	for _, b := range a.tabs() {
		c := t.soft
		if b.kind == a.kind {
			c = t.fg
			s.fill(b.x-1, l.head, width(b.text)+2, 1, t.panel)
		}
		s.text(b.x, l.head, b.text, c, b.kind == a.kind)
	}

	// The number: what's there now, or what would be left.
	share := a.after.at
	if a.phase == scanning || a.phase == freed && a.total.drop == 0 {
		share = a.size.at
	} else if a.phase == trimming {
		share = 1
		for _, l := range a.lanes {
			share -= l.burnt.at * float64(l.size) / float64(max(a.all, 1))
		}
	}
	num, unit, _ := strings.Cut(steadySize(share*float64(a.all)), " ")
	nx := a.w - 2 - len(unit) - 1 - bigWidth(num)
	if share*float64(a.all) >= 1e6 || a.phase != scanning && a.all > 0 {
		s.big(nx, l.head, num, func(at float64) ink { return t.warm(.72 + .28*at) })
		s.text(a.w-2-len(unit), l.head+2, unit, t.fg, true)
		if a.phase == ready && a.total.drop > 0 {
			s.right(nx-2, l.head+2, formatSize(a.all)+"  →", t.soft, false)
		}
	}

	room := nx - 6
	if a.phase == ready && a.total.drop > 0 {
		room -= 12
	}
	line1, line2 := "", ""
	ink1, ink2 := t.fg, t.soft
	switch {
	case a.phase == scanning:
		a.drawProgress(s, l, room)
		return
	case len(a.lanes) == 0 && a.kind == cleanup:
		line1, line2 = "Nothing to clean up", strings.Join(a.notes, " ")
	case len(a.lanes) == 0:
		line1, line2 = "No "+kinds[a.kind]+" found", "Nothing here to limit yet."
	case a.phase == trimming && a.kind == cleanup:
		line1, line2 = "Clearing what you picked", "Each one is checked again first."
	case a.phase == trimming:
		line1, line2 = "Deleting the "+kinds[a.kind]+" you use least", "Anything needed again comes back by itself."
	case a.phase == freed && a.result != nil:
		line1 = "Freed " + formatSize(a.result.Freed)
		line2 = formatCount(a.result.Count) + " items deleted"
	case a.kind == cleanup && a.total.drop > 0:
		line1, line2 = formatSize(a.total.drop)+" picked", "Nothing goes until you clear it."
	case a.kind == cleanup:
		line1, line2 = "Pick what to clear", "No limit or schedule touches any of this."
	case a.total.drop > 0:
		line1 = formatSize(a.total.drop) + " would go"
		line2 = "Limits are saved"
	case len(a.limits()) == 0:
		line1, line2 = "No limits yet", "Nothing is deleted until you set one."
	default:
		line1, line2 = "Everything fits", "Every cache is within its limit."
	}
	if a.phase == ready && len(a.lanes) > 0 && !maps.Equal(a.limits(), a.saved.limits(a.kind)) {
		line2 = "Limits not saved yet"
	}
	if a.background && a.phase == ready && len(a.lanes) > 0 && a.kind != cleanup {
		line2 += " · trims every 6 hours"
	}
	s.text(2, l.head+1, fit(line1, room), ink1, false)
	s.text(2, l.head+2, fit(line2, room), ink2, false)
}

// drawProgress takes the place of the two lines at the top while a tab is read.
func (a *app) drawProgress(s *screen, l layout, room int) {
	t := &a.theme
	what := "Reading your " + kinds[a.kind]
	switch {
	case a.projects < 0:
		what = "Looking for your projects"
	case a.kind == cleanup:
		what = "Reading what else fills your disk"
	}
	x := s.text(2, l.head+1, a.spinner(), t.warm(.8), true) + 1
	x = s.text(x, l.head+1, fit(what, room-2), t.fg, false)
	if n := filesRead.Load(); n > 0 {
		if files := formatCount(int(n)) + " files"; x+3+width(files) <= room+2 {
			s.text(x+3, l.head+1, files, t.soft, false)
		}
	}
	w := min(room-6, 48)
	if a.projects < 0 || len(a.scans) == 0 {
		a.track(s, 2, l.head+2, w, 0)
		return
	}
	a.track(s, 2, l.head+2, w, a.loaded.at)
	s.right(2+w+6, l.head+2, fmt.Sprintf("%.0f%%", 100*a.loaded.at), t.fg, false)
}

type tab struct {
	kind kind
	x    int
	text string
}

// tabs are the names at the top. The one that's open also says which
// language is being looked into.
func (a *app) tabs() []tab {
	out, x := []tab{}, 13
	if a.w < 76 {
		x = 2
	}
	for k, name := range kinds {
		if a.w >= 100 && a.sides[k].all > 0 {
			name += " " + formatSize(a.sides[k].all)
		}
		if a.sides[k].phase == scanning && kind(k) != a.kind {
			name += " " + a.spinner()
		}
		if kind(k) == a.kind && a.inside != nil {
			name = kinds[k] + " › " + a.inside.name
		}
		out = append(out, tab{kind(k), x, name})
		x += width(name) + 3
	}
	return out
}

// steadySize always shows one decimal, so a counting number doesn't jitter.
func steadySize(f float64) string {
	switch {
	case f >= 999.95e9:
		return fmt.Sprintf("%.1f TB", f/1e12)
	case f >= 999.5e6:
		return fmt.Sprintf("%.1f GB", f/1e9)
	case f >= 1e6:
		return fmt.Sprintf("%.0f MB", f/1e6)
	}
	return fmt.Sprintf("%.0f KB", max(f, 0)/1e3)
}

// drawField paints the map, the language that's opened, or the chart. Going
// from one to another, pixels switch over one by one.
func (a *app) drawField(s *screen, l layout) {
	p := newPixels(l.field.w, l.field.h*2)
	turn := a.turn.at
	if turn < 1 {
		a.paintMap(p)
	}
	if turn > 0 {
		q := newPixels(p.w, p.h)
		a.paintChart(q)
		for y := range p.h {
			for x := range p.w {
				if turn >= 1 || grain(x+91, y+17) < turn*1.1-.05+(float64(x)/float64(p.w)-.5)*-.4*turn*(1-turn) {
					p.set(x, y, q.get(x, y))
				}
			}
		}
	}
	s.draw(p, l.field.x, l.field.y)
	if turn < .5 {
		a.labelMap(s, l, p)
	} else if turn > .9 {
		a.labelChart(s, l)
	}
}

func (a *app) paintMap(p *pixels) {
	a.paintSide(p, a.side)
	if a.leaving != nil { // an edge runs over the other tab's map and uncovers this one
		q := newPixels(p.w, p.h)
		a.paintSide(q, a.leaving)
		for y := range p.h {
			for x := range p.w {
				if !a.uncovered(p, x, y) {
					p.set(x, y, q.get(x, y))
				}
			}
		}
	}
	if a.opened == nil || a.open.at <= 0 {
		return
	}
	// The things in a group spread over the map from the group's own box.
	b := a.shape(p, a.opened)
	far := max(b.x, float64(p.w)-b.x-b.w, 2*b.y, 2*(float64(p.h)-b.y-b.h), 1)
	for y := range p.h {
		for x := range p.w {
			fx, fy := float64(x), float64(y)
			away := max(b.x-fx, fx-b.x-b.w, 2*(b.y-fy), 2*(fy-b.y-b.h), 0) / far
			if away*.7+grain(x+7, y+3)*.3 < a.open.at {
				p.set(x, y, a.tileSpeck(p, a.opened, x, y, grain(x, y)))
			}
		}
	}
}

// uncovered reports whether a place already shows the tab that's coming. Every
// place changes just once, which is what keeps this smooth: moving the maps
// themselves would redraw nearly the whole screen each frame, and terminals
// can't keep up with that.
func (a *app) uncovered(p *pixels, x, y int) bool {
	at := (float64(x) + .5) / float64(p.w)
	if a.way < 0 {
		at = 1 - at
	}
	return at+(grain(x+5, y+9)-.5)*.05 > a.page*1.06-.03
}

func (a *app) paintSide(p *pixels, side *side) {
	t := &a.theme
	if side.phase == scanning { // the part still to be read waits, with a light running over it
		from := 0
		if len(side.lanes) > 0 {
			from = int(math.Round(side.loaded.at*float64(p.w))) + 1
		}
		at := (math.Mod(a.clock*.62, 1.5) - .25) * float64(p.w)
		for y := range p.h {
			for x := from; x < p.w; x++ {
				light := 0.0
				if d := math.Abs(float64(x)+float64(y)*.7-at) / (float64(p.w) * .13); d < 1 && !a.still {
					light = inSteps(1-d, 5)
				}
				p.set(x, y, px{mix(mix(t.bg, t.fg, .07), t.warm(.7), .3*light), .1 + .3*light, solid})
			}
		}
	}
	for _, l := range side.lanes {
		a.paintLane(p, side, l)
	}
}

// shape is a lane's box in pixels. While a tab is read, its map only takes as
// much of the width as has been read.
func (a *app) shape(p *pixels, l *lane) box {
	wide := a.loaded.at
	if a.leaving != nil && !slices.Contains(a.lanes, l) {
		wide = a.leaving.loaded.at
	}
	return box{l.x.at * wide * float64(p.w), l.y.at * float64(p.h), l.w.at * wide * float64(p.w), l.h.at * float64(p.h)}
}

func (a *app) paintLane(p *pixels, side *side, l *lane) {
	t := &a.theme
	b := a.shape(p, l)
	x0, y0 := int(math.Round(b.x)), int(math.Round(b.y))
	x1, y1 := int(math.Round(b.x+b.w)), int(math.Round(b.y+b.h))
	if x1-x0 > 2 && x1 < p.w { // boxes are kept apart by a sliver of background
		x1--
	}
	if y1-y0 > 2 && y1 < p.h {
		y1--
	}
	w, h := max(x1-x0, 1), max(y1-y0, 1)
	dim := inSteps(1-l.lit.at, 4) * .3
	for y := max(y0, 0); y < y0+h; y++ {
		for x := x0; x < x0+w; x++ {
			i, j := x-x0, y-y0
			g := grain(x, y)
			// Most useful on the left, a column at a time; the grain keeps edges rough.
			at := (float64(i) + (float64(j)+.5)/float64(h)) / float64(w)
			rough := min(max(at+(g-.5)*2.4/float64(w), 0), .9999)
			q := a.speck(side, l, rough, l.cut.at, g)
			if dim > 0 && q.kind != empty {
				q.c = t.shaded(q.c, dim)
			}
			p.set(x, y, q)
		}
	}
}

// speck is one place in a language's box: how warm it is, and whether it stays.
func (a *app) speck(side *side, l *lane, at, cut, g float64) px {
	t := &a.theme
	v := l.curve[int(at*255.99)]
	edge := 1 - cut
	if at > edge && cut > 0 {
		if side.phase == trimming {
			if left := 1 - l.burnt.at; at > left {
				return px{}
			} else if near := left - at; l.burnt.at > 0 && near < .05 { // burning
				return px{mix(t.warm(1), t.warm(.55), near/.05), 1, solid}
			}
		}
		q := px{mix(t.bg, t.leave, .34), 0, dust}
		if d := at - edge; l.glow > 0 && d < .07 {
			q.c = mix(q.c, t.warm(.7), l.glow*(1-d/.07))
		}
		return q
	}
	c := mix(t.bg, t.fg, .3) // can't be deleted
	if v >= 0 {
		c = t.warm(inSteps(v, 24))
	}
	c = t.shaded(c, inSteps(g, 4)*.13)
	if d := edge - at; l.glow > 0 && cut > 0 && d < .05 {
		c = mix(c, t.warm(1), l.glow*.8*(1-d/.05))
	}
	return px{c, v, solid}
}

// tileSpeck is one place on the map of single items.
func (a *app) tileSpeck(p *pixels, l *lane, x, y int, g float64) px {
	t := &a.theme
	fx, fy := (float64(x)+.5)/float64(p.w), (float64(y)+.5)/float64(p.h)
	for i, it := range l.items {
		b := it.box
		if b.w == 0 || fx < b.x || fy < b.y || fx >= b.x+b.w || fy >= b.y+b.h {
			continue
		}
		// Keep a sliver between tiles, unless they are too small for one.
		if right := (b.x + b.w) * float64(p.w); b.w*float64(p.w) > 3 && float64(x)+1 > right-.5 && x < p.w-1 {
			return px{}
		}
		if low := (b.y + b.h) * float64(p.h); b.h*float64(p.h) > 3 && float64(y)+1 > low-.5 && y < p.h-1 {
			return px{}
		}
		if 1-(fx-b.x)/b.w < it.cut.at+(g-.5)*.1*min(it.cut.at*8, (1-it.cut.at)*8, 1) {
			q := px{mix(t.bg, t.leave, .3), 0, dust}
			if i == a.cursor {
				q.c = mix(t.bg, t.leave, .85)
			}
			return q
		}
		c := t.warm(it.warm)
		if it.entry != nil && it.entry.Held != "" {
			c = mix(t.bg, t.fg, .3)
		}
		c = t.shaded(c, inSteps(g, 4)*.13)
		if i == a.cursor {
			c = mix(c, t.fg, .45)
		}
		return px{c, it.warm, solid}
	}
	// Everything too small for its own tile, together.
	c := mix(t.bg, t.fg, .16)
	if g > .5 {
		c = mix(t.bg, t.fg, .12)
	}
	return px{c, .1, solid}
}

// labelMap writes names on the boxes that have room for them.
func (a *app) labelMap(s *screen, l layout, p *pixels) {
	t := &a.theme
	// All lines of a label share one text colour, on a patch calm enough to read.
	put := func(x, y, w int, lines ...string) {
		var r, g, b, n float64
		for j, line := range lines {
			lines[j] = fit(line, w)
			for i := range width(lines[j]) {
				for _, q := range []px{p.get(x+i, (y+j)*2), p.get(x+i, (y+j)*2+1)} {
					if q.kind == solid {
						cr, cg, cb := q.c.parts()
						r, g, b, n = r+cr, g+cg, b+cb, n+1
					}
				}
			}
		}
		fg, calm := t.fg, none
		if n > 0 && !a.mono {
			calm = toInk(r/n, g/n, b/n)
			if fg = 0xfffaf0; light(calm) > .52 {
				fg = 0x17130f
			}
		}
		clash := light(fg) < .5 == (light(t.bg) < .5) // can't be read without the patch
		for j, line := range lines {
			for i := range width(line) {
				c := s.at(l.field.x+x+i, l.field.y+y+j)
				c.bg = none
				if calm != none && (clash || p.get(x+i, (y+j)*2).kind == solid || p.get(x+i, (y+j)*2+1).kind == solid) {
					c.bg = calm
				}
			}
			s.text(l.field.x+x, l.field.y+y+j, line, fg, j == 0)
		}
	}
	if a.opened != nil && a.open.at > .85 {
		for _, it := range a.opened.items {
			x, y := int(math.Ceil(it.box.x*float64(p.w)-.5))+1, int(math.Ceil(math.Ceil(it.box.y*float64(p.h)-.5)/2))
			w, h := int(it.box.w*float64(p.w))-3, int((it.box.y+it.box.h)*float64(p.h)/2)-y
			if w >= 7 && h >= 1 {
				lines := []string{it.tag}
				if h >= 3 {
					lines = append(lines, formatSize(it.size))
				}
				put(x, y, w, lines...)
			}
		}
		return
	}
	if a.open.at > .15 {
		return
	}
	lanes := a.lanes
	if a.leaving != nil {
		lanes = slices.Concat(lanes, a.leaving.lanes)
	}
	for i, ln := range lanes {
		b := a.shape(p, ln)
		x, y := int(math.Round(b.x))+1, int(math.Ceil(math.Round(b.y)/2))
		w, h := int(b.w)-3, int((b.y+b.h)/2)-y
		if ln.y.at < 0 || w < len(ln.name) || h < 1 {
			continue
		}
		if ours := i < len(a.lanes); a.leaving != nil && (a.uncovered(p, x, y*2) != ours || a.uncovered(p, x+max(len(ln.name), 8), y*2) != ours) {
			continue // the edge is running over it, or it's on the other side
		}
		lines := []string{ln.name}
		if size := formatSize(ln.size); h >= 3 && w >= len(size) {
			lines = append(lines, size)
		}
		put(x, y, w, lines...)
	}
	if a.room < 1 { // what a trim opened up
		x0 := int(math.Round(a.room*float64(p.w))) + 2
		num, unit, _ := strings.Cut(steadySize(float64(a.freedSoFar)), " ")
		w := bigWidth(num) + 1 + len(unit)
		if y := l.field.h/2 - 2; p.w-x0 >= w+4 && l.field.h >= 5 {
			x := l.field.x + x0 + (p.w-x0-w)/2
			s.big(x, l.field.y+y, num, func(float64) ink { return t.leave })
			s.text(x+w-len(unit), l.field.y+y+2, unit, t.leave, true)
			s.text(x, l.field.y+y+4, "free again", t.soft, false)
		}
	}
}

// shortName keeps the end of a path, which is what tells items apart.
func shortName(name string) string {
	if name != "" && (name[0] == '~' || name[0] == '/') { // a build folder: say whose it is
		dir := filepath.Dir(name)
		for slices.Contains([]string{"app", "android", "ios", "web", "src", "rust", "backend", "frontend", "server"}, filepath.Base(dir)) && strings.Count(dir, "/") > 1 {
			dir = filepath.Dir(dir)
		}
		return filepath.Base(dir)
	}
	if path, ok := strings.CutPrefix(name, "Xcode build of "); ok {
		return strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".xcworkspace"), ".xcodeproj")
	}
	if i := strings.LastIndex(name, "/"); i > 0 && !strings.HasPrefix(name, "@") && i < len(name)-1 {
		return name[i+1:]
	}
	return name
}

const chartRight = 25 // room for the names of the two lines

func (a *app) chartScale() float64 {
	top := 1.0
	for i := range a.chart {
		for t := range a.chart[i] {
			top = max(top, a.chart[i][t].to)
		}
	}
	return top * 1.06
}

func (a *app) paintChart(p *pixels) {
	t := &a.theme
	w, top := p.w-chartRight, a.chartScale()
	base := float64(p.h)
	for x := range w {
		at := float64(x) / float64(w-1) * horizon
		if at > horizon*min(a.turn.at*1.4, 1) {
			break
		}
		i := min(int(at), horizon-1)
		value := func(k int) float64 { return a.chart[k][i].at + (a.chart[k][i+1].at-a.chart[k][i].at)*(at-float64(i)) }
		y0, y1 := base*(1-value(0)/top), base*(1-value(1)/top)
		for y := range p.h {
			switch f := float64(y) + .5; {
			case f >= y1 && f < y1+1:
				p.set(x, y, px{t.warm(.95), 1, solid})
			case f >= y1:
				p.set(x, y, px{mix(t.warm(.7), t.bg, .3+.45*(f-y1)/max(base-y1, 1)+grain(x, y)*.06), .6, solid})
			case f >= y0 && f < y0+1:
				p.set(x, y, px{t.leave, .3, solid})
			case f >= y0:
				p.set(x, y, px{mix(t.bg, t.leave, .28), 0, dust})
			}
		}
	}
}

func (a *app) labelChart(s *screen, l layout) {
	t := &a.theme
	if a.without.Total[0] == 0 {
		s.text(l.field.x, l.field.y, "Working it out", t.soft, false)
		return
	}
	x := l.field.x + l.field.w - chartRight + 2
	row := func(k int) int {
		return min(int((1-a.chart[k][horizon].to/a.chartScale())*float64(l.field.h)), l.field.h-1)
	}
	y0, y1 := row(0), row(1)
	y1 = min(max(y1, y0+3), l.field.h-2)
	y0 = max(min(y0, y1-3), 0)
	value := func(k int) string { return steadySize(a.chart[k][horizon].at * float64(a.all)) }
	s.text(x, l.field.y+y0, value(0), t.leave, true)
	s.text(x, l.field.y+y0+1, "with no limits", t.soft, false)
	s.text(x, l.field.y+y1, value(1), t.warm(.95), true)
	s.text(x, l.field.y+y1+1, "with these limits", t.soft, false)
	if start := int((1-a.chart[0][0].to/a.chartScale())*float64(l.field.h)) - 1; start >= 0 {
		s.text(l.field.x, l.field.y+start, formatSize(a.all), t.leave, false)
	}
}

func (a *app) drawLegend(s *screen, l layout) {
	t := &a.theme
	y := l.legend
	if a.weeks {
		w := l.field.w - chartRight
		s.text(l.field.x, y, "now", t.soft, false)
		for _, wk := range []int{2, 4, 6} {
			s.text(l.field.x+w*wk/8-1, y, fmt.Sprintf("%d weeks", wk), t.faint, false)
		}
		s.right(l.field.x+w, y, "8 weeks", t.soft, false)
	} else {
		x := s.text(2, y, "used most ", t.soft, false)
		for i := range 10 {
			v := 1 - float64(i)/9
			if a.mono {
				x = s.text(x, y, string(shade(v)), none, false)
			} else {
				x = s.text(x, y, "■", t.warm(v), false)
			}
		}
		x = s.text(x, y, " forgotten", t.soft, false)
		if a.kind == cleanup {
			x = s.text(x+3, y, "■", mix(t.bg, t.fg, .3), false)
			x = s.text(x, y, " can't go", t.soft, false)
		}
		if a.total.drop > 0 {
			x = s.text(x+3, y, "···", t.leave, false)
			s.text(x, y, map[bool]string{false: " would go", true: " picked"}[a.kind == cleanup], t.soft, false)
		}
	}
	if a.phase == scanning || a.phase == trimming || a.inside != nil || a.kind == cleanup {
		return
	}
	x := a.w - 2 - len("map   next 8 weeks")
	for i, name := range []string{"map", "next 8 weeks"} {
		if a.weeks == (i == 1) {
			s.text(x, y, name, t.fg, true)
		} else {
			s.text(x, y, name, t.faint, false)
		}
		x += len(name) + 3
	}
}

func (a *app) drawTable(s *screen, l layout) {
	t := &a.theme
	if a.phase == scanning {
		a.drawReading(s, l)
		return
	}
	if len(a.lanes) == 0 {
		return
	}
	s.right(2+nameW+sizeW, l.table, "now", t.faint, false)
	a.drawScale(s, l)
	s.right(l.limitX, l.table, map[bool]string{false: "limit", true: "picked"}[a.kind == cleanup], t.faint, false)
	s.right(l.goX, l.table, map[phase]string{trimming: "deleted", freed: "goes"}[a.phase]+map[bool]string{true: "goes"}[a.phase == ready], t.faint, false)
	for i, ln := range append(slices.Clone(a.lanes), a.total) {
		y := l.rows + i
		picked := a.sel == i && a.phase != trimming
		name, num := t.soft, t.soft
		if picked {
			name, num = t.fg, t.fg
			s.text(0, y, "▌", t.warm(.8), false)
		}
		s.text(2, y, ln.name, name, picked)
		s.right(2+nameW+sizeW, y, formatSize(ln.size), num, false)
		a.drawBar(s, l, ln, y, picked)
		limit, c := "none", t.faint
		if ln.limit >= 0 {
			limit, c = formatSize(ln.limit), t.soft
		}
		if a.kind == cleanup {
			if limit = ""; ln != a.total {
				limit = fmt.Sprintf("%d of %d", ln.picked, len(ln.items))
			}
		}
		if picked {
			c = t.fg
			if a.typing != "" {
				limit = a.typing + "▏"
			} else if a.kind != cleanup && (a.phase == ready || a.phase == freed) {
				s.text(l.limitX-width(limit)-2, y, "‹", t.warm(.8), true)
				s.text(l.limitX+1, y, "›", t.warm(.8), true)
			}
		}
		s.right(l.limitX, y, limit, c, picked)
		if a.phase == trimming {
			if n := a.burning[ln.name]; n != nil && n.Load() > 0 {
				s.right(l.goX, y, formatSize(n.Load()), t.warm(.8), false)
			}
		} else if ln.drop > 0 {
			s.right(l.goX, y, formatSize(ln.drop), t.leave, picked)
		} else if ln.limit >= 0 {
			s.right(l.goX, y, "fits", t.faint, false)
		}
	}
}

// drawScale writes a few sizes above the bars, where they are on them.
func (a *app) drawScale(s *screen, l layout) {
	top := float64(a.all) * a.span.at
	free := l.barX + l.barW // to the left of what's written
	for p := 1e13; p >= 1e6; p /= 10 {
		for _, m := range []float64{5, 2, 1} {
			str := formatSize(int64(m * p))
			x := l.barX + int(math.Sqrt(m*p/top)*float64(l.barW)) - width(str)/2
			if m*p <= top && x >= l.barX && x+width(str) <= free {
				s.text(x, l.table, str, a.theme.faint, false)
				free = x - 5
			}
		}
	}
}

// drawBar shows one language, warmest first, with its limit.
func (a *app) drawBar(s *screen, l layout, ln *lane, y int, picked bool) {
	t := &a.theme
	n := float64(l.barW)
	end := ln.fill.at * n
	if ln.size > 0 && ln.fill.to > 0 {
		end = max(end, min(ln.fill.at/ln.fill.to, 1)) // never less than one mark
	}
	keep := end * math.Sqrt(max(1-ln.cut.at, 0))
	burnt := end * math.Sqrt(max(1-ln.burnt.at, 0))
	for i := range l.barW {
		at := float64(i) + .5
		c := s.at(l.barX+i, y)
		switch {
		case at >= end:
			continue
		case at < keep:
			v := ln.curve[int(at/end*at/end*255.99)]
			c.ch, c.fg = '■', mix(t.bg, t.fg, .3)
			if v >= 0 {
				c.fg = t.warm(v)
			}
			if a.mono {
				c.ch, c.fg = shade(v), none
			}
			if !picked {
				c.fg = t.shaded(c.fg, .3)
			}
		case a.phase == trimming && at >= burnt:
			continue
		default:
			c.ch, c.fg = '·', mix(t.bg, t.leave, .5)
			if picked {
				c.fg = mix(t.bg, t.leave, .8)
			}
		}
	}
	if ln.limit >= 0 {
		x := l.barX + int(min(max(ln.mark.at*n, 0), n-1))
		c := t.soft
		if picked {
			c = t.fg
		}
		s.text(x, y, "┃", c, picked)
	}
}

// drawDetails says more about the picked row, or about what just happened.
func (a *app) drawDetails(s *screen, l layout) {
	t := &a.theme
	w := a.w - 4
	if a.phase == scanning && a.note == "" {
		a.drawWhere(s, l)
		return
	}
	if a.phase == trimming && a.note == "" || a.phase != scanning && len(a.lanes) == 0 {
		return
	}
	if a.ask != "" {
		a.drawAsk(s, l)
		return
	}
	if a.note != "" {
		c := t.fg
		if a.bad {
			c = t.bad
		}
		for i, line := range wrap(a.note, w, 2) {
			s.text(2, l.detail+i, line, c, false)
		}
		return
	}
	ln := a.lane()
	if a.weeks {
		s.text(2, l.detail, fit(a.weeksNote(), w), t.soft, false)
		s.text(2, l.detail+1, fit(a.againNote(), w), t.soft, false)
		return
	}
	if a.kind == cleanup {
		a.drawAbout(s, l, ln)
		return
	}
	x := 2
	if ln == a.total {
		s.text(x, l.detail, fit("All of them together. This limit applies after the ones above.", w), t.soft, false)
	} else {
		for i, st := range ln.stores {
			str := st.Name + " " + formatSize(st.Size())
			if i > 0 {
				str = "   " + str
			}
			if x+width(str) > a.w-2 {
				break
			}
			x = s.text(x, l.detail, str, t.soft, false)
		}
	}
	second := ""
	switch {
	case ln.over > 0:
		second = fmt.Sprintf("Still %s over: the rest was used in the last %s, or can't be deleted.", formatSize(ln.over), a.cfg.KeepRecent)
	case ln == a.total && ln.limit < 0 && len(a.limits()) > 0:
		second = "No limit on the total, so each language just keeps to its own."
	case ln.limit < 0 && ln.drop == 0:
		second = "No limit, so nothing here is deleted. ← trims it, → leaves room to grow, or type a size."
		if width(second) > w {
			second = "No limit: nothing is deleted. ← → or a number sets one."
		}
	case ln.drop > 0 && ln != a.total:
		i := len(ln.items) - 1
		for i > 0 && ln.items[i].name == "" {
			i--
		}
		second = "First to go: " + ln.items[i].name + ", " + ln.items[i].why
	case ln.limit > ln.size && ln.drop == 0:
		second = "It fits, with " + formatSize(ln.limit-ln.size) + " of room to grow. Nothing is deleted until it's full."
	}
	s.text(2, l.detail+1, fit(second, w), t.soft, false)
}

// drawAbout says what's in a group of things to clean up, and what may go.
func (a *app) drawAbout(s *screen, l layout, ln *lane) {
	t, w := &a.theme, a.w-4
	if ln == a.total {
		first := "All of it together. Space picks everything that can come back or is only scrap."
		s.text(2, l.detail, fit(first, w), t.soft, false)
		s.text(2, l.detail+1, fit(strings.Join(a.notes, " "), w), t.soft, false)
		return
	}
	var parts []string
	for _, st := range ln.stores {
		parts = append(parts, st.Name+" "+formatSize(st.Size()))
	}
	s.text(2, l.detail, fit(strings.Join(parts, "   "), w), t.soft, false)
	var easy, alone, held int64
	for _, it := range ln.items {
		switch e := it.entry; {
		case e.Held != "":
			held += e.Size
		case e.Loses != "":
			alone += e.Size
		default:
			easy += e.Size
		}
	}
	parts = nil
	if easy > 0 {
		parts = append(parts, "Space picks "+formatSize(easy)+".")
	}
	if alone > 0 {
		parts = append(parts, formatSize(alone)+" loses something: enter, to pick one by one.")
	}
	if held > 0 {
		parts = append(parts, formatSize(held)+" can't go: enter shows why.")
	}
	s.text(2, l.detail+1, fit(strings.Join(parts, " "), w), t.soft, false)
}

func (a *app) weeksNote() string {
	note := "If the next 8 weeks go like the last 8."
	if a.forecast != nil && a.forecast.Days < 28 {
		note = fmt.Sprintf("Your caches only go back %.0f days, so this is a rough guess.", a.forecast.Days)
	}
	return note
}

func (a *app) againNote() string {
	how := "a guess; [ and ] change it"
	if a.againKnown {
		how = "measured from your trims"
	}
	return fmt.Sprintf("If %.0f%% of what goes is needed again (%s): %s to %s.", a.again*100, how,
		formatSize(int64(a.with.Download+a.with.Rebuild)), [2]string{"download", "build"}[a.kind])
}

func (a *app) drawAsk(s *screen, l layout) {
	t := &a.theme
	if a.ask == "quit" {
		s.text(2, l.detail, "Save these limits before you go?", t.fg, true)
		return
	}
	if a.kind == cleanup {
		var lost, names []string
		for _, e := range slices.Backward(a.plan.Drop) {
			names = append(names, e.title())
			if e.Loses != "" {
				lost = append(lost, e.title()+" (loses "+e.Loses+")")
			}
		}
		s.text(2, l.detail, "Clear "+formatSize(a.canGo())+" for good: "+plural(len(a.plan.Drop), "thing")+"?", t.fg, true)
		if len(lost) > 0 {
			s.text(2, l.detail+1, fit("With "+strings.Join(lost, ", "), a.w-4), t.bad, false)
		} else {
			s.text(2, l.detail+1, fit(strings.Join(names, ", "), a.w-4), t.soft, false)
		}
		return
	}
	s.text(2, l.detail, "Delete "+formatSize(a.canGo())+" of "+kinds[a.kind]+"?", t.fg, true)
	why := "It's what you use least. Anything needed again is downloaded again."
	if a.kind == builds {
		why = "It's what you use least. Anything needed again is built again."
	}
	c := t.soft
	if len(a.busy) > 0 {
		why, c = strings.Join(a.why, " "), t.fg
	}
	s.text(2, l.detail+1, fit(why, a.w-4), c, false)
}

// drawList shows a language's items from most to least useful, with the limit
// as a line between what stays and what goes.
func (a *app) drawList(s *screen, l layout) {
	t := &a.theme
	ln := a.inside
	limit := "no limit"
	if ln.limit >= 0 {
		limit = formatSize(ln.limit) + " limit"
	}
	if a.typing != "" {
		limit = a.typing + "▏"
	}
	if a.kind == cleanup {
		limit = fmt.Sprintf("%d of %d picked", ln.picked, len(ln.items))
	}
	s.text(2, l.table, fit(fmt.Sprintf("%s here", formatSize(ln.size)), 30), t.faint, false)
	s.right(a.w-2, l.table, limit, t.fg, true)
	if ln.drop > 0 {
		s.right(a.w-2-width(limit)-3, l.table, formatSize(ln.drop)+" would go", t.leave, false)
	}

	n := a.listHeight()
	line := a.limitLine()
	y, nameEnd := l.rows, 15+(a.w-17)*58/100
	if a.kind == cleanup { // the reasons are longer than the names
		nameEnd = 15 + (a.w-17)*42/100
	}
	for i := a.top; i < len(ln.items) && y < l.rows+n; i++ {
		if i == line {
			label := " " + limit + " "
			s.text(2, y, strings.Repeat("─", a.w-4), t.faint, false)
			s.text(5, y, label, t.fg, true)
			s.right(a.w-4, y, " below this goes ", t.leave, false)
			if y++; y >= l.rows+n {
				break
			}
		}
		it := ln.items[i]
		name, rest := t.fg, t.soft
		if it.gone > 0 {
			name = t.soft
			if it.gone < it.size {
				name = t.fg
			}
		}
		if i == a.cursor {
			s.fill(1, y, a.w-2, 1, t.panel)
			s.text(0, y, "▌", t.warm(.8), false)
			name = t.fg
		}
		mark, c := "■", t.warm(it.warm)
		if a.mono {
			mark, c = string(shade(it.warm)), none
		}
		if it.entry != nil && it.entry.Held != "" {
			c = mix(t.bg, t.fg, .3)
			if name != t.fg || i != a.cursor {
				name = t.soft
			}
		}
		if it.gone > 0 {
			mark, c = "·", t.leave
			if a.kind == cleanup {
				mark = "✓"
			}
		}
		s.text(2, y, mark, c, false)
		s.right(13, y, formatSize(it.size), rest, false)
		s.text(15, y, fitMiddle(it.name, nameEnd-16), name, i == a.cursor)
		why := it.why
		if it.gone > 0 && it.gone < it.size {
			why = formatSize(it.gone) + " of it goes; " + why
		}
		s.text(nameEnd, y, fit(why, a.w-2-nameEnd), rest, false)
		y++
	}
	if len(ln.items) > n { // where we are in the list
		h := max(n*n/len(ln.items), 1)
		at := (n - h) * a.top / max(len(ln.items)-n+1, 1)
		for i := range h {
			s.text(a.w-1, l.rows+min(at, n-h)+i, "▐", t.faint, false)
		}
	}
}

// limitLine is the first item below the limit, which has a line above it; -1
// when there's none.
func (a *app) limitLine() int {
	if a.kind == cleanup {
		return -1
	}
	return slices.IndexFunc(a.inside.items, func(it *item) bool { return it.gone > 0 })
}

// itemAt is the item shown on a line of the screen, or -1.
func (a *app) itemAt(y int, l layout) int {
	i := a.top + y - l.rows
	line := a.limitLine()
	if line >= a.top && i >= line {
		if i == line {
			return -1 // the limit itself
		}
		i--
	}
	if y < l.rows || y >= l.rows+a.listHeight() || i >= len(a.inside.items) {
		return -1
	}
	return i
}

func (a *app) drawSparks(s *screen) {
	t := &a.theme
	for _, k := range a.sparks {
		x, y := int(math.Round(k.x)), int(math.Round(k.y))
		c := s.at(x, y/2)
		if y < 0 || c.ch != 0 && c.ch != '·' {
			continue
		}
		f := k.age / k.life
		c.ch, c.bg = '▀', none
		if y%2 == 1 {
			c.ch = '▄'
		}
		c.fg = mix(t.warm(1-f*.8), t.bg, f*f)
		if a.mono {
			c.ch, c.fg = '\'', none
		}
	}
}

func (a *app) drawKeys(s *screen, l layout) {
	t := &a.theme
	var keys [][2]string
	turn := [2]string{"tab", kinds[a.tabAt(1)]}
	switch {
	case a.ask == "quit":
		keys = [][2]string{{"y", "save"}, {"n", "don't"}, {"esc", "stay"}}
	case a.ask == "trim":
		keys = [][2]string{{"y", "delete"}, {"esc", "keep everything"}}
	case a.typing != "":
		keys = [][2]string{{"enter", "set limit"}, {"esc", "cancel"}, {"", "GB unless you write MB or TB"}}
	case a.phase == scanning:
		keys = [][2]string{turn, {"q", "quit"}}
	case a.phase == trimming:
		keys = [][2]string{{"esc", "stop"}}
	case a.kind == cleanup && a.inside != nil:
		keys = [][2]string{{"space", "pick"}, {"p", "whole project"}, {"a", "all that can come back"}, {"x", "none"}, {"t", "clear"}, {"esc", "back"}, {"?", "help"}}
		if ln := a.inside; ln.name != "agents" && ln.name != "node_modules" {
			keys = slices.Delete(keys, 1, 2)
		}
	case a.kind == cleanup && len(a.lanes) > 0 && a.total.drop > 0:
		keys = [][2]string{{"t", "clear"}, {"space", "pick"}, {"x", "none"}, {"enter", "look inside"}, turn, {"?", "help"}, {"q", "quit"}}
	case a.kind == cleanup && len(a.lanes) > 0:
		keys = [][2]string{{"space", "pick"}, {"enter", "look inside"}, {"a", "all that can come back"}, turn, {"r", "scan again"}, {"?", "help"}, {"q", "quit"}}
	case a.inside != nil:
		keys = [][2]string{{"↑↓", "move"}, {"←→", "limit"}, {"esc", "back"}, {"t", "trim"}, {"s", "save"}, {"?", "help"}}
	case len(a.lanes) == 0:
		keys = [][2]string{turn, {"r", "scan again"}, {"?", "help"}, {"q", "quit"}}
	case a.phase == freed && !a.background:
		keys = [][2]string{{"b", "keep it this way, every 6 hours"}, turn, {"r", "scan again"}, {"?", "help"}, {"q", "quit"}}
	case a.weeks:
		keys = [][2]string{{"←→", "limit"}, {"w", "map"}, turn, {"t", "trim"}, {"s", "save"}, {"↑↓", "language"}, {"?", "help"}, {"q", "quit"}}
	case len(a.limits()) == 0:
		keys = [][2]string{{"a", "suggest limits"}, {"←→", "set one"}, turn, {"enter", "look inside"}, {"w", "next 8 weeks"}, {"?", "help"}, {"q", "quit"}}
	default:
		keys = [][2]string{{"←→", "limit"}, turn, {"t", "trim"}, {"s", "save"}, {"enter", "look inside"}, {"w", "next 8 weeks"}, {"?", "help"}, {"q", "quit"}}
	}
	if l.legend < 0 { // no chart to show
		keys = slices.DeleteFunc(keys, func(k [2]string) bool { return k[0] == "w" })
	}
	need := func() int {
		n := 0
		for _, k := range keys {
			n += width(k[0]) + width(k[1]) + 4
		}
		return n
	}
	for len(keys) > 2 && need() > a.w { // help and quit stay longest
		keys = slices.Delete(keys, len(keys)-3, len(keys)-2)
	}
	x := 2
	for _, k := range keys {
		if k[0] != "" {
			x = s.text(x, l.foot, k[0], t.fg, true) + 1
		}
		x = s.text(x, l.foot, k[1], t.soft, false) + 3
	}
}

var helpKeys = [][2]string{
	{"↑ ↓", "pick a language"}, {"← →", "lower or raise its limit"}, {"0-9", "type a limit, such as 15 or 500MB"}, {"x", "remove the limit"},
	{"a", "suggest limits from your projects"}, {"u", "undo: back to the saved limits"}, {"enter", "look inside a language"}, {"tab", "downloads, builds, or clean up"}, {"w", "map, or the next 8 weeks"}, {"", ""},
	{"s", "save the limits"}, {"t", "trim now (asks first)"}, {"b", "trim by itself every 6 hours, on or off"}, {"r", "scan again"}, {"q", "quit"},
}

var pickKeys = [][2]string{
	{"↑ ↓", "pick a group"}, {"enter", "look inside it"}, {"space", "pick this, or let it go"}, {"p", "pick this whole project (inside agents)"},
	{"a", "pick all that can come back"}, {"x", "pick nothing"}, {"t", "clear what's picked (asks first)"}, {"", ""},
	{"tab", "downloads, builds, or clean up"}, {"r", "scan again"}, {"q", "quit"},
}

func (a *app) drawHelp(s *screen) {
	t := &a.theme
	helpKeys, mouse := helpKeys, "The mouse works too: drag a bar to set its limit."
	if a.kind == cleanup {
		helpKeys, mouse = pickKeys, "With the mouse: click a thing twice to pick it."
	}
	for i := range s.cells { // everything else steps back
		c := &s.cells[i]
		if c.fg != none {
			c.fg = mix(c.fg, t.bg, .72)
		}
		if c.bg != none {
			c.bg = mix(c.bg, t.bg, .72)
		}
	}
	w, h := 56, len(helpKeys)+6
	if h > a.h {
		h = a.h
	}
	x, y := (a.w-w)/2, (a.h-h)/2
	s.fill(x, y, w, h, t.panel)
	s.text(x+3, y+1, "Keys", t.fg, true)
	row := y + 3
	for _, k := range helpKeys {
		if row >= y+h-1 {
			break
		}
		s.right(x+9, row, k[0], t.warm(.85), true)
		s.text(x+12, row, k[1], t.fg, false)
		row++
	}
	if row+1 < y+h {
		s.text(x+3, row+1, mouse, t.soft, false)
	}
}

// wrap breaks text into at most n lines.
func wrap(str string, w, n int) []string {
	var lines []string
	line := ""
	for word := range strings.FieldsSeq(str) {
		if line != "" && width(line)+1+width(word) > w {
			lines, line = append(lines, line), ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	lines = append(lines, line)
	if len(lines) > n {
		lines[n-1] = fit(strings.Join(lines[n-1:], " "), w)
		lines = lines[:n]
	}
	return lines
}
