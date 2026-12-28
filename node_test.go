package main

import (
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func named(stores []*Store, name string) *Store {
	return stores[slices.IndexFunc(stores, func(s *Store) bool { return s.Name == name })]
}

// install makes a project with a node_modules of 2 MB, as a package manager would.
func install(t *testing.T, project, lock string, days float64) string {
	if lock != "" {
		write(t, filepath.Join(project, lock), "{}")
	}
	write(t, project+"/index.js", "mine")
	write(t, project+"/node_modules/.bin/x", "x")
	return build(t, project, "package.json", "node_modules", "left-pad/index.js", days)
}

func cleanups() []*Store {
	stores := cleanupStores(defaultConfig())
	refreshOpen()
	measure(stores, scanProjects([]string{"~"}, false), nil)
	apart(stores)
	return stores
}

func TestNodeModules(t *testing.T) {
	w := home1(t)
	install(t, w+"/shop", "package-lock.json", 40)
	build(t, w+"/shop", "package.json", ".next", "BUILD_ID", 40)
	build(t, w+"/shop", "package.json", ".turbo", "x", 40)
	install(t, w+"/unlocked", "", 40)
	install(t, w+"/lately", "yarn.lock", .1)
	install(t, w+"/committed", "bun.lock", 40)
	git(t, w+"/committed", "init", "-q")
	git(t, w+"/committed", "add", ".")
	write(t, w+"/mono/pnpm-lock.yaml", "x")
	git(t, w+"/mono", "init", "-q")
	install(t, w+"/mono/apps/web", "", 40)
	age(w+"/mono", 40*day)
	age(w+"/committed", 40*day)

	// These came with something, and nothing would bring them back.
	build(t, w+"/extracted-app", "package.json", "node_modules", "x", 40)
	build(t, w+"/plugin", "plugin.json", "node_modules", ".bin/x", 40)
	write(t, w+"/linked/package.json", "{}")
	write(t, w+"/linked/package-lock.json", "{}")
	if err := os.Symlink(w+"/shop/node_modules", w+"/linked/node_modules"); err != nil {
		t.Fatal(err)
	}

	// A server at work in its project.
	served := install(t, w+"/served", "package-lock.json", 40)
	server := standIn(t, w+"/served", os.Args[0])
	server.Args = []string{"node", "server.js"}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { server.Process.Kill(); server.Wait() }()

	want := map[string]string{
		"shop: node_modules":          "back with: npm ci",
		"shop: .next":                 "Next.js makes it again",
		"shop: .turbo":                "Turborepo makes it again",
		"unlocked: node_modules":      "loses its exact versions",
		"lately: node_modules":        "loses an install you used 2 hours ago",
		"committed: node_modules":     "can't go: it's committed to git",
		"mono: apps/web/node_modules": "back with: pnpm install",
		"served: node_modules":        "can't go: node is running in the project",
	}
	stores := cleanups()
	entries := map[string]*Entry{}
	for _, s := range stores {
		for _, e := range s.Entries {
			if s.Lang == "node_modules" {
				entries[e.title()] = e
			}
		}
	}
	for title, why := range want {
		if e := entries[title]; e == nil {
			t.Errorf("%s isn't listed", title)
		} else if got := e.why(time.Now()); !strings.Contains(got, why) {
			t.Errorf("%s: %q, want %q", title, got, why)
		}
	}
	if len(entries) != len(want) {
		t.Errorf("it lists %d things, want %d: %v", len(entries), len(want), entries)
	}
	if t.Failed() {
		return
	}

	// What changed since, or was held all along, stays.
	write(t, w+"/unlocked/node_modules/left-pad/patched.js", "x")
	for title, gone := range map[string]bool{"shop: node_modules": true, "shop: .next": true, "mono: apps/web/node_modules": true, "unlocked: node_modules": false, "served: node_modules": false, "committed: node_modules": false} {
		e := entries[title]
		if err := e.remove(); (err == nil) != gone {
			t.Errorf("clearing %s: %v", title, err)
		}
		if exists(e.Folder) == gone {
			t.Errorf("%s: gone is %v, want %v", title, !gone, gone)
		}
	}
	if !exists(served) || !exists(w, "shop/index.js") || !exists(w, "shop/package-lock.json") || !exists(w, "shop/.turbo") {
		t.Error("clearing took something else along")
	}
	if left := glob(w, "shop", ".cachecap*"); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
}

// Agents' tools are often started in a project, and use none of its packages.
func TestWhatRunsElsewhere(t *testing.T) {
	for command, want := range map[string]bool{
		"npm exec @playwright/mcp@latest":                true,
		"node /Users/x/.npm/_npx/98/node_modules/.bin/y": true,
		"npx vite":               true,
		"npm install":            false,
		"npm run dev":            false,
		"node server.js":         false,
		"node /opt/npx-ish/a.js": false,
	} {
		if elsewhere.MatchString(command) != want {
			t.Errorf("%s: want %v", command, want)
		}
	}
}

// Packages in an agent's checkout count once: with it when it can go, and by
// themselves when it can't.
func TestPackagesInsideCheckouts(t *testing.T) {
	w := home1(t)
	shop := w + "/shop"
	write(t, shop+"/package.json", "{}")
	write(t, shop+"/package-lock.json", "{}")
	write(t, shop+"/.gitignore", "node_modules\n")
	git(t, w, "init", "-q", shop)
	git(t, shop, "add", ".")
	git(t, shop, "commit", "-qm", "x")
	for _, name := range []string{"done", "going"} {
		dir := shop + "/.claude/worktrees/" + name
		git(t, shop, "worktree", "add", "-q", dir)
		install(t, dir, "", 40)
		if name == "done" {
			os.Remove(dir + "/index.js")
			git(t, dir, "checkout", "-q", ".")
		}
	}
	age(w, 40*day)
	stores := cleanups()
	var packages []string
	for _, e := range named(stores, "installed packages").Entries {
		packages = append(packages, e.title())
	}
	if !slices.Equal(packages, []string{"going: node_modules"}) {
		t.Errorf("packages by themselves: %v", packages)
	}
	for _, e := range named(stores, "worktrees and copies").Entries {
		t.Logf("%s: %s, held %q, loses %q", e.title(), formatSize(e.Size), e.Held, e.Loses)
		if held, large := e.Held != "", e.Size > 2e6; held == large {
			t.Errorf("%s is %s, held: %q", e.title(), formatSize(e.Size), e.Held)
		}
	}
}

// The build caches of web frameworks are on two tabs, so clearing them on one
// takes them off the other.
func TestTheOtherTabForgets(t *testing.T) {
	w := home1(t)
	install(t, w+"/shop", "package-lock.json", 40)
	next := build(t, w+"/shop", "package.json", ".next", "BUILD_ID", 40)
	p := fly(t, newApp(defaultConfig()))
	p.until("everything", func() bool { return !p.a.reading() })
	if n := len(p.a.sides[builds].lanes); n != 1 {
		t.Fatalf("builds shows %d languages", n)
	}
	p.press("tab", "enter")
	p.press("p") // the whole project
	if len(p.a.plan.Drop) != 2 {
		t.Fatalf("p picked %d things\n%s", len(p.a.plan.Drop), p.screen())
	}
	p.press("t", "y")
	p.until("the clean up", func() bool { return p.a.phase == freed })
	if exists(next) || len(p.a.sides[builds].lanes) != 0 || p.a.sides[builds].all != 0 {
		t.Errorf("builds still shows %s", formatSize(p.a.sides[builds].all))
	}
}

// The quick way to read a folder has to agree with asking about every file.
func TestMeasureTree(t *testing.T) {
	dir := t.TempDir()
	for i := range 3000 { // more than fits in one answer
		write(t, fmt.Sprintf("%s/many/%d-%s", dir, i, strings.Repeat("n", i%200)), strings.Repeat("x", i))
	}
	write(t, dir+"/деп/ελ/深い/🙂 name", strings.Repeat("x", 1e6))
	write(t, dir+"/empty", "")
	os.MkdirAll(dir+"/no/files/here", 0o755)
	os.Symlink("/", dir+"/link-to-everything")
	os.Symlink(dir+"/gone", dir+"/broken")
	write(t, dir+"/one", strings.Repeat("x", 9e5))
	os.Link(dir+"/one", dir+"/two")
	os.Link(dir+"/one", dir+"/many/three")
	last := time.Now().Add(3 * day).Truncate(time.Second)
	if err := os.Chtimes(dir+"/деп/ελ/深い/🙂 name", last, last); err != nil {
		t.Fatal(err)
	}
	var want, files int64
	if err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		want += diskSize(fi)
		files++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := &work{}
	size, newest := measureTree(dir, 1<<30, w)
	if size != want || !newest.Equal(last) || w.files.Load() != files-1 {
		t.Errorf("%d bytes, %v, %d files; want %d, %v, %d", size, newest, w.files.Load(), want, last, files-1)
	}
	if _, newest = measureTree(dir, 2, nil); newest.Equal(last) {
		t.Error("it looked deeper for dates than asked")
	}
	if size, _ := measureTree(dir+"/link-to-everything", 2, nil); size > 1e6 {
		t.Error("it followed a link")
	}
}

// half puts a tab in the middle of being read.
func half(a *app, stores []*Store) {
	a.phase, a.projects, a.lanes, a.all, a.read = scanning, 7, nil, 0, map[string]bool{}
	a.scans, a.last, a.where = stores, map[string]int64{}, "~/包/a/long/folder/name/that/goes/on/and/on/and/on/and/on/for/ever"
	a.loaded.jump(0)
	for i, s := range stores {
		s.work = &work{}
		s.work.expect(4)
		s.work.finish()
		if i%2 == 0 {
			a.event(storeMsg{a.kind, s.Name, newLane(s.Lang, []*Store{s}, now, nil)})
		}
	}
}

func TestProgress(t *testing.T) {
	a := newApp(conf(map[string]string{}, ""))
	a.w, a.h, a.side = 120, 40, a.sides[cleanup]
	var stores []*Store
	for _, g := range []string{"agents", "docker", "xcode", "apps"} {
		s := store(g, 0, &Entry{Name: g, Size: 1e9, LastUsed: ago(3)})
		s.cleanup = true
		stores = append(stores, s)
	}
	half(a, stores) // two done, and a quarter of the others
	near := func(got, want float64) bool { return math.Abs(got-want) < .01 }
	if got := a.share(stores, nil); !near(got, .62) {
		t.Errorf("without an earlier scan it's at %.2f", got)
	}
	last := map[string]int64{stores[0].Name: 1000, stores[1].Name: 100000, stores[2].Name: 1000, stores[3].Name: 10}
	stores[1].work.read("/x", 50000)
	if got := a.share(stores, last); !near(got, .52) {
		t.Errorf("halfway through the one that takes long, it's at %.2f", got)
	}
	stores[1].work.read("/x", 900000) // much more than the last time
	if got := a.share(stores, last); got >= .99 {
		t.Errorf("it isn't done, but says %.3f", got)
	}
	was := 0.0
	for range 100 {
		a.advance(.05)
		if a.loaded.at < was-1e-9 {
			t.Fatal("the bar went back")
		}
		was = a.loaded.at
	}
	screen := []string{}
	for _, l := range strings.Split((&pilot{a: a}).screen(), "\n") {
		screen = append(screen, strings.Join(strings.Fields(l), " "))
	}
	all := strings.Join(screen, "\n")
	for _, want := range []string{"62%", "agents 1 GB", "docker ━", "✓", "reading", "Reading /x"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	for _, s := range stores {
		a.read[s.Name] = true
	}
	if got := a.share(stores, last); got != 1 {
		t.Errorf("done, but at %.3f", got)
	}
}

// The scan has git look into the same folders that it checks for programs.
func TestOwnGitIsNotAProgramInUse(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	for _, c := range []struct {
		cmd   *exec.Cmd
		inUse bool
	}{{exec.Command("git", "cat-file", "--batch"), false}, {exec.Command("sleep", "60"), true}} {
		c.cmd.Dir = dir
		in, err := c.cmd.StdinPipe() // git waits for it
		if err != nil {
			t.Fatal(err)
		}
		if err := c.cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if err := c.cmd.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("%v isn't running: %v", c.cmd.Args, err)
		}
		refreshOpen()
		if by, known := openIn(dir); !known || (by != "") != c.inUse {
			t.Errorf("%v: %q, %v", c.cmd.Args, by, known)
		}
		in.Close()
		c.cmd.Process.Kill()
		c.cmd.Wait()
	}
}

// Terminals can't keep up when most of the screen changes in every frame.
func TestLittleIsRedrawn(t *testing.T) {
	a := newApp(conf(map[string]string{}, ""))
	a.w, a.h = 150, 45
	for k, langs := range [][]string{{"node", "go", "rust", "python"}, {"rust", "go", "swift"}, {"agents", "xcode", "apps"}} {
		var stores []*Store
		for i, lang := range langs {
			s := store(lang, 0)
			s.cleanup = kind(k) == cleanup
			for j := range 200 {
				s.Entries = append(s.Entries, &Entry{Store: s, Name: fmt.Sprint(j), Size: int64(1+j*7%50) * 1e6 * int64(9-2*i), LastUsed: ago(float64(j) * .3)})
			}
			stores = append(stores, s)
		}
		a.on(kind(k), func() { a.phase = ready; a.hang(newPicture(stores, rank(stores, 0, now), now)) })
	}
	settle := func() {
		for range 300 {
			a.advance(1. / 60)
		}
	}
	settle()
	for _, k := range []string{"tab", "tab", "shift+tab", "enter", "esc"} {
		last := a.draw()
		a.key(k)
		most, all, frames := 0, 0, 0
		for moving := true; moving && frames < 200; frames++ {
			moving = a.advance(1. / 60)
			s, n := a.draw(), 0
			for i := range s.cells {
				if s.cells[i] != last.cells[i] {
					n++
				}
			}
			most, all, last = max(most, n), all+n, s
		}
		if t.Logf("%s: %d frames, at most %d of %d characters in one, %d in all", k, frames, most, a.w*a.h, all); most > a.w*a.h*22/100 || frames > 60 {
			t.Errorf("%s redraws too much, or goes on for too long", k)
		}
		settle()
	}
}
