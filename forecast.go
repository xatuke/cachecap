package main

import (
	"cmp"
	"math"
	"slices"
	"time"
)

const goBuildCache = "Go build cache"

// The forecast replays the last eight weeks as the next eight, on groups of
// entries instead of single files. Times are in days from now; past is negative.
type chunk struct {
	lang       int
	goBuild    bool
	built      bool
	used, born float64
	current    float64 // uses by projects active this week, which stay active
	quiet      float64 // uses by other projects, which go on fading
	orphan     bool
	whole      bool // one large item, which goes entirely or not at all
	size       float64
}

type Forecast struct {
	chunks []chunk
	other  []float64 // per language: counted, but never deleted
	goDays []float64 // what a day of Go builds writes, for the last five full days
	Days   float64   // how far back the caches go; under eight weeks is a rougher guess
}

type Future struct {
	Total             [horizon + 1]float64
	Download, Rebuild float64 // needed again after being deleted
}

func newForecast(k kind, stores []*Store, h *History, now time.Time) *Forecast {
	f := &Forecast{other: make([]float64, len(languages)), goDays: make([]float64, 5)}
	round := func(v float64) float64 { return math.Round(v*10) / 10 }
	groups := map[chunk]float64{}
	add := func(c chunk) {
		if c.size >= 20e6 {
			c.whole = true
			f.chunks = append(f.chunks, c)
			return
		}
		size := c.size
		c.size = 0
		groups[c] += size
	}
	for _, s := range ofKind(stores, k) {
		l := slices.Index(languages, s.Lang)
		f.other[l] += float64(s.Other)
		for _, e := range s.Entries {
			c := chunk{lang: l, goBuild: s.Name == goBuildCache, built: s.built, orphan: e.Orphan, size: float64(e.Size)}
			c.used = -round(max(now.Sub(e.LastUsed).Hours()/24, 0))
			c.born = min(-round(now.Sub(e.Born).Hours()/24), c.used)
			for _, t := range e.Refs {
				if age := now.Sub(t); age <= 7*day {
					c.current += decay(age)
				} else {
					c.quiet += decay(age)
				}
			}
			c.current, c.quiet = round(c.current), round(c.quiet)
			if c.goBuild {
				if d := int(math.Round(-c.born)); d >= 1 && d <= 5 {
					f.goDays[5-d] += c.size
				}
			}
			add(c)
		}
	}
	for c, size := range groups {
		c.size = size
		f.chunks = append(f.chunks, c)
	}
	// What earlier trims deleted did arrive, so the next weeks bring as much.
	for l, lang := range languages {
		for d, size := range h.Arrived[limitName(lang, k)] {
			if t, err := time.ParseInLocation(dayForm, d, now.Location()); err == nil {
				born := -math.Round(now.Sub(t).Hours() / 24)
				f.chunks = append(f.chunks, chunk{lang: l, used: math.Inf(-1), born: born, size: float64(size)})
			}
		}
	}
	slices.SortFunc(f.chunks, func(a, b chunk) int { return cmp.Or(cmp.Compare(a.born, b.born), cmp.Compare(b.size, a.size)) })
	// A few old things don't make a long history, so it starts where all but a
	// twentieth had yet to arrive.
	var all, seen float64
	for _, c := range f.chunks {
		if !c.goBuild {
			all += c.size
		}
	}
	for _, c := range f.chunks { // oldest first
		if c.goBuild {
			continue
		}
		if seen += c.size; seen > all/20 {
			f.Days = -c.born
			break
		}
	}
	return f
}

func (c chunk) score(t float64) float64 {
	if c.orphan {
		return 0
	}
	fade := func(age float64) float64 { return math.Exp2(-max(age, 0) / 30) }
	return fade(t-c.used) + c.quiet*fade(t) + c.current
}

// trimAt cuts one language (or all, when lang is -1) down to a limit.
func trimAt(items []chunk, other, limit float64, lang int, t, keepDays float64) (keep, gone []chunk) {
	size := other
	var order []int
	for i, c := range items {
		if lang >= 0 && c.lang != lang {
			continue
		}
		size += c.size
		if t-c.used >= keepDays {
			order = append(order, i)
		}
	}
	if limit < 0 || size <= limit {
		return items, nil
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(items[a].score(t), items[b].score(t)), cmp.Compare(items[b].size, items[a].size))
	})
	for _, i := range order {
		if size <= limit {
			break
		}
		cut := items[i]
		if !cut.whole {
			cut.size = min(cut.size, size-limit)
		}
		size -= cut.size
		items[i].size -= cut.size
		gone = append(gone, cut)
	}
	return slices.DeleteFunc(items, func(c chunk) bool { return c.size <= 0 }), gone
}

// run plays eight weeks with a trim each day. again is the share of deleted
// data that is needed after all, and comes back within two weeks.
func (f *Forecast) run(limits Limits, keepRecent time.Duration, again float64) Future {
	var out Future
	var items []chunk
	for _, ch := range f.chunks {
		if !math.IsInf(ch.used, -1) {
			items = append(items, ch)
		}
	}
	other := 0.0
	for _, n := range f.other {
		other += n
	}
	keepDays := keepRecent.Hours() / 24
	type sort struct {
		lang           int
		goBuild, built bool
	}
	back := map[int]map[sort]float64{}
	for t := 0; t <= horizon; t++ {
		at := float64(t)
		if t > 0 {
			items = slices.DeleteFunc(items, func(c chunk) bool { return c.goBuild && at-c.used >= 5 }) // Go's own rule
			for _, ch := range f.chunks {
				if !ch.goBuild && int(math.Ceil(horizon+ch.born)) == t {
					ch.orphan, ch.used = false, at
					items = append(items, ch)
				}
			}
			if n := f.goDays[(t-1)%5]; n > 0 {
				items = append(items, chunk{lang: slices.Index(languages, "go"), goBuild: true, built: true, used: at, size: n})
			}
			for k, size := range back[t] {
				items = append(items, chunk{lang: k.lang, goBuild: k.goBuild, built: k.built, used: at, size: size})
				if k.built {
					out.Rebuild += size
				} else {
					out.Download += size
				}
			}
		}
		var gone []chunk
		cut := func(other, limit float64, lang int) {
			var g []chunk
			items, g = trimAt(items, other, limit, lang, at, keepDays)
			gone = append(gone, g...)
		}
		for l, lang := range languages {
			cut(f.other[l], float64(limits.of(lang)), l)
		}
		cut(other, float64(limits.of("total")), -1)
		for _, g := range gone {
			if g.orphan {
				continue
			}
			for d := 1; d <= 14; d++ {
				if back[t+d] == nil {
					back[t+d] = map[sort]float64{}
				}
				back[t+d][sort{g.lang, g.goBuild, g.built}] += g.size * again / 14
			}
		}
		out.Total[t] = other
		for _, c := range items {
			out.Total[t] += c.size
		}
	}
	return out
}
