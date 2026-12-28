package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func ago(days float64) time.Time { return now.Add(-time.Duration(days * 24 * float64(time.Hour))) }

func dropped(p Plan) []string {
	var names []string
	for _, e := range p.Drop {
		names = append(names, e.Name)
	}
	return names
}

func store(lang string, other int64, entries ...*Entry) *Store {
	s := &Store{Name: lang, Lang: lang, Entries: entries, Other: other}
	for _, e := range entries {
		e.Store = s
	}
	return s
}

func conf(limits map[string]string, total string) Config {
	c := Config{Downloads: Limits{}, Builds: Limits{}, KeepRecent: "24h"}
	maps.Copy(c.Downloads, limits)
	if total != "" {
		c.Downloads["total"] = total
	}
	return c
}

func TestPlanKeepsWhatProjectsUse(t *testing.T) {
	s := store("node", 0,
		&Entry{Name: "tried-once", Size: 100, LastUsed: ago(3)},
		&Entry{Name: "shared", Size: 100, LastUsed: ago(90), Refs: []time.Time{ago(1), ago(2), ago(5)}},
		&Entry{Name: "old-project", Size: 100, LastUsed: ago(200), Refs: []time.Time{ago(200)}},
		&Entry{Name: "one-project", Size: 100, LastUsed: ago(60), Refs: []time.Time{ago(2)}},
	)
	got := dropped(makePlan([]*Store{s}, conf(map[string]string{"node": "200B"}, ""), now))
	if want := []string{"old-project", "tried-once"}; !slices.Equal(got, want) {
		t.Errorf("dropped %v, want %v", got, want)
	}
}

func TestPlanLeavesUnlimitedLanguagesAlone(t *testing.T) {
	s := store("go", 0, &Entry{Name: "x", Size: 1e12, LastUsed: ago(400)})
	if p := makePlan([]*Store{s}, conf(map[string]string{"node": "1B"}, ""), now); len(p.Drop) != 0 {
		t.Errorf("dropped %v from a language with no limit", dropped(p))
	}
}

func TestPlanNeverDropsRecentAndSaysSo(t *testing.T) {
	s := store("go", 50, &Entry{Name: "fresh", Size: 100, LastUsed: ago(0.5)}, &Entry{Name: "stale", Size: 100, LastUsed: ago(2)})
	p := makePlan([]*Store{s}, conf(map[string]string{"go": "100B"}, ""), now)
	if got := dropped(p); !slices.Equal(got, []string{"stale"}) || p.Over["go"] != 50 {
		t.Errorf("dropped %v, over by %d; want [stale], 50", got, p.Over["go"])
	}
}

func TestPlanTotalComesAfterLanguageLimits(t *testing.T) {
	stores := []*Store{
		store("go", 0, &Entry{Name: "go-old", Size: 100, LastUsed: ago(50)}, &Entry{Name: "go-new", Size: 100, LastUsed: ago(2)}),
		store("node", 0, &Entry{Name: "node-old", Size: 100, LastUsed: ago(40)}, &Entry{Name: "node-new", Size: 100, LastUsed: ago(3)}),
	}
	got := dropped(makePlan(stores, conf(map[string]string{"go": "100B"}, "200B"), now))
	if want := []string{"go-old", "node-old"}; !slices.Equal(got, want) {
		t.Errorf("dropped %v, want %v", got, want)
	}
}

func TestOrphanGoesFirst(t *testing.T) {
	s := store("swift", 0, &Entry{Name: "gone", Size: 10, LastUsed: ago(2), Orphan: true}, &Entry{Name: "kept", Size: 10, LastUsed: ago(300)})
	if got := dropped(makePlan([]*Store{s}, conf(map[string]string{"swift": "10B"}, ""), now)); !slices.Equal(got, []string{"gone"}) {
		t.Errorf("dropped %v", got)
	}
}

func TestDeleteStaysInsideTheCache(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "precious")
	write(t, outside, "x")
	for _, p := range []string{outside, root, filepath.Join(root, "..", filepath.Base(filepath.Dir(outside)), "precious")} {
		e := &Entry{Store: &Store{Root: root}, Paths: []string{p}}
		if done, err := e.delete(filepath.Join(root, "trash"), time.Now()); done || err == nil {
			t.Errorf("deleting %s: done=%v err=%v, want a refusal", p, done, err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("a file outside the cache was deleted")
	}
}

func TestDeleteSkipsWhatWasJustUsedAndDoesNotFollowLinks(t *testing.T) {
	root := t.TempDir()
	s := &Store{Root: root}
	used := filepath.Join(root, "used")
	write(t, used, "x")
	if done, err := (&Entry{Store: s, Paths: []string{used}}).delete(trashDir(s), time.Now().Add(-time.Hour)); done || err != nil {
		t.Errorf("done=%v err=%v; a file used after the scan must stay", done, err)
	}
	target := filepath.Join(t.TempDir(), "real")
	write(t, filepath.Join(target, "f"), "x")
	pkg := filepath.Join(root, "pkg@v1") // read-only, as Go makes them
	write(t, filepath.Join(pkg, "sub", "f"), "x")
	if err := os.Symlink(target, filepath.Join(pkg, "link")); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(pkg, "sub"), 0o555)
	os.Chmod(pkg, 0o555)
	if done, err := (&Entry{Store: s, Paths: []string{pkg}}).delete(trashDir(s), time.Now().Add(time.Hour)); !done || err != nil {
		t.Errorf("read-only folder: done=%v err=%v", done, err)
	}
	if _, err := os.Stat(filepath.Join(target, "f")); err != nil {
		t.Error("deleting followed a link out of the cache")
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLockfiles(t *testing.T) {
	for _, c := range []struct{ file, text, want string }{
		{"package-lock.json", `{"packages":{"":{"version":"1.0.0"},"node_modules/a":{"version":"1.2.3"},"node_modules/a/node_modules/@s/b":{"version":"2.0.0"},"node_modules/al":{"name":"real","version":"3.0.0"}}}`, "@s/b@2.0.0 a@1.2.3 real@3.0.0"},
		{"package-lock.json", `{"dependencies":{"a":{"version":"1.0.0","dependencies":{"b":{"version":"2.0.0"}}}}}`, "a@1.0.0 b@2.0.0"},
		{"pnpm-lock.yaml", "packages:\n\n  '@s/b@2.0.0':\n    resolution: {}\n  a@1.2.3(react@19.0.0):\n    x: y\n  /old@4.5.6:\n    x: y\n", "@s/b@2.0.0 a@1.2.3 old@4.5.6"},
		{"yarn.lock", "\"@s/b@^2\":\n  version \"2.0.0\"\n  resolved \"https://registry.yarnpkg.com/@s/b/-/b-2.0.0.tgz#abc\"\n\na@1:\n  version \"1.2.3\"\n  resolved \"https://registry.yarnpkg.com/a/-/a-1.2.3.tgz#d\"\n", "@s/b@2.0.0 a@1.2.3"},
		{"bun.lock", "{\n  \"packages\": {\n    \"@s/b\": [\"@s/b@2.0.0\", \"\", {}, \"sha512\"],\n    \"a\": [\"a@1.2.3\", \"\"],\n  }\n}", "@s/b@2.0.0 a@1.2.3"},
		{"go.sum", "github.com/a/b v1.0.0 h1:x=\ngithub.com/a/b v1.0.0/go.mod h1:y=\ngithub.com/c/d v2.0.0/go.mod h1:z=\n", "github.com/a/b@v1.0.0"},
		{"go.mod", "module x\n\ngo 1.25.0\n\ntoolchain go1.27.3\n", "golang.org/toolchain 1.25.0 golang.org/toolchain 1.27.3"},
		{"Cargo.lock", "[[package]]\nname = \"serde\"\nversion = \"1.0.1\"\nsource = \"x\"\n", "serde@1.0.1"},
		{"uv.lock", "[[package]]\nname = \"Foo_Bar\"\nversion = \"1.0\"\n", "foo-bar@1.0"},
		{"requirements.txt", "# note\nDjango==5.1 ; python_version > '3'\nuvicorn[standard]>=0.3\n-r other.txt\n", "django@5.1 uvicorn"},
		{"Podfile.lock", "PODS:\n  - A (1.0):\n    - B/Sub (= 2.0)\n  - B/Sub (2.0)\n\nDEPENDENCIES:\n  - A (~> 1.0)\n", "A@1.0 B@2.0 external A external B"},
		{"build.gradle.kts", `implementation("com.squareup.okhttp3:okhttp:4.12.0")`, "com.squareup.okhttp3:okhttp@4.12.0"},
	} {
		_, got := parsers[c.file]([]byte(c.text))
		slices.Sort(got)
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: got %q, want %q", c.file, s, c.want)
		}
	}
}

func TestProjectsCountOncePerRepoAndSurviveUnreadableFolders(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("XDG_STATE_HOME", "")
	lock := `{"packages":{"node_modules/a":{"version":"1.0.0"}}}`
	write(t, filepath.Join(h, "app", ".git", "HEAD"), "ref")
	write(t, filepath.Join(h, "app", "package-lock.json"), lock)
	write(t, filepath.Join(h, "app", ".worktrees", "fix", ".git"), "gitdir: "+h+"/app/.git/worktrees/fix\n")
	write(t, filepath.Join(h, "app", ".worktrees", "fix", "package-lock.json"), lock)
	write(t, filepath.Join(h, "app", "node_modules", "z", "package-lock.json"), lock)
	write(t, filepath.Join(h, "Documents", "site", "package-lock.json"), lock)

	if n := len(scanProjects([]string{"~"}, false).lookup("node", "a", "1.0.0")); n != 2 {
		t.Errorf("a is used by %d repositories, want 2", n)
	}
	// In the background Documents isn't read, but what we knew still counts.
	if n := len(scanProjects([]string{"~"}, true).lookup("node", "a", "1.0.0")); n != 2 {
		t.Errorf("in the background: %d repositories, want 2", n)
	}
	os.RemoveAll(filepath.Join(h, "Documents", "site"))
	if n := len(scanProjects([]string{"~"}, true).lookup("node", "a", "1.0.0")); n != 1 {
		t.Errorf("after deleting a project: %d repositories, want 1", n)
	}
}

func TestConfigRejectsMistakes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, bad := range []string{"[limits]\nnodejs = \"1GB\"", "[downloads]\nnodejs = \"1GB\"", "[builds]\ngo = \"10\"", "totl = \"1GB\"", "keep_recent = \"soon\"", "total = \"-5GB\""} {
		write(t, configPath(), bad)
		if _, err := loadConfig(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	c := defaultConfig()
	c.Downloads["go"], c.Builds["total"] = "10GB", "40GB"
	if err := c.save(); err != nil {
		t.Fatal(err)
	}
	if got, err := loadConfig(); err != nil || got.Downloads.of("go") != 10e9 || got.Builds.of("total") != 40e9 || got.Builds.of("go") != -1 {
		t.Errorf("read back %+v, %v", got, err)
	}
	write(t, configPath(), "total = \"30GB\"\n[limits]\ngo = \"5GB\"") // from before builds had their own
	if got, err := loadConfig(); err != nil || got.Downloads.of("go") != 5e9 || got.Downloads.of("total") != 30e9 || len(got.Builds) != 0 || got.OldTotal != "" {
		t.Errorf("read the old form as %+v, %v", got, err)
	}
}

func TestNames(t *testing.T) {
	for key, want := range map[string]string{
		"make-fetch-happen:request-cache:https://registry.npmjs.org/@s/b/-/b-2.0.0-rc.1.tgz": "@s/b 2.0.0-rc.1",
		"make-fetch-happen:request-cache:https://registry.npmjs.org/a/-/a-1.0.0.tgz":         "a 1.0.0",
		"make-fetch-happen:request-cache:https://registry.npmjs.org/@s%2fb":                  "@s/b ",
	} {
		if n, v := npmPackage(key); n+" "+v != want {
			t.Errorf("%s: got %q", key, n+" "+v)
		}
	}
	for crate, want := range map[string]string{"serde-json-1.0.1": "serde-json 1.0.1", "two-face-0.5.2+bat-0.26.1": "two-face 0.5.2+bat-0.26.1", "x-2-y-0.1.0": "x-2-y 0.1.0"} {
		if n, v := splitCrate(crate); n+" "+v != want {
			t.Errorf("%s: got %q", crate, n+" "+v)
		}
	}
	if got := goUnescape("github.com/!burnt!sushi/toml"); got != "github.com/BurntSushi/toml" {
		t.Error(got)
	}
	for in, want := range map[string]time.Duration{"01:02": 62 * time.Second, "03:00:00": 3 * time.Hour, "2-00:00:01": 48*time.Hour + time.Second} {
		if got := parseElapsed(in); got != want {
			t.Errorf("%s: got %v", in, got)
		}
	}
}
