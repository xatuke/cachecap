package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// History remembers what was trimmed, for eight weeks. It answers two things
// the caches can't once something is gone: how fast they fill up, and how much
// of what was deleted turned out to be needed.
type History struct {
	// Arrived is language (or "go builds") -> day -> bytes first cached that day and since deleted.
	Arrived map[string]map[string]int64 `json:"arrived"`
	// Items are the deleted things that have a name.
	Items []Trimmed `json:"items"`
}

type Trimmed struct {
	Store string    `json:"store"`
	Name  string    `json:"name"`
	Size  int64     `json:"size"`
	When  time.Time `json:"when"`
	Built bool      `json:"built,omitempty"`
	Back  bool      `json:"back,omitempty"`
}

const (
	day     = 24 * time.Hour
	horizon = 56 // days looked back, and ahead
	dayForm = "2006-01-02"
)

func historyPath() string { return filepath.Join(stateDir(), "history.json") }

// loadHistory returns an empty history when there is none that can be read:
// it only improves an estimate, so it's never worth stopping for.
func loadHistory() *History {
	h := &History{}
	if data, err := os.ReadFile(historyPath()); err == nil {
		_ = json.Unmarshal(data, h)
	}
	if h.Arrived == nil {
		h.Arrived = map[string]map[string]int64{}
	}
	return h
}

func (h *History) save() error {
	data, err := json.Marshal(h)
	return errors.Join(err, writeFileAtomic(historyPath(), data, 0o644))
}

// record adds what a trim deleted, and forgets what is too old to matter.
func (h *History) record(gone map[*Entry]bool, now time.Time) {
	for e := range gone {
		if e.Name != "" {
			h.Items = append(h.Items, Trimmed{Store: e.Store.Name, Name: e.Name, Size: e.Size, When: now, Built: e.Store.built})
		}
		if e.Born.IsZero() || e.Store.Name == goBuildCache {
			continue // Go's builds are forecast from recent days, not from history
		}
		of := limitName(e.Store.Lang, e.Store.kind())
		days := h.Arrived[of]
		if days == nil {
			days = map[string]int64{}
			h.Arrived[of] = days
		}
		days[e.Born.Format(dayForm)] += e.Size
	}
	oldest := now.Add(-horizon * day)
	items := h.Items[:0]
	for _, it := range h.Items {
		if it.When.After(oldest) {
			items = append(items, it)
		}
	}
	h.Items = items
	for _, days := range h.Arrived {
		for d := range days {
			if d < oldest.Format(dayForm) {
				delete(days, d)
			}
		}
	}
}

// check marks deleted things that are in the cache again. A download has to be
// the same size too, as names can repeat; a rebuilt project rarely is.
func (h *History) check(stores []*Store) {
	type thing struct {
		store, name string
		size        int64
	}
	here := map[thing]bool{}
	built := map[string]bool{}
	for _, s := range stores {
		built[s.Name] = s.built
		for _, e := range s.Entries {
			if t := (thing{s.Name, e.Name, e.Size}); e.Name != "" {
				if s.built {
					t.size = 0
				}
				here[t] = true
			}
		}
	}
	for i, it := range h.Items {
		t := thing{it.Store, it.Name, it.Size}
		if built[it.Store] {
			t.size = 0
		}
		if here[t] {
			h.Items[i].Back = true
		}
	}
}

// cameBack is the share of deleted bytes that was needed again. It says so only
// after a week, since most things that come back take a few days to.
func (h *History) cameBack(k kind, now time.Time) (share float64, known bool) {
	var back, all int64
	for _, it := range h.Items {
		if it.Built != (k == builds) || now.Sub(it.When) < 7*day {
			continue
		}
		all += it.Size
		if it.Back {
			back += it.Size
		}
	}
	if all == 0 {
		return 0, false
	}
	return float64(back) / float64(all), true
}

// findBirths fills in when each entry was first cached.
func findBirths(entries []*Entry) {
	const some = 512
	var parts [][]*Entry
	for len(entries) > 0 {
		n := min(some, len(entries))
		parts, entries = append(parts, entries[:n]), entries[n:]
	}
	each(parts, func(part []*Entry) {
		for _, e := range part {
			for _, p := range e.Paths {
				var fi fs.FileInfo
				fi, err := os.Lstat(p)
				if err != nil {
					continue
				}
				if b := birth(fi); e.Born.IsZero() || b.Before(e.Born) {
					e.Born = b
				}
			}
		}
	})
}
