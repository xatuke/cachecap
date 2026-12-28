package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Entry is the smallest piece of a cache that can go on its own: one package
// version, one build output, one Xcode project's build folder.
type Entry struct {
	Store    *Store
	Name     string // empty when the cache doesn't say what it is
	Size     int64
	LastUsed time.Time   // what the cache itself shows; often just when it was downloaded
	Born     time.Time   // when it was first cached; see findBirths
	Refs     []time.Time // for each project that needs it, when that was last worked on
	Orphan   bool        // belongs to a project that no longer exists
	Paths    []string    // what to delete, in order
	remove   func() error

	// For the clean up tab:
	Project string
	Tag     string // a short name, for the map
	Held    string // why it can't be cleared
	Loses   string // what clearing it loses for good
	Note    string // whose it is, or how it comes back
	Folder  string // where it is, when it's one folder

	worth float64 // its score, when it was last ranked
	place int     // its place in the order of deletion, from 1; 0 can't go now
}

// Store is one cache folder of one tool.
type Store struct {
	Name string // "Go modules"
	Lang string
	Root string
	scan func(s *Store, u *Usage) ([]*Entry, int64, error)
	// lock keeps the tool out while entries are deleted.
	lock func(s *Store) (unlock func(), err error)
	busy []busyRule
	// after runs once entries are gone, while the lock is still held.
	after func(s *Store) error
	// Projects can't be matched to these entries, so only their dates count.
	datesOnly bool
	// Made on this computer, so it's built again rather than downloaded.
	built bool
	// Folders inside projects instead of one cache, so there's no Root.
	inProjects bool
	// On the clean up tab: cleared by hand, never by a limit.
	cleanup bool
	keep    time.Duration // what was used this recently can't be picked
	Note    string        // why something isn't counted
	work    *work         // how far reading it is

	Entries []*Entry
	Other   int64 // indexes and such, which are counted but never deleted
	Err     error
}

func (s *Store) Size() int64 {
	n := s.Other
	for _, e := range s.Entries {
		n += e.Size
	}
	return n
}

func (s *Store) kind() kind {
	if s.cleanup {
		return cleanup
	}
	if s.built {
		return builds
	}
	return downloads
}

var languages = []string{"node", "python", "go", "rust", "java", "swift", "homebrew"}

func envOr(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return expand(v)
	}
	return fallback
}

func allStores() []*Store {
	h := home()
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = filepath.Join(h, ".cache")
	}
	npm := envOr("npm_config_cache", npmrcCache(filepath.Join(h, ".npm")))
	cargo := envOr("CARGO_HOME", filepath.Join(h, ".cargo"))
	gradle := filepath.Join(envOr("GRADLE_USER_HOME", filepath.Join(h, ".gradle")), "caches")
	uv := envOr("UV_CACHE_DIR", filepath.Join(envOr("XDG_CACHE_HOME", filepath.Join(h, ".cache")), "uv"))
	gopath, _, _ := strings.Cut(goEnv("GOPATH", filepath.Join(h, "go")), string(filepath.ListSeparator))

	goBusy := []busyRule{{name: "go", maxAge: startupTime}}
	rustBusy := []busyRule{{name: "cargo", maxAge: startupTime}}
	// An idle Gradle daemon still remembers which files exist.
	gradleBusy := []busyRule{{name: "java", contains: "GradleDaemon", hint: "stop it with `gradle --stop`"}, {name: "java", contains: "GradleWrapperMain"}}
	swiftBusy := []busyRule{{name: "xcodebuild", maxAge: startupTime}, {name: "swift-build", maxAge: startupTime}, {name: "pod", maxAge: startupTime}}

	stores := []*Store{
		{Name: "npm downloads", Lang: "node", Root: filepath.Join(npm, "_cacache"), scan: scanNpm},
		{Name: "npx installs", Lang: "node", Root: filepath.Join(npm, "_npx"), scan: scanNpx, datesOnly: true},
		{Name: "Bun packages", Lang: "node", Root: envOr("BUN_INSTALL_CACHE_DIR", filepath.Join(envOr("BUN_INSTALL", filepath.Join(h, ".bun")), "install", "cache")), scan: scanBun},
		{Name: "pip downloads", Lang: "python", Root: envOr("PIP_CACHE_DIR", filepath.Join(cache, "pip")), scan: scanPip},
		{Name: "uv packages", Lang: "python", Root: uv, scan: scanUv, lock: lockUv, after: sweepUv},
		{Name: "Go modules", Lang: "go", Root: goEnv("GOMODCACHE", filepath.Join(gopath, "pkg", "mod")), scan: scanGoMod, busy: goBusy},
		{Name: "Go build cache", Lang: "go", Root: goEnv("GOCACHE", filepath.Join(cache, "go-build")), scan: scanGoBuild, datesOnly: true, built: true},
		{Name: "Cargo crates", Lang: "rust", Root: cargo, scan: scanCargo, lock: lockCargo, busy: rustBusy},
		{Name: "Gradle libraries", Lang: "java", Root: gradle, scan: scanGradleLibraries, busy: gradleBusy},
		{Name: "Gradle build cache", Lang: "java", Root: gradle, scan: scanGradleBuilds, datesOnly: true, built: true, busy: gradleBusy},
		{Name: "Homebrew downloads", Lang: "homebrew", Root: envOr("HOMEBREW_CACHE", filepath.Join(cache, "Homebrew")), scan: scanHomebrew, datesOnly: true, busy: []busyRule{{name: "ruby", contains: "brew.rb", maxAge: startupTime}}},
	}
	for _, p := range [][2]string{{"rust", "Rust projects"}, {"java", "Gradle and Maven projects"}, {"swift", "Swift projects"}, {"node", "Web projects"}} {
		stores = append(stores, &Store{Name: p[1], Lang: p[0], scan: scanProjectBuilds, built: true, inProjects: true})
	}
	if cacheIsMac := strings.HasSuffix(cache, "Library/Caches"); cacheIsMac {
		stores = append(stores,
			&Store{Name: "Xcode builds", Lang: "swift", Root: filepath.Join(h, "Library/Developer/Xcode/DerivedData"), scan: scanDerivedData, datesOnly: true, built: true, busy: swiftBusy},
			&Store{Name: "CocoaPods", Lang: "swift", Root: filepath.Join(cache, "CocoaPods"), scan: scanCocoaPods, busy: swiftBusy},
			&Store{Name: "Swift packages", Lang: "swift", Root: filepath.Join(cache, "org.swift.swiftpm"), scan: scanSwiftPM, datesOnly: true, busy: swiftBusy},
		)
	}
	return stores
}

// loadStores measures the caches that exist, of the given languages (all when
// none are given), at the same time.
func loadStores(u *Usage, langs map[string]bool) []*Store {
	stores := findStores(langs)
	measure(stores, u, nil)
	return stores
}

func findStores(langs map[string]bool) []*Store {
	var out []*Store
	for _, s := range allStores() {
		if len(langs) > 0 && !langs[s.Lang] {
			continue
		}
		if s.inProjects {
			out = append(out, s)
			continue
		}
		// Work on the real folder, so a cache moved elsewhere by a symlink is fine.
		root, err := filepath.EvalSymlinks(s.Root)
		if err != nil {
			continue
		}
		s.Root = root
		out = append(out, s)
	}
	return out
}

// measure reads the stores at the same time, and calls done (if given) as each
// one is finished.
func measure(stores []*Store, u *Usage, done func(*Store)) {
	refreshProcesses()
	var wg sync.WaitGroup
	for _, s := range stores {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Entries, s.Other, s.Err = s.scan(s, u)
			for _, e := range s.Entries {
				e.Store = s
			}
			if done != nil {
				done(s)
			}
		}()
	}
	wg.Wait()
}

// delete removes one entry and reports whether it did.
func (e *Entry) delete(trash string, since time.Time) (bool, error) {
	if e.Store.inProjects { // it checks what it is itself
		if err := e.remove(); err != nil {
			return false, err
		}
		return true, nil
	}
	for _, p := range e.Paths {
		rel, err := filepath.Rel(e.Store.Root, p)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return false, fmt.Errorf("refusing to delete %s: it is outside %s", p, e.Store.Root)
		}
	}
	if len(e.Paths) > 0 {
		if fi, err := os.Lstat(e.Paths[0]); err == nil && fi.ModTime().After(since) {
			return false, nil // used since we looked
		}
	}
	if e.remove != nil {
		return true, e.remove()
	}
	for _, p := range e.Paths {
		if err := discard(p, trash); err != nil {
			return false, err
		}
	}
	return true, nil
}

// discard deletes a file or folder. A folder is first moved aside in one step,
// so an interrupted run never leaves half a package that a tool would trust.
func discard(path, trash string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return os.Remove(path)
	}
	if err := os.MkdirAll(trash, 0o700); err != nil {
		return err
	}
	if fi.Mode()&0o200 == 0 { // Go makes module folders read-only
		if err := os.Chmod(path, fi.Mode()|0o700); err != nil {
			return err
		}
	}
	tmp, err := os.MkdirTemp(trash, "")
	if err != nil {
		return err
	}
	if err := os.Rename(path, filepath.Join(tmp, "x")); err != nil {
		return err
	}
	return removeAll(tmp)
}

func removeAll(path string) error {
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

func trashDir(s *Store) string {
	if s.inProjects {
		return "" // see aside
	}
	return filepath.Join(s.Root, ".cachecap-trash")
}

// diskSize is the space a file takes, shared equally between its hard links.
func diskSize(fi fs.FileInfo) int64 {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fi.Size()
	}
	n := st.Blocks * 512
	if st.Nlink > 1 && !fi.IsDir() {
		n /= int64(st.Nlink)
	}
	return n
}

// walkers bounds how many folders are read at once, across all caches. More
// than a few only burns processor time on macOS; it finishes no sooner.
var walkers = make(chan struct{}, 4)

// filesRead counts every file measured, to show that something is going on.
var filesRead atomic.Int64

// treeSize adds up a folder, and finds the newest change to its top two levels.
func treeSize(root string) (int64, time.Time) { return measureTree(root, 2, nil) }

// measureTree adds up a folder, and finds the newest change to its top levels.
// The files it reads are also added to w.
func measureTree(root string, levels int, w *work) (int64, time.Time) {
	fi, err := os.Lstat(root)
	if err != nil {
		return 0, time.Time{}
	}
	size, newest := diskSize(fi), fi.ModTime()
	if !fi.IsDir() {
		return size, newest
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		var n, files int64
		var t time.Time
		var dirs []string
		found := func(name string, isDir bool, size int64, changed time.Time) {
			n += size
			files++
			if depth < levels {
				t = latest(t, changed)
			}
			if isDir {
				dirs = append(dirs, name)
			}
		}
		if !readSizes(dir, found) {
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if fi, err := e.Info(); err == nil {
					found(e.Name(), e.IsDir(), diskSize(fi), fi.ModTime())
				}
			}
		}
		mu.Lock()
		size += n
		newest = latest(newest, t)
		mu.Unlock()
		filesRead.Add(files)
		w.read(dir, files)
		for _, name := range dirs {
			sub := filepath.Join(dir, name)
			select {
			case walkers <- struct{}{}: // someone is free to help
				wg.Add(1)
				go func() {
					defer wg.Done()
					walk(sub, depth+1)
					<-walkers
				}()
			default:
				walk(sub, depth+1)
			}
		}
	}
	walkers <- struct{}{}
	walk(root, 0)
	<-walkers
	wg.Wait()
	return size, newest
}

// each runs f for every item at the same time and waits for all of them.
func each[T any](items []T, f func(T)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, it := range items {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			f(it)
			<-slots
		}()
	}
	wg.Wait()
}

func glob(parts ...string) []string {
	m, _ := filepath.Glob(filepath.Join(parts...))
	return m
}

// A tool that has just started may be about to read what we would delete. One
// that has been up for long, like `go run ./server`, has what it needs.
const startupTime = 30 * time.Minute

type busyRule struct {
	name     string        // the program's file name
	contains string        // text that must also be in its command line
	maxAge   time.Duration // ignore it when it has run longer than this; 0 means never
	hint     string
}

type process struct {
	pid     string
	command string
	age     time.Duration
}

// running programs, read once per scan and again before deleting.
var procs struct {
	sync.Mutex
	list  []process
	read  bool
	dirs  map[string]string // pid -> working folder; read only when it's needed
	asked bool
}

func processes() []process {
	procs.Lock()
	defer procs.Unlock()
	if !procs.read {
		procs.list, procs.read = listProcesses(), true
	}
	return procs.list
}

func refreshProcesses() {
	procs.Lock()
	procs.read, procs.asked = false, false
	procs.Unlock()
	refreshOpen()
}

func listProcesses() []process {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,etime=,command=").Output()
	if err != nil {
		return nil
	}
	var ps []process
	for line := range strings.Lines(string(out)) {
		pid, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		etime, cmd, ok := strings.Cut(strings.TrimSpace(rest), " ")
		if ok {
			ps = append(ps, process{pid, strings.TrimSpace(cmd), parseElapsed(etime)})
		}
	}
	return ps
}

// workingDir is the folder a program runs in. It's not known when that can't
// be looked up at all; for other people's programs it's known to be none of ours.
func workingDir(pid string) (dir string, known bool) {
	if runtime.GOOS == "linux" {
		dir, _ = os.Readlink("/proc/" + pid + "/cwd")
		return dir, true
	}
	procs.Lock()
	defer procs.Unlock()
	if !procs.asked {
		procs.asked, procs.dirs = true, nil
		out, _ := exec.Command("lsof", "-a", "-d", "cwd", "-u", strconv.Itoa(os.Getuid()), "-Fpn").Output()
		if len(out) > 0 { // it reports failure when even one program can't be read
			procs.dirs = map[string]string{}
		}
		of := ""
		for line := range strings.Lines(string(out)) {
			switch line = strings.TrimSuffix(line, "\n"); line[:min(1, len(line))] {
			case "p":
				of = line[1:]
			case "n":
				procs.dirs[of] = line[1:]
			}
		}
	}
	return procs.dirs[pid], procs.dirs != nil
}

// parseElapsed reads ps's [[days-]hours:]minutes:seconds.
func parseElapsed(s string) time.Duration {
	var total time.Duration
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, _ := strconv.Atoi(d)
		total, s = time.Duration(n)*24*time.Hour, rest
	}
	var secs int
	for _, p := range strings.Split(s, ":") {
		n, _ := strconv.Atoi(p)
		secs = secs*60 + n
	}
	return total + time.Duration(secs)*time.Second
}

// matches looks at the program first: a shell or an editor can have any text in
// its command line. The program's path may have spaces, so it's also taken to
// end at the first option.
func (r busyRule) matches(command string) bool {
	word, _, _ := strings.Cut(command, " ")
	path, _, _ := strings.Cut(command, " -")
	return (filepath.Base(word) == r.name || filepath.Base(path) == r.name) && strings.Contains(command, r.contains)
}

// inUse says which running tool stands in the way of cleaning this store.
func (s *Store) inUse() string {
	for _, r := range s.busy {
		for _, p := range processes() {
			if r.matches(p.command) && (r.maxAge == 0 || p.age < r.maxAge) {
				what := cmp.Or(r.contains, r.name)
				if r.hint != "" {
					return what + " is running; " + r.hint
				}
				return what + " is running"
			}
		}
	}
	return ""
}

// running reports whether a program was started from inside this folder, as
// npx-installed servers are.
func running(path string) bool {
	for _, p := range processes() {
		if strings.Contains(p.command, path+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
