package main

import (
	"cmp"
	"errors"
	"fmt"
	"image/color"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

type phase int

const (
	scanning phase = iota
	ready
	trimming
	freed
)

// app is the whole interactive program. Update changes where things should be;
// advance moves them there; draw only reads.
type app struct {
	*side          // the tab being shown
	sides [3]*side // downloads, builds and clean up

	w, h  int
	theme theme
	mono  bool // the terminal shows no colour
	still bool // the user prefers no motion
	frame time.Duration

	cfg, saved Config
	background bool // trims by itself
	history    *History

	events   chan tea.Msg
	dated    chan struct{} // closed once a scan has read when everything was first cached
	projects int
	scanned  time.Time

	inside *lane // the language being looked into
	cursor int   // which of its items
	top    int   // the first item shown
	typing string
	ask    string   // "trim" or "quit"
	busy   []*Store // caches a trim would skip now
	why    []string // and what is using each
	help   bool
	note   string
	bad    bool // the note is a problem
	leave  bool // quit once the trim has stopped

	weeks          bool    // the chart instead of the map
	turn, open     spring  // map to chart; map to one language
	page           float64 // the share of the map that still shows the last tab
	slide          float64 // the part of that change that's still to come
	leaving        *side   // the last tab, until it's covered
	way            float64 // 1 when the new tab comes from the right, -1 from the left
	opened         *lane
	burning        map[string]*atomic.Int64
	stop           *atomic.Bool
	result         *Result
	next           *picture // what's left after the trim
	sparks         []spark
	freedSoFar     int64
	clock          float64
	ticking        bool
	idling         bool             // nothing moves but the signs that work goes on
	last           map[string]int64 // files read by the last scan
	where          string           // the folder being read
	looked         int
	lastTick       time.Time
	dragging       bool
	confirmAfter   bool // a fresh scan was needed before asking to trim
	lastClickedBox *lane
}

// side is one tab. Downloads and builds have their own limits, map and trims;
// what's to clean up is picked by hand instead.
type side struct {
	kind    kind
	scans   []*Store        // what this scan reads
	read    map[string]bool // the ones that are done
	loaded  spring          // how much of it is read; the map fills up to there
	picked  map[*Entry]bool
	notes   []string // what couldn't be counted
	phase   phase
	expect  int // how many languages have a cache, so the table can keep its place
	stores  []*Store
	ranking Ranking
	owner   []*item // for each entry of the ranking, the item it's in
	plan    Plan
	lanes   []*lane // languages, largest first
	total   *lane
	sel     int // which lane; len(lanes) is the total

	forecast      *Forecast // nil until it's known; clean up never has one
	forecasting   bool      // a new one is on its way after a trim
	without, with Future
	again         float64
	againKnown    bool
	runs          int // counts forecast runs, to ignore late ones
	chart         [2][horizon + 1]spring
	size, after   spring // in the header, as a share of all
	all           int64
	room          float64 // share of the map still filled after a trim
	barTop        float64 // the size at the right end of every bar
	span          spring  // that, as a multiple of all the caches
}

// lane is one language, or the total: a row in the table and a box on the map.
type lane struct {
	name              string
	size, limit, drop int64
	over              int64
	picked            int          // how many of its items
	curve             [256]float64 // warmth by bytes, most useful first; -1 can't be deleted
	stores            []*Store
	items             []*item

	x, y, w, h spring // its box, as a share of the map
	cut        spring // the share that goes
	burnt      spring // the share deleted so far
	mark, fill spring // on the bar: where the limit is, and where the cache ends
	lit        spring // how much it stands out
	glow       float64
}

// picture is what a scan found, sorted for showing. With many thousands of
// files that takes a while, so it's made away from the screen.
type picture struct {
	stores  []*Store
	ranking Ranking
	owner   []*item
	lanes   []*lane
	total   *lane
	at      time.Time
}

// item is a line in the list: one entry, or a day's worth of unnamed ones.
type item struct {
	name, why  string
	tag        string // a short name, for its tile
	size, gone int64
	entry      *Entry // for something to clean up
	warm       float64
	cut        spring
	box        box
}

type spark struct{ x, y, vx, vy, age, life float64 }

type (
	tickMsg     time.Time
	projectsMsg int
	findMsg     []*Store
	storeMsg    struct {
		kind kind
		name string
		lane *lane
	}
	scannedMsg struct {
		pictures [2]*picture
		history  *History
	}
	cleanupMsg struct {
		picture *picture
		notes   []string
	}
	forecastMsg struct {
		of   [2]*Forecast
		more bool // the scan goes on
	}
	futureMsg struct {
		kind          kind
		run           int
		without, with Future
	}
	trimmedMsg struct {
		result  Result
		picture *picture
	}
	busyMsg struct {
		stores []*Store
		why    []string
	}
	scheduledMsg struct {
		on  bool
		err error
	}
	stillMsg struct{}
)

func newApp(c Config) *app {
	a := &app{cfg: c, theme: newTheme(0xe6e3dc, 0x16161a, false), events: make(chan tea.Msg, 64), frame: time.Second / 60}
	for k := range a.sides {
		a.sides[k] = &side{kind: kind(k), again: .05, room: 1, total: &lane{name: "total"}}
		a.sides[k].loaded.jump(1)
	}
	a.side = a.sides[downloads]
	if a.cfg.Downloads == nil {
		a.cfg.Downloads = Limits{}
	}
	if a.cfg.Builds == nil {
		a.cfg.Builds = Limits{}
	}
	a.saved = a.cfg.clone()
	a.background = scheduled()
	a.still = os.Getenv("NO_MOTION") != "" || os.Getenv("REDUCE_MOTION") != ""
	if os.Getenv("SSH_CONNECTION") != "" {
		a.frame = time.Second / 30
	}
	return a
}

func runTUI(c Config) error {
	a := newApp(c)
	if _, err := tea.NewProgram(a).Run(); err != nil && !errors.Is(err, tea.ErrInterrupted) {
		return err
	}
	if s := a.goodbye(); s != "" {
		fmt.Println(s)
	}
	return nil
}

// goodbye is what stays in the terminal after quitting.
func (a *app) goodbye() string {
	var parts []string
	if a.freedSoFar > 0 {
		parts = append(parts, "Freed "+formatSize(a.freedSoFar)+".")
	}
	if a.background {
		parts = append(parts, "cachecap trims every 6 hours. Log: "+logPath())
	} else if a.saved.any() {
		parts = append(parts, "Limits are saved. Trim with: cachecap trim   Or let it run by itself: cachecap schedule on")
	}
	return strings.Join(parts, " ")
}

func (a *app) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor, tea.RequestForegroundColor, a.scan()}
	if runtime.GOOS == "darwin" && !a.still {
		cmds = append(cmds, func() tea.Msg {
			out, _ := exec.Command("defaults", "read", "com.apple.universalaccess", "reduceMotion").Output()
			if strings.TrimSpace(string(out)) == "1" {
				return stillMsg{}
			}
			return nil
		})
	}
	return tea.Batch(cmds...)
}

func (a *app) listen() tea.Cmd { return func() tea.Msg { return <-a.events } }

// scan reads everything again, sending each cache as it's finished.
func (a *app) scan() tea.Cmd {
	a.projects, a.inside, a.opened, a.result = -1, nil, nil, nil
	a.open.jump(0)
	for _, s := range a.sides {
		s.phase, s.stores, s.lanes, s.room, s.forecast, s.forecasting, s.all = scanning, nil, nil, 1, nil, false, 0
		s.scans, s.read, s.picked, s.notes = nil, map[string]bool{}, nil, nil
		s.loaded.jump(0)
		s.size.jump(0)
		s.after.jump(0)
	}
	c, out, dated := a.cfg, a.events, make(chan struct{})
	a.dated, a.last, a.where = dated, lastRead(), ""
	filesRead.Store(0)
	go func() {
		now := time.Now()
		usage := scanProjects(c.Projects, false)
		out <- projectsMsg(len(usage.Projects))
		stores := findStores(nil)
		rest := cleanupStores(c)
		for _, s := range append(slices.Clone(stores), rest...) {
			s.work = &work{}
		}
		out <- findMsg(append(slices.Clone(stores), rest...))
		var mu sync.Mutex
		read := map[string][]*Store{} // by the limit that counts it
		found := func(s *Store) {
			for _, e := range s.Entries {
				e.worth = e.score(now)
			}
			mu.Lock()
			defer mu.Unlock()
			of := limitName(s.Lang, s.kind())
			read[of] = append(read[of], s)
			out <- storeMsg{s.kind(), s.Name, newLane(s.Lang, read[of], now, nil)}
		}
		measure(stores, usage, found)
		h := loadHistory()
		h.check(stores)
		if len(h.Items) > 0 {
			_ = h.save() // it only improves an estimate
		}
		var pictures [2]*picture
		for k := range pictures {
			mine := ofKind(stores, kind(k))
			pictures[k] = newPicture(mine, rank(mine, c.keepRecent(), now), now)
		}
		out <- scannedMsg{pictures, h}
		var entries []*Entry
		for _, s := range stores {
			entries = append(entries, s.Entries...)
		}
		findBirths(entries)
		close(dated)
		out <- forecastMsg{[2]*Forecast{newForecast(downloads, stores, h, now), newForecast(builds, stores, h, now)}, true}

		// The rest takes longer, and nobody should have to wait for it.
		measure(rest, usage, found)
		rememberRead(rest)
		apart(rest)
		done := cleanupMsg{picture: newPicture(rest, rank(rest, 0, now), now)}
		for _, s := range rest {
			if s.Note != "" {
				done.notes = append(done.notes, s.Note)
			}
		}
		out <- done
	}()
	return tea.Batch(a.listen(), a.move())
}

// move keeps frames coming until everything has settled.
func (a *app) move() tea.Cmd {
	a.idling = false
	if a.ticking {
		return nil
	}
	a.ticking, a.lastTick = true, time.Now()
	return a.tick()
}

func (a *app) tick() tea.Cmd {
	frame := a.frame
	if a.idling {
		frame *= 2 // enough for a light that runs along, at half the work
	}
	return tea.Tick(frame, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (a *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		dt := min(time.Since(a.lastTick).Seconds(), .05)
		a.lastTick = time.Now()
		moving := a.advance(dt)
		var cmd tea.Cmd
		if a.phase == freed && !a.forecasting && a.forecast == nil {
			if a.leave {
				return a, tea.Quit
			}
			a.forecasting = true
			if k, stores, h, now := a.kind, a.stores, a.history, a.scanned; k != cleanup {
				cmd = func() tea.Msg {
					var msg forecastMsg
					msg.of[k] = newForecast(k, stores, h, now)
					return msg
				}
			}
		}
		if moving {
			return a, tea.Batch(cmd, a.tick())
		}
		a.ticking = false
		return a, cmd
	case tea.WindowSizeMsg:
		a.w, a.h = msg.Width, msg.Height
		a.arrange(false)
		return a, nil
	case tea.BackgroundColorMsg:
		a.theme = newTheme(a.theme.fg, inkOf(msg.Color), a.theme.coarse)
		if light(a.theme.bg) > .5 == (light(a.theme.fg) > .5) { // no foreground yet
			a.theme = newTheme(mix(a.theme.bg, 0x808080, 2), a.theme.bg, a.theme.coarse)
		}
	case tea.ForegroundColorMsg:
		a.theme = newTheme(inkOf(msg.Color), a.theme.bg, a.theme.coarse)
	case tea.ColorProfileMsg:
		a.mono = msg.Profile <= colorprofile.ASCII
		a.theme = newTheme(a.theme.fg, a.theme.bg, msg.Profile < colorprofile.TrueColor)
	case stillMsg:
		a.still = true
	case tea.KeyPressMsg:
		return a, tea.Batch(a.key(msg.String()), a.move())
	case tea.PasteMsg:
		return a, nil
	case tea.MouseMsg:
		return a, a.mouse(msg)
	case tea.InterruptMsg:
		return a, a.key("ctrl+c")
	default:
		return a, a.event(msg)
	}
	return a, nil
}

func inkOf(c color.Color) ink {
	r, g, b, _ := c.RGBA()
	return ink(r>>8)<<16 | ink(g>>8)<<8 | ink(b>>8)
}

// event handles news from the work going on behind the screen.
func (a *app) event(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case projectsMsg:
		a.projects = int(msg)
	case findMsg:
		langs := map[string]bool{}
		for _, s := range a.sides {
			s.expect = 0
		}
		for _, s := range msg {
			in := a.sides[s.kind()]
			in.scans = append(in.scans, s)
			if of := limitName(s.Lang, s.kind()); !langs[of] {
				langs[of] = true
				in.expect++
			}
		}
	case storeMsg:
		a.on(msg.kind, func() {
			a.read[msg.name] = true
			lanes := slices.DeleteFunc(slices.Clone(a.lanes), func(l *lane) bool { return l.name == msg.lane.name })
			a.show(append(lanes, msg.lane), a.total)
		})
	case scannedMsg:
		a.history = msg.history
		var errs []error
		for k, p := range msg.pictures {
			a.on(kind(k), func() {
				a.phase, a.expect, a.loaded.to = ready, 0, 1
				if share, known := a.history.cameBack(a.kind, p.at); known {
					a.again, a.againKnown = share, true
				}
				a.hang(p)
				errs = append(errs, storeErrors(a.stores))
			})
		}
		if err := errors.Join(errs...); err != nil {
			a.say(strings.ReplaceAll(err.Error(), "\n", "; "), true)
		}
		if a.confirmAfter {
			a.confirmAfter = false
			return tea.Batch(a.key("t"), a.listen(), a.move())
		}
	case cleanupMsg: // the last thing a scan sends
		a.on(cleanup, func() {
			a.phase, a.expect, a.loaded.to, a.notes = ready, 0, 1, msg.notes
			a.hang(msg.picture)
			if err := storeErrors(a.stores); err != nil {
				a.notes = append(a.notes, err.Error())
			}
		})
		return a.move()
	case forecastMsg:
		cmds := []tea.Cmd{a.move()}
		if msg.more {
			cmds = append(cmds, a.listen())
		}
		for k, f := range msg.of {
			if f != nil {
				a.on(kind(k), func() {
					a.forecast, a.forecasting = f, false
					cmds = append(cmds, a.play())
				})
			}
		}
		return tea.Batch(cmds...)
	case futureMsg:
		a.on(msg.kind, func() {
			if msg.run != a.runs {
				return
			}
			first := a.without.Total[0] == 0
			a.without, a.with = msg.without, msg.with
			for t := range horizon + 1 {
				a.chart[0][t].to, a.chart[1][t].to = msg.without.Total[t]/float64(max(a.all, 1)), msg.with.Total[t]/float64(max(a.all, 1))
				if first {
					a.chart[0][t].at, a.chart[1][t].at = a.chart[0][t].to, a.chart[1][t].to
				}
			}
		})
		return a.move()
	case busyMsg:
		a.busy, a.why = msg.stores, msg.why
		if a.ask == "trim" && a.canGo() == 0 {
			a.ask = ""
			a.say("Can't delete anything right now. "+strings.Join(a.why, " "), false)
		}
		return nil
	case scheduledMsg:
		a.background = msg.on
		switch {
		case msg.err != nil:
			a.say(msg.err.Error(), true)
		case msg.on:
			a.say("On. Your caches are trimmed to these limits every 6 hours, even when this is closed.", false)
		default:
			a.say("Off. Nothing is deleted unless you trim.", false)
		}
		return nil
	case trimmedMsg:
		a.result, a.next = &msg.result, msg.picture
		return a.move()
	default:
		return nil
	}
	return tea.Batch(a.listen(), a.move())
}

// on does something to one of the tabs, whichever is shown.
func (a *app) on(k kind, do func()) {
	shown := a.side
	a.side = a.sides[k]
	do()
	a.side = shown
}

// reading reports whether a scan is still going on.
func (a *app) reading() bool {
	return slices.ContainsFunc(a.sides[:], func(s *side) bool { return s.phase == scanning })
}

// tabAt is the tab some steps to the right, starting over after the last.
func (a *app) tabAt(by int) kind { return kind((int(a.kind) + by + len(a.sides)) % len(a.sides)) }

// turnPage shows another tab: it comes in from its own side, and the
// numbers and lines go on from where they were.
func (a *app) turnPage(to kind) {
	from := a.side
	if a.side = a.sides[to]; a.side == from {
		return
	}
	a.way = 1
	if to < from.kind {
		a.way = -1
	}
	if to == cleanup { // it has no chart
		a.weeks, a.turn.to = false, 0
	}
	a.inside, a.opened, a.lastClickedBox, a.note, a.typing = nil, nil, nil, "", ""
	a.open.jump(0)
	a.arrange(false)
	a.leaving = from
	a.page, a.slide = 1, 1
	for i, l := range a.lanes { // no fading while it slides
		l.lit.jump(1)
		if a.phase != scanning && a.sel < len(a.lanes) && a.sel != i {
			l.lit.jump(0)
		}
	}
	if a.all == 0 || from.all == 0 || a.phase == scanning {
		return
	}
	was := float64(from.all) / float64(a.all)
	a.size.at, a.after.at = from.size.at*was, from.after.at*was
	for i := range a.chart {
		for t := range a.chart[i] {
			a.chart[i][t].at = from.chart[i][t].at * was
		}
	}
	for _, l := range append(slices.Clone(a.lanes), a.total) {
		l.fill.at, l.mark.at = 0, 0
	}
}

func (a *app) say(s string, bad bool) { a.note, a.bad = s, bad }

// warmth is how warm an entry looks. Within two weeks a single use fades
// quickly, which is where most differences are; more projects make it warmer.
func warmth(score float64) float64 {
	if score <= 0 {
		return 0
	}
	if score <= 1 {
		return .62 * math.Exp(30*math.Log2(score)/10)
	}
	return .62 + .38*min(1.25*(1-1/score), 1)
}

func newPicture(stores []*Store, r Ranking, now time.Time) *picture {
	p := &picture{stores: stores, ranking: r, owner: make([]*item, len(r.order)), at: now}
	byLang := map[string][]*Store{}
	for _, s := range stores {
		byLang[s.Lang] = append(byLang[s.Lang], s)
	}
	for _, name := range append(slices.Clone(languages), groups...) {
		if len(byLang[name]) > 0 {
			p.lanes = append(p.lanes, newLane(name, byLang[name], now, p.owner))
		}
	}
	p.total = newLane("total", stores, now, nil)
	return p
}

// newLane works out a lane's curve from most to least useful. With owner it
// also lists the items, and notes there which one each entry belongs to.
func newLane(name string, stores []*Store, now time.Time, owner []*item) *lane {
	l := &lane{name: name}
	var entries []*Entry
	var other int64
	for _, s := range stores {
		if s.Size() > 0 {
			l.stores = append(l.stores, s)
		}
		entries = append(entries, s.Entries...)
		other += s.Other
		l.size += s.Size()
	}
	slices.SortStableFunc(l.stores, func(x, y *Store) int { return cmp.Compare(y.Size(), x.Size()) })
	slices.SortFunc(entries, func(x, y *Entry) int {
		if (x.place == 0) != (y.place == 0) { // what can't go now comes first
			return cmp.Compare(x.place, y.place)
		}
		return cmp.Or(cmp.Compare(y.place, x.place), cmp.Compare(y.worth, x.worth))
	})
	size := float64(max(l.size, 1))
	seen, next := float64(other), 0
	paint := func(upTo, v float64) {
		for ; next < len(l.curve) && (float64(next)+.5)/float64(len(l.curve))*size <= upTo; next++ {
			l.curve[next] = v
		}
	}
	paint(seen, -1)
	for _, e := range entries {
		seen += float64(e.Size)
		if e.Held != "" {
			paint(seen, -1)
		} else {
			paint(seen, warmth(e.worth))
		}
	}
	paint(math.Inf(1), 0)
	if owner == nil {
		return l
	}
	if len(stores) > 0 && stores[0].cleanup {
		sortThings(entries)
	}
	type pile struct {
		store *Store
		days  int
	}
	piles := map[pile]*item{}
	for _, e := range entries {
		age := now.Sub(e.LastUsed)
		p := pile{e.Store, int(age / day)}
		it := piles[p]
		if e.Name != "" || it == nil {
			it = &item{name: e.Name, tag: shortName(e.Name), warm: warmth(e.worth)}
			if e.Name == "" {
				piles[p] = it
				it.name, it.why = e.Store.Name+" files", "used in the last day"
				it.tag = "today"
				if p.days > 0 {
					it.why = "last used " + formatAge(age) + " ago"
					it.tag = formatAge(time.Duration(p.days)*day) + " ago"
				}
			} else {
				it.why = e.why(now)
			}
			if e.Store.cleanup {
				it.name, it.tag, it.entry = e.title(), e.Tag, e
			}
			l.items = append(l.items, it)
		}
		it.size += e.Size
		if e.place > 0 {
			owner[e.place-1] = it
		}
	}
	return l
}

// hang puts a finished picture on the screen.
func (a *app) hang(p *picture) {
	a.stores, a.ranking, a.owner, a.scanned = p.stores, p.ranking, p.owner, p.at
	a.show(p.lanes, p.total)
}

// show replaces the lanes, and lets each go on from where it was.
func (a *app) show(lanes []*lane, total *lane) {
	old := map[string]*lane{"total": a.total}
	row := map[string]int{}
	for i, l := range a.lanes {
		old[l.name] = l
		if a.phase == freed { // rows stay where the user left them
			row[l.name] = i
		}
	}
	a.all = 0
	a.lanes = slices.DeleteFunc(lanes, func(l *lane) bool { return l.size == 0 && a.limits().of(l.name) < 0 })
	slices.SortStableFunc(a.lanes, func(x, y *lane) int {
		return cmp.Or(cmp.Compare(row[x.name], row[y.name]), cmp.Compare(y.size, x.size))
	})
	a.total = total
	for _, l := range append(slices.Clone(a.lanes), total) {
		if from := old[l.name]; from != nil {
			l.x, l.y, l.w, l.h, l.cut, l.mark, l.fill, l.lit = from.x, from.y, from.w, from.h, from.cut, from.mark, from.fill, from.lit
		} else {
			l.lit.jump(1)
		}
		if l != total {
			a.all += l.size
		}
	}
	total.size = a.all // while scanning, what has been read so far
	a.sel = min(a.sel, len(a.lanes))
	a.arrange(true)
	for _, l := range a.lanes {
		if old[l.name] == nil { // new on the map: falls into place
			l.x.jump(l.x.to)
			l.w.jump(l.w.to)
			l.h.jump(l.h.to)
			l.y.at = l.y.to - 1.1
		}
	}
	a.replan()
}

// replan works out what the current limits delete, and sets everything on its
// way to show it.
func (a *app) replan() {
	if a.kind == cleanup {
		a.plan = a.ranking.pick(a.picked)
	} else {
		a.plan = a.ranking.plan(a.limits())
	}
	for _, l := range a.lanes {
		l.drop, l.over, l.limit, l.picked = 0, a.plan.Over[l.name], a.limits().of(l.name), 0
		for _, it := range l.items {
			it.gone = 0
		}
	}
	a.total.drop, a.total.over, a.total.limit = 0, a.plan.Over["total"], a.limits().of("total")
	drop := map[string]int64{}
	for i, gone := range a.plan.dropped {
		if gone {
			e := a.ranking.order[i]
			drop[e.Store.Lang] += e.Size
			a.total.drop += e.Size
			a.owner[i].gone += e.Size
		}
	}
	for _, l := range append(slices.Clone(a.lanes), a.total) {
		if l != a.total {
			l.drop = drop[l.name]
		}
		size := float64(max(l.size, 1))
		if to := float64(l.drop) / size; to != l.cut.to {
			l.cut.to, l.glow = to, 1
		}
		for _, it := range l.items {
			it.cut.to = float64(it.gone) / float64(max(it.size, 1))
			if a.inside != l {
				it.cut.jump(it.cut.to)
			}
			if it.gone > 0 {
				l.picked++
			}
		}
	}
	a.scale()
	all := float64(max(a.all, 1))
	a.size.to, a.after.to = 1, 1-float64(a.total.drop)/all
}

// scale puts every bar on the same scale, so that a size is in the same place
// on each. It goes by the square root: next to 80 GB, 400 MB would otherwise
// be too short to see.
func (a *app) scale() {
	all := float64(max(a.all, 1))
	if !a.dragging { // it can't move under the pointer
		a.barTop = all
		for _, l := range append(slices.Clone(a.lanes), a.total) {
			a.barTop = min(max(a.barTop, float64(l.limit)), 2*all)
		}
	}
	if a.span.to = a.barTop / all; a.span.at == 0 {
		a.span.jump(a.span.to)
	}
	for _, l := range append(slices.Clone(a.lanes), a.total) {
		l.fill.to = math.Sqrt(float64(l.size) / a.barTop)
		l.mark.to = l.fill.to // where it sets off from when there's a limit
		if l.limit >= 0 {
			l.mark.to = min(math.Sqrt(float64(l.limit)/a.barTop), 1)
		}
	}
}

// arrange gives every language its box. Boxes keep their places while limits
// change, so there's always the same map to look at.
func (a *app) arrange(animate bool) {
	f := a.layout().field
	if f.w == 0 || f.h == 0 {
		return
	}
	w, h := float64(f.w)*a.room, float64(f.h*2)
	lanes := slices.Clone(a.lanes)
	slices.SortStableFunc(lanes, func(x, y *lane) int { return cmp.Compare(y.size, x.size) })
	sizes := make([]float64, len(lanes))
	for i, l := range lanes {
		sizes[i] = float64(l.size)
	}
	for i, b := range treemap(sizes, box{0, 0, w, h}) {
		l := lanes[i]
		l.x.to, l.y.to, l.w.to, l.h.to = b.x/float64(f.w), b.y/h, b.w/float64(f.w), b.h/h
		if !animate {
			l.x.jump(l.x.to)
			l.y.jump(l.y.to)
			l.w.jump(l.w.to)
			l.h.jump(l.h.to)
		}
	}
	if a.opened != nil {
		a.tile(a.opened)
	}
}

// tile gives a language's largest items a box each, for the view inside it.
func (a *app) tile(l *lane) {
	f := a.layout().field
	const most = 28
	big := slices.Clone(l.items)
	slices.SortStableFunc(big, func(x, y *item) int { return cmp.Compare(y.size, x.size) })
	sizes, rest := []float64{}, 0.0
	for i, it := range big {
		it.box = box{}
		if i < most {
			sizes = append(sizes, float64(it.size))
		} else {
			rest += float64(it.size)
		}
	}
	w, h := float64(f.w), float64(f.h*2)
	area := box{0, 0, w, h}
	if rest > 0 { // the small ones share a strip at the end
		sum := rest
		for _, s := range sizes {
			sum += s
		}
		area.w = math.Round(w * (1 - rest/sum))
	}
	for i, b := range treemap(sizes, area) {
		big[i].box = box{b.x / w, b.y / h, b.w / w, b.h / h}
	}
}

// advance moves everything on by dt seconds, and reports whether anything is
// still moving.
func (a *app) advance(dt float64) bool {
	a.clock += dt
	moving := false
	busy := a.phase == scanning || a.phase == trimming
	toward := func(s *spring, stiffness, damping float64) {
		if a.still {
			s.jump(s.to)
		} else if s.at != s.to || s.v != 0 {
			moving = s.step(dt, stiffness, damping) || moving
		}
	}
	for i, l := range append(slices.Clone(a.lanes), a.total) {
		for _, s := range []*spring{&l.x, &l.y, &l.w, &l.h} {
			toward(s, 190, 24)
		}
		toward(&l.cut, 210, 27)
		toward(&l.mark, 320, 27)
		toward(&l.fill, 210, 28)
		l.lit.to = 1
		if a.phase != scanning && a.phase != trimming && a.sel < len(a.lanes) && a.sel != i {
			l.lit.to = 0
		}
		toward(&l.lit, 260, 32)
		if l.glow > 0 {
			if l.glow -= dt * 2.6; l.glow < 0 || a.still {
				l.glow = 0
			}
			moving = moving || l.glow > 0
		}
		if a.phase == trimming {
			if n := a.burning[l.name]; n != nil {
				l.burnt.to = float64(n.Load()) / float64(max(l.size, 1))
				toward(&l.burnt, 36, 12)
				a.kindle(l, dt)
			}
		}
	}
	if a.opened != nil {
		for _, it := range a.opened.items {
			toward(&it.cut, 210, 27)
		}
		if a.inside == nil && a.open.at == 0 {
			a.opened = nil
		}
	}
	toward(&a.span, 210, 28)
	// Tabs change in a fixed time: a spring creeps through its last few columns,
	// and on a screen made of characters that shows as a stutter.
	if a.slide = max(a.slide-dt/.28, 0); a.still {
		a.slide = 0
	}
	if a.page = a.slide * a.slide; a.slide > 0 {
		moving = true
	} else {
		a.leaving = nil
	}
	for _, s := range a.sides {
		if s.phase == scanning {
			s.loaded.to = max(s.loaded.to, s.share(s.scans, a.last))
		}
		toward(&s.loaded, 60, 16)
	}
	if a.phase == scanning {
		a.look()
	}
	toward(&a.open, 210, 27)
	toward(&a.turn, 120, 22)
	toward(&a.size, 90, 19)
	toward(&a.after, 150, 24)
	for i := range a.chart {
		for t := range a.chart[i] {
			toward(&a.chart[i][t], 170, 25)
		}
	}
	for i := range a.sparks {
		s := &a.sparks[i]
		s.age += dt
		s.x += (s.vx + 3*math.Sin(s.age*7+s.vx*9)) * dt
		s.y += s.vy * dt
		s.vy *= 1 - .9*dt
	}
	a.sparks = slices.DeleteFunc(a.sparks, func(s spark) bool { return s.age > s.life })
	moving = moving || len(a.sparks) > 0
	if a.phase == trimming && a.result != nil && a.burnedOut() {
		a.finish()
		moving = true
	}
	a.idling = !moving && a.phase != trimming
	return moving || busy || a.reading()
}

// kindle throws sparks from the edge where a language is burning away.
func (a *app) kindle(l *lane, dt float64) {
	f := a.layout().field
	if a.still || f.h == 0 || l.burnt.v <= .01 {
		return
	}
	w, h := float64(f.w), float64(f.h*2)
	x := float64(f.x) + (l.x.at+l.w.at*(1-l.burnt.at))*w
	tall := l.h.at * h
	want := min(l.burnt.v*tall*6, 260) * dt
	for n := int(want + rand.Float64()); n > 0 && len(a.sparks) < 240; n-- {
		a.sparks = append(a.sparks, spark{
			x: x, y: float64(f.y*2) + l.y.at*h + rand.Float64()*tall,
			vx: rand.Float64()*7 - 2, vy: -6 - rand.Float64()*13, life: .5 + rand.Float64()*.9,
		})
	}
}

func (a *app) burnedOut() bool {
	for _, l := range a.lanes {
		if math.Abs(l.burnt.to-l.burnt.at) > .004 {
			return false
		}
	}
	return true
}

// finish closes the gaps a trim left, and leaves the freed space standing open.
func (a *app) finish() {
	r := *a.result
	before := float64(a.all) / a.room
	for _, l := range a.lanes { // each box starts from the part that stayed
		l.w.jump(l.w.at * (1 - l.burnt.at))
		l.burnt.jump(0)
		l.cut.jump(max(0, float64(l.drop)/float64(max(l.size, 1))-l.burnt.at))
	}
	a.total.cut.jump(0)
	a.freedSoFar += r.Freed
	a.phase, a.forecast, a.forecasting, a.picked = freed, nil, false, nil
	a.sel, a.inside, a.opened = 0, nil, nil
	a.open.jump(0)
	left := int64(0)
	for _, s := range a.next.stores {
		left += s.Size()
	}
	a.room = float64(left) / before
	a.hang(a.next)
	for _, l := range a.lanes {
		l.cut.jump(l.cut.to)
	}
	a.size.jump(1)
	a.after.jump(a.after.to)
	a.sel = len(a.lanes)
	var notes []string
	for _, name := range slices.Sorted(maps.Keys(r.Skipped)) {
		notes = append(notes, "Skipped "+name+": "+r.Skipped[name]+".")
	}
	for _, err := range r.Errors[:min(len(r.Errors), 2)] {
		notes = append(notes, err.Error())
	}
	a.say(strings.Join(notes, " "), len(r.Errors) > 0)
	a.forget()
}

// forget takes what's gone off the other tabs: builds and clean up both list
// the caches of web frameworks.
func (a *app) forget() {
	for _, other := range a.sides {
		if other == a.side || other.phase != ready && other.phase != freed {
			continue
		}
		lost := false
		for _, s := range other.stores {
			if !s.inProjects {
				continue
			}
			s.Entries = slices.DeleteFunc(slices.Clone(s.Entries), func(e *Entry) bool {
				folder := e.Folder
				if len(e.Paths) > 0 {
					folder = e.Paths[0]
				}
				gone := folder != "" && !exists(folder)
				if gone {
					delete(other.picked, e)
				}
				lost = lost || gone
				return gone
			})
		}
		if lost {
			keep := a.cfg.keepRecent()
			if other.kind == cleanup {
				keep = 0
			}
			a.on(other.kind, func() { a.hang(newPicture(a.stores, rank(a.stores, keep, a.scanned), a.scanned)) })
		}
	}
}

// play runs the forecast for the current limits.
func (a *app) play() tea.Cmd {
	if a.forecast == nil {
		return nil
	}
	a.runs++
	k, n, f, limits, keep, again := a.kind, a.runs, a.forecast, maps.Clone(a.limits()), a.cfg.keepRecent(), a.again
	return func() tea.Msg {
		return futureMsg{k, n, f.run(nil, keep, 0), f.run(limits, keep, again)}
	}
}

func (a *app) changed() bool {
	return !maps.Equal(a.cfg.Downloads, a.saved.Downloads) || !maps.Equal(a.cfg.Builds, a.saved.Builds)
}

func (a *app) save() error {
	if err := a.cfg.save(); err != nil {
		a.say(err.Error(), true)
		return err
	}
	a.saved = a.cfg.clone()
	return nil
}

// limits are those of the tab being shown.
func (a *app) limits() Limits { return a.cfg.limits(a.kind) }

func (a *app) lane() *lane {
	if a.sel < len(a.lanes) {
		return a.lanes[a.sel]
	}
	return a.total
}

// setLimit changes a limit on screen. It's saved when the user says so, since
// a limit being tried out must not be one a scheduled trim acts on.
func (a *app) setLimit(l *lane, n int64) tea.Cmd {
	delete(a.limits(), l.name)
	if n >= 0 {
		a.limits()[l.name] = exactSize(n)
	}
	return a.retry()
}

// retry shows what the limits now on screen would do.
func (a *app) retry() tea.Cmd {
	if a.phase == freed {
		a.phase = ready
	}
	a.replan()
	return a.play()
}

// exactSize writes a size so that it reads back the same.
func exactSize(n int64) string {
	for _, u := range []struct {
		size int64
		name string
	}{{1e12, "TB"}, {1e9, "GB"}, {1e6, "MB"}} {
		if n >= u.size && n%(u.size/100) == 0 {
			return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", float64(n)/float64(u.size)), "0"), ".") + u.name
		}
	}
	return fmt.Sprintf("%dB", n)
}

// Limits move over round sizes.
var rounds = func() []int64 {
	var out []int64
	for p := 1e7; p < 1e13; p *= 10 {
		for _, m := range []float64{1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8} {
			out = append(out, int64(m*p))
		}
	}
	return out
}()

// nudge is the next round limit up or down. Past the end of the bar there is
// none, and from none it goes to the round sizes on either side of what is
// there now: down trims, up leaves room to grow.
func nudge(size, all, limit int64, up bool) int64 {
	if up {
		if limit < 0 {
			limit = size
		} else if limit >= max(2*size, all) {
			return -1
		}
		i, _ := slices.BinarySearch(rounds, limit+1)
		if i == len(rounds) {
			return -1
		}
		return rounds[i]
	}
	if limit < 0 {
		limit = size + 1
	}
	i, _ := slices.BinarySearch(rounds, limit)
	return rounds[max(i-1, 0)]
}

// suggest gives a limit with room for everything current projects list, two
// weeks of downloads and three days of builds.
func suggest(l *lane, now time.Time) int64 {
	var need int64
	for _, s := range l.stores {
		need += s.Other
		recent := 14 * day
		if s.built {
			recent = 3 * day
		}
		for _, e := range s.Entries {
			if now.Sub(e.LastUsed) < recent && !e.Orphan || len(e.Refs) > 0 && now.Sub(newest(e.Refs)) < 30*day {
				need += e.Size
			}
		}
	}
	i, _ := slices.BinarySearch(rounds, max(need+need/10, 1e8))
	return rounds[min(i, len(rounds)-1)]
}

func (a *app) key(k string) tea.Cmd {
	if k == "ctrl+z" {
		return tea.Suspend
	}
	if a.phase == trimming {
		if k == "esc" || k == "q" || k == "ctrl+c" {
			a.leave = a.leave || k != "esc"
			a.stop.Store(true)
			a.say("Stopping…", false)
		}
		return nil
	}
	if k == "ctrl+c" {
		return tea.Quit
	}
	if a.help {
		a.help = false
		if k != "q" {
			return nil
		}
	}
	if a.ask != "" {
		return a.answer(k)
	}
	if a.typing != "" {
		return a.typeLimit(k)
	}
	a.note = ""
	switch k {
	case "q":
		if a.changed() && a.phase != scanning {
			a.ask = "quit"
			return nil
		}
		return tea.Quit
	case "?":
		a.help = true
		return nil
	}
	switch {
	case k == "tab":
		a.turnPage(a.tabAt(1))
		return nil
	case k == "shift+tab":
		a.turnPage(a.tabAt(-1))
		return nil
	case k == "r" && a.reading():
		a.say("Still reading the last tab. Try again in a moment.", false)
		return nil
	case k == "r":
		a.say("", false)
		return a.scan()
	case a.phase == scanning || len(a.lanes) == 0:
		return nil
	}
	l := a.lane()
	if a.kind == cleanup && !slices.Contains([]string{"up", "k", "down", "j", "pgup", "ctrl+u", "pgdown", "ctrl+d", "home", "g", "end", "G", "enter", "esc"}, k) {
		return a.pickKey(k)
	}
	switch k {
	case "up", "k":
		a.goBy(-1)
	case "down", "j":
		a.goBy(1)
	case "pgup", "ctrl+u":
		a.goBy(-a.listHeight() + 2)
	case "pgdown", "ctrl+d", "space":
		a.goBy(a.listHeight() - 2)
	case "home", "g":
		a.goBy(-1 << 30)
	case "end", "G":
		a.goBy(1 << 30)
	case "left", "h":
		return a.setLimit(l, nudge(l.size, a.all, l.limit, false))
	case "right", "l":
		return a.setLimit(l, nudge(l.size, a.all, l.limit, true))
	case "x", "backspace", "delete":
		return a.setLimit(l, -1)
	case "enter":
		if a.inside == nil && l != a.total {
			a.enter(l)
		}
	case "esc":
		if a.inside != nil {
			a.inside, a.open.to = nil, 0
		} else if a.weeks {
			a.weeks, a.turn.to = false, 0
		}
	case "w":
		a.inside, a.open.to = nil, 0
		a.weeks = !a.weeks
		a.turn.to = 0
		if a.weeks {
			a.turn.to = 1
		}
	case "[", "]":
		steps := []float64{0, .02, .05, .1, .2, .3, .5}
		i, found := slices.BinarySearch(steps, a.again)
		if k == "[" {
			i--
		} else if found {
			i++
		}
		a.again, a.againKnown = steps[min(max(i, 0), len(steps)-1)], false
		return a.play()
	case "a":
		for _, l := range a.lanes {
			a.limits()[l.name] = exactSize(suggest(l, a.scanned))
		}
		if a.kind == builds {
			a.say("Suggested: room for 3 days of builds, and for the ones in projects you worked on in the last 30 days.", false)
		} else {
			a.say("Suggested: room for 2 weeks of downloads, and for all that projects from the last 30 days list.", false)
		}
		return a.retry()
	case "u":
		a.cfg = a.saved.clone()
		a.say("Back to the saved limits.", false)
		var other tea.Cmd
		a.on(1-a.kind, func() { other = a.retry() })
		return tea.Batch(a.retry(), other)
	case "s":
		if a.save() == nil {
			a.say("Saved. Nothing is deleted until a trim.", false)
		}
	case "b":
		return a.toggleBackground()
	case "t":
		return a.askTrim()
	default:
		if len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
			a.typing = k
		}
	}
	return nil
}

// goBy moves the selection: between languages, or between items inside one.
func (a *app) goBy(by int) {
	if a.inside != nil {
		a.cursor = min(max(a.cursor+by, 0), max(len(a.inside.items)-1, 0))
		a.follow()
		return
	}
	a.sel = min(max(a.sel+by, 0), len(a.lanes))
}

// follow keeps the cursor in sight.
func (a *app) follow() {
	n := a.listHeight() - 1 // the limit takes a line
	a.top = min(max(a.top, a.cursor-n+1), a.cursor)
	a.top = min(a.top, max(len(a.inside.items)-n, 0))
}

func (a *app) enter(l *lane) {
	a.inside, a.opened, a.open.to = l, l, 1
	a.weeks, a.turn.to = false, 0
	a.tile(l)
	a.cursor = max(slices.IndexFunc(l.items, func(it *item) bool { return it.gone > 0 }), 0)
	a.top = max(a.cursor-a.listHeight()/3, 0)
	a.follow()
}

func (a *app) typeLimit(k string) tea.Cmd {
	switch {
	case k == "esc":
		a.typing = ""
	case k == "backspace":
		a.typing = a.typing[:len(a.typing)-1]
	case k == "enter":
		s := a.typing
		if strings.Trim(s, "0123456789.") == "" {
			s += "GB"
		}
		n, err := parseSize(s)
		if err != nil {
			a.say(err.Error(), true)
			return nil
		}
		a.typing, a.note = "", ""
		return a.setLimit(a.lane(), n)
	case len(k) == 1 && len(a.typing) < 8 && strings.Contains("0123456789.kmgtibKMGTIB", k):
		a.typing += strings.ToUpper(k)
	}
	return nil
}

// pickKey handles the keys that work differently where things are picked.
func (a *app) pickKey(k string) tea.Cmd {
	var scope []*item // what the key is about
	for _, l := range a.lanes {
		if a.inside == l || a.inside == nil && (a.lane() == l || a.lane() == a.total) {
			scope = append(scope, l.items...)
		}
	}
	switch k {
	case "space":
		if a.inside == nil {
			return a.pickAll(scope)
		}
		return a.pickOne(a.inside.items[a.cursor].entry)
	case "p":
		if a.inside == nil {
			return nil
		}
		project := a.inside.items[a.cursor].entry.Project
		if project == "" {
			a.say("This belongs to no project. Space picks it alone.", false)
			return nil
		}
		return a.pickAll(slices.DeleteFunc(scope, func(it *item) bool { return it.entry.Project != project }))
	case "a":
		if a.inside == nil {
			scope = nil
			for _, l := range a.lanes {
				scope = append(scope, l.items...)
			}
		}
		return a.pickAll(scope)
	case "x", "u", "backspace", "delete":
		a.picked = nil
		return a.retry()
	case "t":
		if len(a.plan.Drop) == 0 {
			a.say("Nothing is picked yet. Space picks.", false)
			return nil
		}
		a.ask, a.busy, a.why = "trim", nil, nil
	}
	return nil
}

func (a *app) pickOne(e *Entry) tea.Cmd {
	switch {
	case e.Held != "":
		a.say("Can't clear "+e.title()+": "+e.Held+".", false)
		return nil
	case a.picked[e]:
		delete(a.picked, e)
	default:
		if a.picked == nil {
			a.picked = map[*Entry]bool{}
		}
		a.picked[e] = true
		if e.Loses != "" {
			a.say("Picked. Clearing it loses "+e.Loses+".", false)
		}
	}
	return a.retry()
}

// pickAll picks what comes back or is only scrap. What loses something has to
// be picked by itself. A second time it lets go of them all.
func (a *app) pickAll(items []*item) tea.Cmd {
	var easy, all []*Entry
	fresh := false
	var alone int64
	for _, it := range items {
		if e := it.entry; e.Held == "" {
			all = append(all, e)
			if e.Loses == "" {
				easy = append(easy, e)
				fresh = fresh || !a.picked[e]
			} else {
				alone += e.Size
			}
		}
	}
	if !fresh && slices.ContainsFunc(all, func(e *Entry) bool { return a.picked[e] }) {
		for _, e := range all {
			delete(a.picked, e)
		}
		return a.retry()
	}
	if len(easy) == 0 {
		if alone > 0 {
			a.say("All of this loses something, so pick it one by one: enter, then space.", false)
		} else {
			a.say("Nothing here can go: it's in use, was used lately, or has work that's only there.", false)
		}
		return nil
	}
	if a.picked == nil {
		a.picked = map[*Entry]bool{}
	}
	for _, e := range easy {
		a.picked[e] = true
	}
	if alone > 0 {
		how := "enter, then pick it one by one."
		if a.inside != nil {
			how = "pick it one by one, with space."
		}
		a.say("Picked what can come back. "+formatSize(alone)+" more loses something: "+how, false)
	}
	return a.retry()
}

func (a *app) askTrim() tea.Cmd {
	if len(a.plan.Drop) == 0 {
		if len(a.limits()) == 0 {
			a.say("Set a limit first: ← on a language, or a for suggestions.", false)
		} else {
			a.say("Nothing to delete: what's left is within the limits, or too recent to touch.", false)
		}
		return nil
	}
	if time.Since(a.scanned) > 5*time.Minute && !a.reading() { // things may have been used since
		a.confirmAfter = true
		return a.scan()
	}
	a.ask, a.busy = "trim", nil
	var stores []*Store
	for _, e := range a.plan.Drop {
		if !slices.Contains(stores, e.Store) {
			stores = append(stores, e.Store)
		}
	}
	return func() tea.Msg {
		refreshProcesses()
		var busy busyMsg
		for _, s := range stores {
			if why := s.inUse(); why != "" {
				busy.stores = append(busy.stores, s)
				busy.why = append(busy.why, s.Name+" is skipped: "+why+".")
			}
		}
		return busy
	}
}

// canGo is how much a trim would delete, without the caches in use.
func (a *app) canGo() int64 {
	var n int64
	for _, e := range a.plan.Drop {
		if !slices.Contains(a.busy, e.Store) {
			n += e.Size
		}
	}
	return n
}

func (a *app) answer(k string) tea.Cmd {
	what := a.ask
	switch k { // not Enter: it's too easy to press by accident
	case "y", "Y":
		a.ask = ""
		if (what == "quit" || a.kind != cleanup) && a.save() != nil {
			return nil
		}
		if what == "quit" {
			return tea.Quit
		}
		return a.trim()
	case "n", "N":
		a.ask = ""
		if what == "quit" {
			return tea.Quit
		}
	case "esc", "q":
		a.ask = ""
	}
	return nil
}

func (a *app) trim() tea.Cmd {
	a.phase, a.result, a.stop, a.leave = trimming, nil, &atomic.Bool{}, false
	a.weeks, a.turn.to, a.inside, a.open.to = false, 0, nil, 0
	a.burning = map[string]*atomic.Int64{}
	for _, l := range a.lanes {
		a.burning[l.name] = &atomic.Int64{}
	}
	p, h, burning, stop, since := a.plan, a.history, a.burning, a.stop, a.scanned
	stores, keep, dated, k := a.stores, a.cfg.keepRecent(), a.dated, a.kind
	return tea.Batch(a.move(), func() tea.Msg {
		<-dated // the history needs those dates, and they go with the files
		r := p.apply(since, false, func(e *Entry, done bool) bool {
			if done {
				burning[e.Store.Lang].Add(e.Size)
			}
			return !stop.Load()
		})
		if k != cleanup { // it says nothing about how fast caches fill up
			h.record(r.Gone, time.Now())
			if err := h.save(); err != nil {
				r.Errors = append(r.Errors, err)
			}
		}
		var left []*Store // copies, since the screen still shows the old ones
		for _, s := range stores {
			c := *s
			c.Entries = nil
			for _, e := range s.Entries {
				if !r.Gone[e] {
					e := *e
					e.Store = &c
					c.Entries = append(c.Entries, &e)
				}
			}
			left = append(left, &c)
		}
		return trimmedMsg{r, newPicture(left, rank(left, keep, since), since)}
	})
}

func (a *app) toggleBackground() tea.Cmd {
	if a.background {
		return func() tea.Msg { err := scheduleOff(); return scheduledMsg{scheduled(), err} }
	}
	if !a.cfg.any() {
		a.say("Set a limit first: ← on a language, or a for suggestions.", false)
		return nil
	}
	if a.save() != nil {
		return nil
	}
	return func() tea.Msg { err := scheduleOn(); return scheduledMsg{scheduled(), err} }
}

func (a *app) mouse(msg tea.MouseMsg) tea.Cmd {
	if a.phase == trimming || a.ask != "" || a.help {
		return nil
	}
	m, lay := msg.Mouse(), a.layout()
	if _, click := msg.(tea.MouseClickMsg); click && m.Button == tea.MouseLeft && m.Y == lay.head {
		for _, b := range a.tabs() {
			if m.X >= b.x-1 && m.X <= b.x+width(b.text) && b.kind != a.kind {
				a.turnPage(b.kind)
				return a.move()
			}
		}
	}
	if a.phase == scanning || len(a.lanes) == 0 {
		return nil
	}
	switch msg.(type) {
	case tea.MouseReleaseMsg:
		a.dragging = false
		a.scale()
		return a.move()
	case tea.MouseMotionMsg:
		if a.dragging {
			return tea.Batch(a.drag(m.X, lay), a.move())
		}
	case tea.MouseWheelMsg:
		by := 1
		if m.Button == tea.MouseWheelUp {
			by = -1
		} else if m.Button != tea.MouseWheelDown {
			return nil
		}
		if a.inside != nil {
			by *= 3
		}
		a.goBy(by)
		return a.move()
	case tea.MouseClickMsg:
		if m.Button != tea.MouseLeft {
			return nil
		}
		a.typing, a.note = "", ""
		if a.inside != nil {
			if i := a.itemAt(m.Y, lay); i >= 0 {
				if a.cursor == i && a.kind == cleanup {
					return tea.Batch(a.pickOne(a.inside.items[i].entry), a.move())
				}
				a.cursor = i
			}
			return a.move()
		}
		if i := m.Y - lay.rows; i >= 0 && i <= len(a.lanes) {
			a.sel = i
			if m.X >= lay.barX && m.X < lay.barX+lay.barW && a.kind != cleanup {
				a.dragging = true
				return tea.Batch(a.drag(m.X, lay), a.move())
			}
			return a.move()
		}
		if x, y := m.X-lay.field.x, m.Y-lay.field.y; !a.weeks && y >= 0 && y < lay.field.h {
			fx, fy := (float64(x)+.5)/float64(lay.field.w), (float64(y)+.5)/float64(lay.field.h)
			for i, l := range a.lanes {
				if fx >= l.x.at && fx < l.x.at+l.w.at && fy >= l.y.at && fy < l.y.at+l.h.at {
					if a.sel == i && a.lastClickedBox == l {
						a.enter(l)
					}
					a.sel, a.lastClickedBox = i, l
					return a.move()
				}
			}
		}
	}
	return nil
}

// drag sets the limit to the round size under the pointer.
func (a *app) drag(x int, lay layout) tea.Cmd {
	l := a.lane()
	at := (float64(x-lay.barX) + .5) / float64(lay.barW)
	if at >= 1 {
		return a.setLimit(l, -1)
	}
	want := int64(max(at, 0) * max(at, 0) * a.barTop)
	i, _ := slices.BinarySearch(rounds, want)
	if i > 0 && (i == len(rounds) || want-rounds[i-1] < rounds[i]-want) {
		i--
	}
	if n := rounds[i]; n != l.limit {
		return a.setLimit(l, n)
	}
	return nil
}
