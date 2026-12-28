package main

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

// halfLife is how long it takes for one use to count half as much.
const halfLife = 30 * 24 * time.Hour

// score is higher for what is worth keeping. Each project that needs a package
// counts as a use, and so does the cache's own last use; older uses count for
// less. So a package that five current projects share outranks one that was
// downloaded yesterday for a single try.
func (e *Entry) score(now time.Time) float64 {
	if e.Orphan {
		return 0
	}
	s := decay(now.Sub(e.LastUsed))
	for _, t := range e.Refs {
		s += decay(now.Sub(t))
	}
	return s
}

func decay(age time.Duration) float64 {
	return math.Exp2(-float64(max(age, 0)) / float64(halfLife))
}

type Plan struct {
	Drop    []*Entry
	dropped []bool // the same, for each entry of the ranking
	// Over is how far a language (or "total") stays above its limit, because
	// the rest was used too recently or can't be deleted.
	Over map[string]int64
}

// Ranking is every entry that may be deleted, least useful first. Sorting is
// the slow part, so it's done once and any number of limits are tried on it.
type Ranking struct {
	stores []*Store
	order  []*Entry
}

func rank(stores []*Store, keepRecent time.Duration, now time.Time) Ranking {
	r := Ranking{stores: stores}
	for _, s := range stores {
		for _, e := range s.Entries {
			e.worth, e.place = e.score(now), 0
			if e.Size > 0 && (s.cleanup && e.Held == "" || !s.cleanup && now.Sub(e.LastUsed) >= keepRecent) {
				r.order = append(r.order, e)
			}
		}
	}
	slices.SortFunc(r.order, func(a, b *Entry) int {
		return cmp.Or(cmp.Compare(a.worth, b.worth), cmp.Compare(b.Size, a.Size))
	})
	for i, e := range r.order {
		e.place = i + 1
	}
	return r
}

// plan picks the least useful entries until every limit holds.
func (r Ranking) plan(limits Limits) Plan {
	dropped := make([]bool, len(r.order))
	p := Plan{Over: map[string]int64{}, dropped: dropped}
	left := map[string]int64{}
	var all int64
	for _, s := range r.stores {
		left[s.Lang] += s.Size()
		all += s.Size()
	}
	fit := func(label string, size, limit int64, lang string) {
		if limit < 0 {
			return
		}
		for i, e := range r.order {
			if size <= limit {
				return
			}
			if dropped[i] || lang != "" && e.Store.Lang != lang {
				continue
			}
			size -= e.Size
			all -= e.Size
			dropped[i] = true
			p.Drop = append(p.Drop, e)
		}
		if size > limit {
			p.Over[label] = size - limit
		}
	}
	for _, lang := range languages {
		fit(lang, left[lang], limits.of(lang), lang)
	}
	fit("total", all, limits.of("total"), "")
	return p
}

// pick plans to delete what was picked by hand.
func (r Ranking) pick(picked map[*Entry]bool) Plan {
	p := Plan{Over: map[string]int64{}, dropped: make([]bool, len(r.order))}
	for i, e := range r.order {
		if picked[e] {
			p.dropped[i] = true
			p.Drop = append(p.Drop, e)
		}
	}
	return p
}

// makePlan plans downloads and builds, each by their own limits.
func makePlan(stores []*Store, c Config, now time.Time) Plan {
	both := Plan{Over: map[string]int64{}}
	for k := range limited {
		p := rank(ofKind(stores, kind(k)), c.keepRecent(), now).plan(c.limits(kind(k)))
		both.Drop = append(both.Drop, p.Drop...)
		for lang, n := range p.Over {
			both.Over[limitName(lang, kind(k))] = n
		}
	}
	return both
}

func ofKind(stores []*Store, k kind) []*Store {
	var out []*Store
	for _, s := range stores {
		if s.kind() == k {
			out = append(out, s)
		}
	}
	return out
}

type Result struct {
	Freed   int64
	Count   int
	Gone    map[*Entry]bool
	Skipped map[string]string // store -> why nothing was deleted there
	Errors  []error
}

// apply deletes what the plan picked, one store at a time. It calls step (if
// given) after every entry, and stops early when that returns false.
func (p Plan) apply(started time.Time, force bool, step func(e *Entry, done bool) bool) Result {
	r := Result{Skipped: map[string]string{}, Gone: map[*Entry]bool{}}
	refreshProcesses()
	stopped := false
	byStore := map[*Store][]*Entry{}
	var order []*Store
	for _, e := range p.Drop {
		if byStore[e.Store] == nil {
			order = append(order, e.Store)
		}
		byStore[e.Store] = append(byStore[e.Store], e)
	}
	for _, s := range order {
		if stopped {
			break
		}
		if why := s.inUse(); why != "" && !force {
			r.Skipped[s.Name] = why
			continue
		}
		unlock := func() {}
		if s.lock != nil {
			var err error
			if unlock, err = s.lock(s); errors.Is(err, errLocked) {
				r.Skipped[s.Name] = err.Error()
				continue
			} else if err != nil {
				r.Errors = append(r.Errors, fmt.Errorf("%s: %w", s.Name, err))
				continue
			}
		}
		_ = removeAll(trashDir(s)) // left by a run that was cut short
		for _, e := range byStore[s] {
			done, err := e.delete(trashDir(s), started)
			var held heldError
			switch {
			case errors.As(err, &held):
				r.Skipped[e.title()] = string(held)
			case errors.Is(err, errLocked):
				if s.inProjects {
					r.Skipped[e.Name] = "in use, or changed just now"
				}
			case err != nil:
				r.Errors = append(r.Errors, fmt.Errorf("%s: %w", s.Name, err))
			case done:
				r.Freed += e.Size
				r.Count++
				r.Gone[e] = true
			}
			if step != nil && !step(e, done) {
				stopped = true
				break
			}
		}
		_ = os.Remove(trashDir(s))
		if s.after != nil {
			if err := s.after(s); err != nil {
				r.Errors = append(r.Errors, fmt.Errorf("%s: %w", s.Name, err))
			}
		}
		unlock()
	}
	return r
}

// why explains an entry's rank in a few words.
func (e *Entry) why(now time.Time) string {
	if e.Store.cleanup {
		about := []string{}
		if e.Held != "" {
			about = append(about, "can't go: "+e.Held)
		} else if e.Loses != "" {
			about = append(about, "loses "+e.Loses)
		}
		if !e.LastUsed.IsZero() && !strings.HasPrefix(e.Held, "used ") && !strings.HasSuffix(e.Loses, " ago") {
			about = append(about, "last used "+formatAge(now.Sub(e.LastUsed))+" ago")
		}
		if e.Note != "" && e.Held == "" {
			about = append(about, e.Note)
		}
		return strings.Join(about, "; ")
	}
	if e.Orphan {
		return "its project is gone"
	}
	age := formatAge(now.Sub(e.LastUsed))
	if e.Store.inProjects {
		return "built " + age + " ago, edited " + formatAge(now.Sub(newest(e.Refs))) + " ago"
	}
	switch len(e.Refs) {
	case 0:
		if e.Store.datesOnly {
			return "last used " + age + " ago"
		}
		return "no project lists it; last seen " + age + " ago"
	case 1:
		return "1 project, active " + formatAge(now.Sub(newest(e.Refs))) + " ago"
	}
	return fmt.Sprintf("%d projects, active %s ago", len(e.Refs), formatAge(now.Sub(newest(e.Refs))))
}

func newest(ts []time.Time) time.Time { return slices.MaxFunc(ts, time.Time.Compare) }

// describe sums up what a plan drops from one store.
func describe(entries []*Entry, now time.Time) []string {
	named := slices.DeleteFunc(slices.Clone(entries), func(e *Entry) bool { return e.Name == "" })
	slices.SortStableFunc(named, func(a, b *Entry) int { return cmp.Compare(b.Size, a.Size) })
	var lines []string
	for _, e := range named[:min(len(named), 5)] {
		lines = append(lines, fmt.Sprintf("%8s  %s  (%s)", formatSize(e.Size), e.Name, e.why(now)))
	}
	if n := len(named) - 5; n > 0 {
		lines = append(lines, fmt.Sprintf("%8s  and %s more", "", formatCount(n)))
	}
	if n := len(entries) - len(named); n > 0 {
		oldest, newest := time.Duration(0), time.Duration(math.MaxInt64)
		var size int64
		for _, e := range entries {
			if e.Name == "" {
				age := now.Sub(e.LastUsed)
				oldest, newest = max(oldest, age), min(newest, age)
				size += e.Size
			}
		}
		span := formatAge(newest) + " to " + formatAge(oldest)
		if formatAge(newest) == formatAge(oldest) {
			span = formatAge(oldest)
		}
		lines = append(lines, fmt.Sprintf("%8s  %s unnamed files, last used %s ago", formatSize(size), formatCount(n), span))
	}
	return lines
}

func formatCount(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return strings.TrimSpace(s)
}
