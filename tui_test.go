package main

import (
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// pilot runs the app as the terminal would, without one.
type pilot struct {
	t    *testing.T
	a    *app
	msgs chan tea.Msg
	quit bool
}

func fly(t *testing.T, a *app) *pilot {
	p := &pilot{t: t, a: a, msgs: make(chan tea.Msg, 1024)}
	a.side = a.sides[builds] // where Go's cache is
	p.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	p.run(a.scan())
	return p
}

// other is the other tab with limits.
func (a *app) other() *side { return a.sides[1-a.kind] }

func (p *pilot) run(cmd tea.Cmd) {
	if cmd != nil {
		go func() { p.msgs <- cmd() }()
	}
}

func (p *pilot) send(msg tea.Msg) {
	switch msg := msg.(type) {
	case nil:
	case tea.QuitMsg:
		p.quit = true
	case tea.BatchMsg:
		for _, c := range msg {
			p.run(c)
		}
	default:
		_, cmd := p.a.Update(msg)
		p.a.View()
		p.run(cmd)
	}
}

func (p *pilot) until(what string, ok func() bool) {
	p.t.Helper()
	deadline := time.After(20 * time.Second)
	for !ok() {
		select {
		case m := <-p.msgs:
			p.send(m)
		case <-deadline:
			p.t.Fatalf("gave up waiting for %s", what)
		}
	}
}

func (p *pilot) press(keys ...string) {
	for _, k := range keys {
		p.run(p.a.key(k))
	}
	p.run(p.a.move())
}

func (p *pilot) screen() string { return ansi.Strip(p.a.draw().String()) }

// goCache makes a home folder whose only cache is Go's: n files of 1 MB, a day
// apart in age.
func goCache(t *testing.T, n int) (dir string) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "xdg"))
	// Nothing of this computer's own: no Docker, no agents, no temporary folders.
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "XDG_DATA_HOME", "ANDROID_HOME", "ANDROID_SDK_ROOT", "ANDROID_AVD_HOME", "HF_HOME", "HF_HUB_CACHE", "OLLAMA_MODELS"} {
		t.Setenv(k, "")
	}
	was := tempDirs
	tempDirs = []string{filepath.Join(home, "tmp")}
	t.Cleanup(func() { tempDirs = was })
	for _, k := range cacheEnv {
		if !strings.HasPrefix(k, "XDG_") {
			t.Setenv(k, "")
		}
	}
	dir = filepath.Join(home, "gocache")
	t.Setenv("GOCACHE", dir)
	for i := range n {
		name := fmt.Sprintf("%x", sha256.Sum256([]byte{byte(i)}))
		path := filepath.Join(dir, name[:2], name+"-d")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, 1e6), 0o644); err != nil {
			t.Fatal(err)
		}
		used := time.Now().Add(-time.Duration(i) * day)
		if err := os.Chtimes(path, used, used); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTrimFromTheScreen(t *testing.T) {
	dir := goCache(t, 40)
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	p := fly(t, newApp(c))
	p.until("the scan", func() bool { return p.a.phase == ready && p.a.forecast != nil })
	if s := p.screen(); !strings.Contains(s, "No limits yet") || !strings.Contains(s, "suggest limits") {
		t.Fatalf("the first screen doesn't say how to start:\n%s", s)
	}

	p.press("1", "5", "m", "b", "enter")
	want := p.a.total.drop
	if want < 24e6 || want > 28e6 {
		t.Fatalf("a 15 MB limit on 40 MB would delete %s", formatSize(want))
	}
	if _, err := os.Stat(configPath()); err == nil {
		t.Fatal("a limit was saved while only being tried out")
	}
	p.press("t")
	if p.a.ask != "trim" {
		t.Fatal("trimming didn't ask first")
	}
	p.press("enter", "x", "left")
	if p.a.phase != ready || p.a.total.drop != want {
		t.Fatal("something other than y was taken as an answer")
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*", "*")); len(files) != 40 {
		t.Fatalf("%d of 40 files left before saying yes", len(files))
	}

	p.press("y")
	p.until("the trim", func() bool { return p.a.phase == freed && p.a.forecast != nil })
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*"))
	if p.a.freedSoFar != want || len(files) != len(p.a.ranking.order)+1 { // and today's, which can't go
		t.Errorf("freed %d of %d; %d files left, %d known", p.a.freedSoFar, want, len(files), len(p.a.ranking.order))
	}
	for _, f := range files {
		if fi, _ := os.Stat(f); time.Since(fi.ModTime()) > 16*day {
			t.Errorf("kept a file last used %s ago", formatAge(time.Since(fi.ModTime())))
		}
	}
	if saved, _ := loadConfig(); saved.Builds.of("go") != 15e6 {
		t.Errorf("the limit wasn't saved with the trim: %v", saved.Builds)
	}
	if s := p.screen(); !strings.Contains(s, "Freed "+formatSize(want)) {
		t.Errorf("the screen doesn't say what was freed:\n%s", s)
	}
	p.press("q")
	p.until("quitting", func() bool { return p.quit })
}

func TestStopATrim(t *testing.T) {
	dir := goCache(t, 40)
	p := fly(t, newApp(Config{KeepRecent: "24h", Projects: []string{"~"}, Builds: Limits{"go": "1MB"}}))
	p.until("the scan", func() bool { return p.a.phase == ready })
	p.a.key("t")
	cmd := p.a.answer("y")
	p.a.key("esc") // before the first file
	p.run(cmd)
	p.until("the trim", func() bool { return p.a.phase == freed })
	if files, _ := filepath.Glob(filepath.Join(dir, "*", "*")); len(files) < 38 {
		t.Errorf("only %d files left after stopping at once", len(files))
	}
}

func TestLimitsCanBeTakenBack(t *testing.T) {
	goCache(t, 10)
	p := fly(t, newApp(Config{KeepRecent: "24h", Projects: []string{"~"}, Builds: Limits{"go": "5MB"}}))
	p.until("the scan", func() bool { return p.a.phase == ready })
	p.press("x")
	if p.a.cfg.Builds.of("go") != -1 || !p.a.changed() {
		t.Error("x didn't remove the limit")
	}
	p.press("right") // the caches hold 10 MB
	if s := p.screen(); p.a.cfg.Builds.of("go") != 12e6 || p.a.total.drop != 0 || !strings.Contains(s, "not saved") {
		t.Errorf("→ from no limit gave %v:\n%s", p.a.cfg.Builds, s)
	}
	p.press("q")
	if p.a.ask != "quit" {
		t.Error("quitting would lose changes without a word")
	}
	p.press("esc", "u")
	if p.a.cfg.Builds.of("go") != 5e6 || p.a.changed() {
		t.Errorf("undo left %v", p.a.cfg.Builds)
	}
}

// Every view has to fill exactly the window, whatever its size.
func TestEveryViewFitsEveryWindow(t *testing.T) {
	var stores []*Store
	for i, lang := range languages {
		s := store(lang, int64(i)*1e6)
		for j := range 60 {
			e := &Entry{Store: s, Size: int64(1+j*j) * 1e6 * int64(i*i+1), LastUsed: now.Add(-time.Duration(j) * day)}
			if j%3 > 0 {
				e.Name = fmt.Sprintf("example.com/some/long/name/of/a/包/package-%d@v1.2.%d", j, i)
			}
			s.Entries = append(s.Entries, e)
		}
		stores = append(stores, s)
	}
	var things []*Store
	for i, g := range groups {
		s := store(g, 0)
		s.cleanup = true
		for j := range 9 {
			e := &Entry{Store: s, Size: int64(1+j) * 1e8 * int64(i+1), LastUsed: now.Add(-time.Duration(j) * day), Name: fmt.Sprintf("worktree 包-%d", j), Tag: "包", Note: "Claude Code; its commits stay in shop"}
			if g == "agents" {
				e.Project = fmt.Sprintf("shop-%d", j/3)
			}
			switch j % 3 {
			case 1:
				e.Held = "only here: 12 changed files, 3 commits"
			case 2:
				e.Loses = ".env, which git ignores"
			}
			s.Entries = append(s.Entries, e)
		}
		things = append(things, s)
	}
	c := conf(map[string]string{"go": "10GB", "node": "20MB", "swift": "900GB"}, "30GB")
	ranking := rank(stores, c.keepRecent(), now)
	for name, open := range map[string]func(a *app){
		"map":            func(a *app) {},
		"asking":         func(a *app) { a.ask = "trim" },
		"help":           func(a *app) { a.help = true },
		"chart":          func(a *app) { a.weeks, a.turn.to = true, 1 },
		"inside":         func(a *app) { a.enter(a.lanes[0]) },
		"end":            func(a *app) { a.enter(a.lanes[1]); a.key("end") },
		"room":           func(a *app) { a.room, a.freedSoFar = .4, 5e9 },
		"empty":          func(a *app) { a.turnPage(builds) },
		"back":           func(a *app) { a.turnPage(builds); a.key("w"); a.turnPage(downloads) },
		"clean":          func(a *app) { a.turnPage(cleanup); a.key("a") },
		"clean up, none": func(a *app) { a.turnPage(cleanup); a.key("end") },
		"clean up, one by one": func(a *app) {
			a.turnPage(cleanup)
			a.key("enter")
			for range 6 {
				a.key("space")
				a.key("down")
			}
		},
		"clean up, asking": func(a *app) { a.turnPage(cleanup); a.key("enter"); a.key("p"); a.key("a"); a.key("t") },
		"clean up, help":   func(a *app) { a.turnPage(cleanup); a.key("?") },
		"looking": func(a *app) {
			a.phase, a.projects, a.lanes, a.all = scanning, -1, nil, 0
			a.loaded.jump(0)
		},
		"reading": func(a *app) {
			a.on(cleanup, func() { half(a, things) })
			a.turnPage(cleanup)
		},
	} {
		a := newApp(c)
		a.hang(newPicture(stores, ranking, now))
		a.other().phase = ready
		a.on(cleanup, func() {
			a.phase, a.notes = ready, []string{"Docker isn't running, so what it holds isn't counted. Start it and press r."}
			a.hang(newPicture(things, rank(things, 0, now), now))
		})
		a.phase, a.forecast = ready, newForecast(downloads, stores, &History{}, now)
		a.event(a.play()())
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			open(a)
			for _, w := range []int{1, 20, 59, 60, 61, 79, 80, 100, 133, 220} {
				for h := 1; h <= 70; h += 3 {
					a.Update(tea.WindowSizeMsg{Width: w, Height: h})
					for range 3 {
						a.advance(.05)
						lines := strings.Split(ansi.Strip(a.draw().String()), "\n")
						if len(lines) != h {
							t.Fatalf("%dx%d has %d lines", w, h, len(lines))
						}
						for _, l := range lines {
							if width(l) != w {
								t.Fatalf("%dx%d has a line %d wide: %q", w, h, width(l), l)
							}
						}
					}
				}
			}
		})
	}
}

func TestMotionSettles(t *testing.T) {
	s := store("go", 0, &Entry{Size: 5e9, LastUsed: ago(2)}, &Entry{Size: 5e9, LastUsed: ago(9)})
	a := newApp(conf(map[string]string{}, ""))
	a.w, a.h = 100, 30
	for _, s := range a.sides {
		s.phase = ready
	}
	a.hang(newPicture([]*Store{s}, rank([]*Store{s}, day, now), now))
	a.key("left") // to 10 GB, which fits
	a.key("left") // to 8 GB
	frames := 0
	for ; a.advance(1./60) && frames < 600; frames++ {
	}
	if l := a.lanes[0]; frames < 5 || frames > 120 || l.cut.at != .5 || l.limit != 8e9 {
		t.Errorf("settled after %d frames with the cut at %.2f and the limit at %d", frames, l.cut.at, l.limit)
	}
	a.still = true
	a.key("x")
	if a.advance(1. / 60); a.lanes[0].cut.at != 0 {
		t.Error("with motion off, the change should show at once")
	}
}

func TestBarsShareOneScale(t *testing.T) {
	stores := []*Store{store("go", 0, &Entry{Size: 40e9}), store("swift", 0, &Entry{Size: 20e9}), store("python", 0, &Entry{Size: 1.2e9}), store("rust", 0, &Entry{Size: 4e8})}
	a := newApp(conf(map[string]string{"go": "5GB", "swift": "5GB", "python": "1GB", "rust": "4GB"}, ""))
	a.w, a.h, a.phase, a.still = 120, 34, ready, true
	a.hang(newPicture(stores, rank(stores, day, now), now))
	marks := func() map[string]int {
		a.advance(1. / 60)
		at := map[string]int{}
		for _, l := range strings.Split(ansi.Strip(a.draw().String()), "\n") {
			if f := strings.Fields(l); strings.Contains(l, "┃") {
				at[strings.TrimLeft(f[0]+f[1], "▌")] = width(l[:strings.Index(l, "┃")])
			}
		}
		return at
	}
	m := marks()
	if len(m) != 4 {
		t.Fatalf("limits are at %v", m)
	}
	var goes, swift, python, rust int
	for name, x := range m {
		switch {
		case strings.HasPrefix(name, "go"):
			goes = x
		case strings.HasPrefix(name, "swift"):
			swift = x
		case strings.HasPrefix(name, "python"):
			python = x
		case strings.HasPrefix(name, "rust"):
			rust = x
		}
	}
	if goes != swift || rust >= goes || python >= rust {
		t.Errorf("5, 5, 4 and 1 GB are at %d, %d, %d and %d", goes, swift, rust, python)
	}
	lay := a.layout()
	a.mouse(tea.MouseClickMsg{X: goes, Y: lay.rows + 3, Button: tea.MouseLeft}) // on rust, below go's 5 GB
	if n := a.cfg.Downloads.of("rust"); n != 5e9 {
		t.Errorf("a click where go's 5 GB is gave rust %d", n)
	}
	a.mouse(tea.MouseMotionMsg{X: lay.barX + lay.barW, Y: lay.rows + 3, Button: tea.MouseLeft})
	if a.cfg.Downloads.of("rust") != -1 {
		t.Error("dragging a limit off the end should remove it")
	}
}

func TestNudge(t *testing.T) {
	for _, c := range []struct {
		size, limit int64
		up          bool
		want        int64
	}{
		{412e6, -1, true, 500e6}, {412e6, 3e9, true, 4e9}, {412e6, 80e9, true, 100e9}, {412e6, 100e9, true, -1},
		{43.5e9, -1, false, 40e9}, {43.5e9, 40e9, false, 30e9}, {43.5e9, 17e9, false, 15e9}, {43.5e9, 17e9, true, 20e9},
		{43.5e9, 40e9, true, 50e9}, {43.5e9, 100e9, true, -1}, {43.5e9, -1, true, 50e9}, {50e9, -1, true, 60e9}, {0, -1, true, 1e7}, {1e13, -1, true, -1}, {5, 1e7, false, 1e7},
	} {
		if got := nudge(c.size, 83e9, c.limit, c.up); got != c.want {
			t.Errorf("nudge(%d, %d, %v) = %d, want %d", c.size, c.limit, c.up, got, c.want)
		}
	}
	for _, n := range append(slices.Clone(rounds), 1, 1234, 1536e6, 123456789) {
		if back, err := parseSize(exactSize(n)); err != nil || back != n {
			t.Errorf("%d is written %s, which reads as %d (%v)", n, exactSize(n), back, err)
		}
	}
}

func TestTreemap(t *testing.T) {
	sizes := []float64{43.5, 24.2, 7.9, 3.8, 1.7, 1.2, .4, 0}
	boxes := treemap(sizes, box{0, 0, 96, 26})
	for i, b := range boxes {
		if got, want := b.w*b.h, sizes[i]/82.7*96*26; math.Abs(got-want) > .01 {
			t.Errorf("box %d covers %.2f, want %.2f", i, got, want)
		}
		if b.x < -.01 || b.y < -.01 || b.x+b.w > 96.01 || b.y+b.h > 26.01 {
			t.Errorf("box %d is outside: %+v", i, b)
		}
		for j, o := range boxes[:i] {
			if min(b.x+b.w, o.x+o.w)-max(b.x, o.x) > .01 && min(b.y+b.h, o.y+o.h)-max(b.y, o.y) > .01 {
				t.Errorf("boxes %d and %d overlap", i, j)
			}
		}
	}
}

func TestBusyPrograms(t *testing.T) {
	gradle := busyRule{name: "java", contains: "GradleDaemon"}
	for command, want := range map[string]bool{
		"/opt/jdk/bin/java -Xmx1g org.gradle.launcher.daemon.bootstrap.GradleDaemon 8.14":                                          true,
		"/Applications/Android Studio.app/Contents/jbr/Contents/Home/bin/java -Xmx1g org.gradle.launcher.bootstrap.GradleDaemon 8": true,
		"zsh -c pgrep -f java.*GradleDaemon": false,
		"/opt/jdk/bin/java -jar other.jar":   false,
	} {
		if got := gradle.matches(command); got != want {
			t.Errorf("%q: %v, want %v", command, got, want)
		}
	}
	if !(busyRule{name: "cargo"}).matches("/Users/x/.cargo/bin/cargo build") {
		t.Error("a running cargo isn't noticed")
	}
}

func TestHistory(t *testing.T) {
	goCache(t, 0)
	s := store("node", 0)
	s.Name = "npm downloads"
	lost := &Entry{Store: s, Name: "a@1", Size: 300, Born: ago(20)}
	other := &Entry{Store: s, Name: "b@1", Size: 100, Born: ago(20)}
	h := loadHistory()
	h.record(map[*Entry]bool{lost: true, other: true}, ago(10))
	if err := h.save(); err != nil {
		t.Fatal(err)
	}
	h = loadHistory()
	if h.Arrived["node"][ago(20).Format(dayForm)] != 400 {
		t.Errorf("arrivals are %v", h.Arrived)
	}
	s.Entries = []*Entry{lost, {Store: s, Name: "b@1", Size: 99}} // b is another build of it
	h.check([]*Store{s})
	if share, known := h.cameBack(downloads, now); !known || share != .75 {
		t.Errorf("%.2f came back (known: %v), want 0.75", share, known)
	}
	if _, known := h.cameBack(downloads, ago(9)); known {
		t.Error("a day after a trim is too early to tell")
	}
	h.record(nil, now.Add(90*day))
	if len(h.Items) != 0 || len(h.Arrived["node"]) != 0 {
		t.Errorf("still remembers %v and %v after 90 days", h.Items, h.Arrived)
	}
}

func TestForecast(t *testing.T) {
	s := store("node", 0)
	for i := range 56 { // 1 GB a day, each used once
		s.Entries = append(s.Entries, &Entry{Store: s, Name: fmt.Sprint(i), Size: 1e9, LastUsed: ago(float64(i) + .5), Born: ago(float64(i) + .5)})
	}
	f := newForecast(downloads, []*Store{s}, &History{}, now)
	if f.Days < 50 {
		t.Errorf("56 days of downloads count as %.0f", f.Days)
	}
	young := store("node", 0, &Entry{Name: "old", Size: 1e6, LastUsed: ago(900), Born: ago(900)}, &Entry{Name: "new", Size: 9e9, LastUsed: ago(6), Born: ago(6)})
	if d := newForecast(downloads, []*Store{young}, &History{}, now).Days; d != 6 {
		t.Errorf("one old file made %.0f days of history", d)
	}
	free, held := f.run(nil, day, 0), f.run(Limits{"node": "10GB"}, day, .1)
	if got := free.Total[horizon] / 1e9; math.Abs(got-112) > 1.5 {
		t.Errorf("56 GB growing by 1 GB a day is %.1f GB after 56 days, want 112", got)
	}
	if got := held.Total[horizon]; got > 10.01e9 || got < 8e9 {
		t.Errorf("a 10 GB limit ends at %.1f GB", got/1e9)
	}
	if held.Download == 0 || held.Rebuild != 0 {
		t.Errorf("npm packages needed again: %.0f downloaded, %.0f built", held.Download, held.Rebuild)
	}
	// Once trimmed, the same growth has to be read from the history.
	h := &History{Arrived: map[string]map[string]int64{}}
	gone := map[*Entry]bool{}
	for _, e := range s.Entries[10:] {
		gone[e] = true
	}
	h.record(gone, now)
	s.Entries = s.Entries[:10]
	after := newForecast(downloads, []*Store{s}, h, now).run(nil, day, 0)
	if got := after.Total[horizon] / 1e9; math.Abs(got-65) > 2 {
		t.Errorf("after a trim to 10 GB, 56 more days bring it to %.1f GB, want about 65", got)
	}
}
