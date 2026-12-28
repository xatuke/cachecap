package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// home1 is a home folder with no caches, only what the test puts in ~/work.
func home1(t *testing.T) string {
	goCache(t, 0)
	return filepath.Join(os.Getenv("HOME"), "work")
}

// build makes a project with a build folder of 2 MB, last built some days ago.
func build(t *testing.T, project, beside, dir, inside string, days float64) string {
	write(t, filepath.Join(project, beside), "x")
	made := filepath.Join(project, dir)
	write(t, filepath.Join(made, inside), "x")
	write(t, filepath.Join(made, "out"), strings.Repeat("x", 2e6))
	then := time.Now().Add(-time.Duration(days * float64(day)))
	_ = filepath.WalkDir(project, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, then, then) })
	return made
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func projectBuilds() []*Store {
	return loadStores(scanProjects([]string{"~"}, false), nil)
}

func names(stores []*Store) []string {
	var out []string
	for _, s := range stores {
		if s.inProjects {
			for _, e := range s.Entries {
				out = append(out, strings.TrimPrefix(e.Name, "~/work/"))
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestOnlyBuildOutputInProjectsCounts(t *testing.T) {
	w := home1(t)
	build(t, w+"/rust", "Cargo.toml", "target", "CACHEDIR.TAG", 5)
	build(t, w+"/phone/app", "build.gradle.kts", "build", "intermediates/x", 5)
	build(t, w+"/site", "package.json", ".next", "BUILD_ID", 5)
	build(t, w+"/ignored", "Cargo.toml", "target", "CACHEDIR.TAG", 5)
	write(t, w+"/ignored/.gitignore", "/target\n")
	git(t, w+"/ignored", "init", "-q")

	// None of these may ever be deleted.
	build(t, w+"/not-cargos", "Cargo.toml", "target", "my-notes.txt", 5)
	build(t, w+"/no-tool", "readme.txt", "build", "classes/x", 5)
	build(t, w+"/own-build", "build.gradle", "build", "keep.txt", 5)
	build(t, w+"/not-ignored", "Cargo.toml", "target", "CACHEDIR.TAG", 5)
	git(t, w+"/not-ignored", "init", "-q")
	build(t, w+"/committed", "Cargo.toml", "target", "CACHEDIR.TAG", 5)
	git(t, w+"/committed", "init", "-q")
	git(t, w+"/committed", "add", "-f", "target/out")
	git(t, w+"/committed", "commit", "-qm", "x")
	write(t, w+"/committed/.gitignore", "/target\n")
	elsewhere := build(t, w+"/elsewhere", "readme.txt", "precious", "CACHEDIR.TAG", 5)
	write(t, w+"/linked/Cargo.toml", "x")
	if err := os.Symlink(elsewhere, w+"/linked/target"); err != nil {
		t.Fatal(err)
	}
	build(t, w+"/node", "package.json", "node_modules", "x", 5)
	build(t, w+"/node", "package.json", "dist", "x", 5)

	want := []string{"ignored/target", "phone/app/build", "rust/target", "site/.next"}
	if got := names(projectBuilds()); !slices.Equal(got, want) {
		t.Errorf("build folders are\n%v, want\n%v", got, want)
	}
}

func TestTrimInsideProjects(t *testing.T) {
	// Reached through a link, while the system names programs' real folders.
	home1(t)
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(os.Getenv("HOME"), link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", link)
	w := filepath.Join(link, "work")
	old := build(t, w+"/old", "Cargo.toml", "target", "CACHEDIR.TAG", 90)
	changed := build(t, w+"/changed", "Cargo.toml", "target", "CACHEDIR.TAG", 80)
	kept := build(t, w+"/kept", "Cargo.toml", "target", "CACHEDIR.TAG", 70)
	used := build(t, w+"/used", "Cargo.toml", "target", "CACHEDIR.TAG", 60)
	today := build(t, w+"/today", "Cargo.toml", "target", "CACHEDIR.TAG", .1)
	write(t, w+"/stopped/"+aside("rust")+"/1/x/out", strings.Repeat("x", 2e6))

	// A server started from its build folder, by a path that doesn't say which.
	if err := os.MkdirAll(used+"/debug/bin", 0o755); err != nil {
		t.Fatal(err)
	}
	program, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(program, used+"/debug/bin/server"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"/debug/bin", "/debug", ""} { // only the server may protect it
		then := time.Now().Add(-60 * day)
		os.Chtimes(used+dir, then, then)
	}
	server := standIn(t, w+"/used", "./target/debug/bin/server")
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Process.Kill()

	started := time.Now()
	stores := projectBuilds()
	c := defaultConfig()
	c.Builds["rust"] = "1KB"
	p := makePlan(stores, c, started)
	write(t, changed+"/new", "built after the scan")
	kindOf := map[string]bool{}
	for _, e := range p.Drop {
		kindOf[e.Name] = true
	}
	if kindOf["~/work/used/target"] || kindOf["~/work/today/target"] || len(p.Drop) != 4 {
		t.Errorf("the plan is %v", kindOf)
	}
	write(t, w+"/kept/.git/HEAD", "x") // no longer sure what this is
	for i := range p.Drop {
		if o := p.Drop[i]; o.Name == "~/work/kept/target" {
			os.Remove(w + "/kept/Cargo.toml")
		}
	}
	r := p.apply(started, false, nil)
	for path, want := range map[string]bool{old: false, changed: true, kept: true, used: true, today: true, w + "/old/Cargo.toml": true, w + "/stopped/" + aside("rust"): false, w + "/old/" + aside("rust"): false} {
		if _, err := os.Lstat(path); (err == nil) != want {
			t.Errorf("%s: there is %v, want %v", path, err == nil, want)
		}
	}
	if r.Count != 2 || len(r.Errors) > 0 || r.Skipped["~/work/changed/target"] == "" {
		t.Errorf("deleted %d, skipped %v, errors %v", r.Count, r.Skipped, r.Errors)
	}
}

func TestTabsAreSeparate(t *testing.T) {
	w := home1(t)
	target := build(t, w+"/old", "Cargo.toml", "target", "CACHEDIR.TAG", 90)
	crate := filepath.Join(os.Getenv("HOME"), ".cargo/registry/cache/x/dep-1.0.0.crate")
	write(t, crate, strings.Repeat("x", 3e6))
	os.Chtimes(crate, time.Now().Add(-90*day), time.Now().Add(-90*day))

	p := fly(t, newApp(defaultConfig()))
	p.until("the scan", func() bool { return p.a.phase == ready && p.a.forecast != nil })
	if p.a.kind != builds || p.a.all < 2e6 || p.a.other().all < 3e6 {
		t.Fatalf("builds are %d, downloads %d", p.a.all, p.a.other().all)
	}
	p.press("1", "m", "b", "enter")
	p.press("shift+tab")
	if s := p.screen(); p.a.kind != downloads || p.a.total.drop != 0 || !strings.Contains(s, "No limits yet") {
		t.Errorf("a limit on builds changed downloads:\n%s", s)
	}
	p.until("the page", func() bool { return p.a.leaving == nil })
	p.press("tab", "t")
	if s := p.screen(); !strings.Contains(s, "of builds?") {
		t.Errorf("it doesn't ask about builds:\n%s", s)
	}
	p.press("y")
	p.until("the trim", func() bool { return p.a.phase == freed && p.a.forecast != nil })
	if _, err := os.Stat(target); err == nil {
		t.Error("the build is still there")
	}
	if _, err := os.Stat(crate); err != nil {
		t.Error("a trim of builds deleted a download")
	}
	if s, _ := loadConfig(); s.Builds.of("rust") != 1e6 || len(s.Downloads) != 0 {
		t.Errorf("saved %+v", s)
	}
}
