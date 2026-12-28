package main

import (
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// After clearing something, people go on: they pick more and clear again.
func TestClearingAgainAndAgain(t *testing.T) {
	w := home1(t)
	for _, name := range []string{"a", "b", "c"} {
		install(t, w+"/"+name, "package-lock.json", 40)
	}
	p := fly(t, newApp(defaultConfig()))
	p.press("tab")
	p.until("the clean up tab", func() bool { return p.a.kind == cleanup && !p.a.reading() })
	for i := range 3 {
		p.press("enter", "space", "space", "space", "t", "y")
		p.until("clearing", func() bool { return p.a.phase == freed })
		// Frames go on for a while, as on a real screen.
		for range 20 {
			p.send(tickMsg(time.Now()))
		}
		if left := len(glob(w, "*", "node_modules")); left != 2-i {
			t.Fatalf("after clearing %d times, %d are left\n%s", i+1, left, p.screen())
		}
		p.press("up", "space", "x", "a", "x", "?", "esc", "tab", "shift+tab")
	}
	p.until("quiet", func() bool { return p.a.leaving == nil })
}

// The same on a tab with limits, before its new forecast is there.
func TestLimitsRightAfterATrim(t *testing.T) {
	goCache(t, 12)
	p := fly(t, newApp(defaultConfig()))
	p.until("the scan", func() bool { return !p.a.reading() })
	p.press("6", "m", "b", "enter", "t", "y")
	p.until("the trim", func() bool { return p.a.phase == freed })
	for range 5 {
		p.send(tickMsg(time.Now()))
		p.press("left", "right", "up", "down", "w", "a")
	}
	p.until("a forecast", func() bool { return p.a.forecast != nil && p.a.without.Total[0] > 0 })
}

// Whatever is pressed and clicked, in whatever order, nothing may crash.
func TestAnyKeys(t *testing.T) {
	// Not b, which would set up a schedule on this computer, and not ctrl+z.
	keys := []string{"tab", "tab", "shift+tab", "up", "down", "left", "right", "enter", "enter", "esc", "space", "space", "p", "a", "x", "u", "t", "t", "y", "y", "n", "s", "w", "?",
		"[", "]", "0", "1", "5", ".", "g", "m", "home", "end", "pgup", "pgdown", "backspace", "delete", "q", "é", "f5"}
	first, _ := strconv.Atoi(os.Getenv("SEED")) // for other runs than the usual two
	for seed := first; seed < first+2; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			w := home1(t)
			for i := range 8 {
				install(t, w+"/shop"+strconv.Itoa(i), []string{"package-lock.json", ""}[i%2], 40)
				build(t, w+"/shop"+strconv.Itoa(i), "package.json", ".next", "x", 40)
				build(t, w+"/rust"+strconv.Itoa(i), "Cargo.toml", "target", "CACHEDIR.TAG", float64(9*i))
			}
			write(t, filepath.Join(os.Getenv("HOME"), ".npm/_npx/x/package.json"), "{}")
			r := rand.New(rand.NewSource(int64(seed)))
			p := fly(t, newApp(defaultConfig()))
			trail, freed := []string{}, int64(0)
			defer func() {
				if e := recover(); e != nil {
					t.Fatalf("%v\nafter %q", e, trail[max(len(trail)-25, 0):])
				}
			}()
			p.until("the scan", func() bool { return !p.a.reading() })
			for step := range 250 {
				if p.quit { // and open it again
					freed += p.a.freedSoFar
					p = fly(t, newApp(defaultConfig()))
					p.until("the scan", func() bool { return !p.a.reading() })
				}
				if step == 150 {
					p.press("esc", "esc", "esc", "r")
				}
				for { // news from the background
					select {
					case m := <-p.msgs:
						p.send(m)
						continue
					default:
					}
					break
				}
				switch n := r.Intn(21); {
				case n == 20: // clear or trim something, and go on at once
					how := [][]string{{"home", "a", "t", "y"}, {"home", "enter", "home", "x", "space", "t", "y"}}[r.Intn(2)]
					how = append([]string{"esc", "esc", "esc"}, how...)
					if by := (int(cleanup-p.a.kind) + 3) % 3; r.Intn(2) == 0 {
						how = slices.Insert(how, 3, []string{"tab", "tab"}[:by]...)
					}
					for _, k := range how {
						trail = append(trail, k)
						p.press(k)
					}
					p.until("clearing", func() bool { return p.a.phase != trimming || p.quit })
				case n < 15:
					k := keys[r.Intn(len(keys))]
					trail = append(trail, k)
					p.press(k)
				case n < 16:
					p.send(tea.WindowSizeMsg{Width: 20 + r.Intn(180), Height: 5 + r.Intn(50)})
				case n < 19:
					m := tea.Mouse{X: r.Intn(p.a.w + 1), Y: r.Intn(p.a.h + 1), Button: tea.MouseLeft}
					if r.Intn(3) == 0 {
						m.Button = tea.MouseWheelDown
						p.send(tea.MouseWheelMsg(m))
						break
					}
					p.send(tea.MouseClickMsg(m))
					m.X += r.Intn(20)
					p.send(tea.MouseMotionMsg(m))
					p.send(tea.MouseReleaseMsg(m))
				default:
					time.Sleep(time.Duration(r.Intn(20)) * time.Millisecond)
				}
			}
			if freed+p.a.freedSoFar == 0 {
				t.Error("it never cleared anything, so it tested little")
			}
			for i := range 8 { // only what's listed may go
				if !exists(w, "shop"+strconv.Itoa(i), "index.js") || !exists(w, "shop"+strconv.Itoa(i), "package.json") || !exists(w, "rust"+strconv.Itoa(i), "Cargo.toml") {
					t.Error("something of the project itself is gone")
				}
			}
		})
	}
}
