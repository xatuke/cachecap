package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
)

// work is how far reading one cache is. A store that nobody watches has none.
type work struct {
	todo, did atomic.Int64 // things to measure, and how many are
	files     atomic.Int64
	at        atomic.Pointer[string] // the folder it's in
}

func (w *work) expect(n int) {
	if w != nil {
		w.todo.Add(int64(n))
	}
}

func (w *work) finish() {
	if w != nil {
		w.did.Add(1)
	}
}

func (w *work) read(dir string, files int64) {
	if w != nil {
		w.files.Add(files)
		w.at.Store(&dir)
	}
}

// How many files each store had the last time. It's the best guess of how much
// there is to read, so that the bar moves evenly.
func lastReadPath() string { return filepath.Join(stateDir(), "read.json") }

func lastRead() map[string]int64 {
	files := map[string]int64{}
	if data, err := os.ReadFile(lastReadPath()); err == nil {
		_ = json.Unmarshal(data, &files)
	}
	return files
}

func rememberRead(stores []*Store) {
	files := map[string]int64{}
	for _, s := range stores {
		files[s.Name] = s.work.files.Load()
	}
	if data, err := json.Marshal(files); err == nil {
		_ = writeFileAtomic(lastReadPath(), data, 0o600) // only for the bar
	}
}

// share is how much of some stores has been read, from 0 to 1. Only what is
// finished counts as whole.
func (s *side) share(stores []*Store, last map[string]int64) float64 {
	var all, done, known float64
	for _, st := range stores {
		known += float64(last[st.Name])
	}
	for _, st := range stores {
		weight := 1.0
		if known > 0 {
			weight = float64(last[st.Name]) + known*.02 + 1
		}
		part := 0.0
		if todo, files := float64(st.work.todo.Load()), float64(st.work.files.Load()); s.read[st.Name] {
			part = 1
		} else if n := float64(last[st.Name]); n > 500 {
			part = min(files/n, .97)
		} else if todo > 0 {
			part = .97 * float64(st.work.did.Load()) / todo
		}
		all += weight
		done += weight * part
	}
	return done / max(all, 1)
}

// reads lists the groups of a tab in the order to show them while it's read:
// what has been found by size, then the ones that nothing is known of yet.
func (a *app) reads() []string {
	var names []string
	for _, l := range a.lanes {
		names = append(names, l.name)
	}
	for _, st := range a.scans {
		if !slices.Contains(names, st.Lang) && !a.finished(st.Lang) {
			names = append(names, st.Lang)
		}
	}
	return names
}

func (a *app) storesOf(lang string) []*Store {
	return slices.DeleteFunc(slices.Clone(a.scans), func(s *Store) bool { return s.Lang != lang })
}

func (a *app) finished(lang string) bool {
	return !slices.ContainsFunc(a.scans, func(s *Store) bool { return s.Lang == lang && !a.read[s.Name] })
}

// spinner turns while something is going on.
func (a *app) spinner() string {
	if a.still {
		return "…"
	}
	return string([]rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[int(a.clock*12)%10])
}

// track draws how far something is: a line that fills up, with a light running
// over it for as long as it isn't done. Below 0 it isn't known how far.
func (a *app) track(s *screen, x, y, w int, share float64) {
	t := &a.theme
	end := share * float64(w)
	at := math.Mod(a.clock*.8, 1.3) - .15
	for i := range w {
		f := (float64(i) + .5) / float64(w)
		on := float64(i)+.5 < end
		c := mix(t.bg, t.fg, .16)
		if on {
			c = t.warm(.55 + .3*f)
		}
		if d := math.Abs(f-at) * float64(w) / 5; d < 1 && !a.still {
			light := math.Round((1-d)*4) / 4
			if on {
				c = mix(c, t.fg, .6*light)
			} else {
				c = mix(c, t.warm(.8), .55*light)
			}
		}
		ch := "━"
		if a.mono && !on {
			ch = "·"
		}
		s.text(x+i, y, ch, c, false)
	}
}

// drawReading is the table while a tab is being read: every group is there from
// the start, and says how far it is.
func (a *app) drawReading(s *screen, l layout) {
	t := &a.theme
	if len(a.scans) == 0 {
		return
	}
	found := map[string]*lane{}
	for _, ln := range a.lanes {
		found[ln.name] = ln
	}
	y := l.rows
	for _, name := range a.reads() {
		ln, done := found[name], a.finished(name)
		c := t.soft
		if done {
			c = t.fg
		}
		s.text(2, y, name, c, false)
		if ln != nil {
			s.right(2+nameW+sizeW, y, formatSize(ln.size), c, false)
		}
		if done {
			a.drawBar(s, l, ln, y, true)
			s.right(l.goX, y, "✓", t.warm(.8), true)
		} else {
			a.track(s, l.barX, y, l.barW, a.share(a.storesOf(name), a.last))
			s.right(l.goX, y, a.spinner(), t.warm(.8), true)
			s.right(l.goX-2, y, fit("reading", l.goX-2-l.barX-l.barW), t.soft, false)
		}
		y++
	}
	s.text(2, y, "total", t.soft, false)
	s.right(2+nameW+sizeW, y, formatSize(a.all), t.soft, false)
}

// drawWhere says what's being read right now, and what can be done meanwhile.
func (a *app) drawWhere(s *screen, l layout) {
	t, w := &a.theme, a.w-4
	if a.where != "" {
		s.text(2, l.detail, fitMiddle("Reading "+a.where, w), t.soft, false)
	}
	var others []string
	for k, side := range a.sides {
		if side.phase == ready && len(side.lanes) > 0 {
			others = append(others, kinds[k])
		}
	}
	if len(others) > 0 {
		s.text(2, l.detail+1, fit("You can use "+strings.Join(others, " and ")+" meanwhile: tab.", w), t.soft, false)
	}
}

// look notes which folder is being read, a few times a second.
func (a *app) look() {
	if now := int(a.clock * 8); now == a.looked && a.where != "" {
		return
	} else {
		a.looked = now
	}
	a.where = ""
	for _, st := range a.scans { // the one that has been at it longest is the one that's waited for
		if at := st.work.at.Load(); at != nil && !a.read[st.Name] {
			a.where = strings.Replace(*at, home(), "~", 1)
		}
	}
}
