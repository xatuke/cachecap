package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Project is one folder with a lockfile. Projects are what tell a package you
// rely on from one you tried once: most package managers don't record when a
// cached package was last used, and macOS doesn't reliably keep access times.
type Project struct {
	Repo   string              `json:"repo"`   // worktrees of one repository count once
	Active time.Time           `json:"active"` // last sign of work in it
	Deps   map[string][]string `json:"deps"`   // language -> "name@version", or "name" when not pinned
}

type Usage struct {
	Projects map[string]Project
	Outputs  []output // folders in projects that look like build output
	Modules  []output // and their node_modules
	once     sync.Once
	visits   []visit                         // conversations of agents; see agentWork
	refs     map[string]map[string]time.Time // "language name@version" -> repo -> last activity
}

func newUsage(projects map[string]Project) *Usage {
	u := &Usage{Projects: projects, refs: map[string]map[string]time.Time{}}
	for _, p := range projects {
		for lang, deps := range p.Deps {
			for _, d := range deps {
				k := lang + " " + d
				if u.refs[k] == nil {
					u.refs[k] = map[string]time.Time{}
				}
				if p.Active.After(u.refs[k][p.Repo]) {
					u.refs[k][p.Repo] = p.Active
				}
			}
		}
	}
	return u
}

// lookup returns, per repository that needs the package, when it was last active.
func (u *Usage) lookup(lang, name, version string) []time.Time {
	seen := map[string]time.Time{}
	for _, k := range []string{lang + " " + name + "@" + version, lang + " " + name} {
		for repo, t := range u.refs[k] {
			if t.After(seen[repo]) {
				seen[repo] = t
			}
		}
	}
	var out []time.Time
	for _, t := range seen {
		out = append(out, t)
	}
	return out
}

var parsers = map[string]func([]byte) (string, []string){
	"package-lock.json": parsePackageLock,
	"pnpm-lock.yaml":    parsePnpmLock,
	"yarn.lock":         parseYarnLock,
	"bun.lock":          parseBunLock,
	"go.sum":            parseGoSum,
	"go.mod":            parseGoMod,
	"Cargo.lock":        parseCargoLock,
	"requirements.txt":  parseRequirements,
	"uv.lock":           parsePythonLock,
	"poetry.lock":       parsePythonLock,
	"pyproject.toml":    func([]byte) (string, []string) { return "python", nil }, // see installedPython
	"Podfile.lock":      parsePodfileLock,
	"build.gradle":      parseGradle,
	"build.gradle.kts":  parseGradle,
}

// Folders that hold dependencies or build output, never a project of their own.
var skipDirs = map[string]bool{
	"node_modules": true, "target": true, "vendor": true, "Pods": true, "venv": true,
	"build": true, "dist": true, "__pycache__": true, "DerivedData": true,
}

// Hidden folders are skipped, except where coding agents keep worktrees.
var hiddenOK = map[string]bool{".claude": true, ".codex": true, ".cursor": true, ".worktrees": true}

const maxDepth = 7

// scanProjects finds projects under roots. In the background (scheduled) macOS
// would show a permission prompt for Desktop, Documents and Downloads, so those
// are left alone there and the last scan's findings for them are used.
func scanProjects(roots []string, scheduled bool) *Usage {
	h := home()
	skipPath := map[string]bool{
		filepath.Join(h, "Library"): true, filepath.Join(h, "go", "pkg"): true,
		filepath.Join(h, "Applications"): true, filepath.Join(h, "Pictures"): true,
		filepath.Join(h, "Music"): true, filepath.Join(h, "Movies"): true,
	}
	if scheduled {
		for _, d := range []string{"Desktop", "Documents", "Downloads"} {
			skipPath[filepath.Join(h, d)] = true
		}
	}

	var mu sync.Mutex
	found := map[string]Project{}
	var outputs, modules []output
	var wg sync.WaitGroup
	slots := make(chan struct{}, 32)

	// repo names the repository, which its worktrees share; top is this checkout.
	var walk func(dir, repo, top string, active time.Time, depth int)
	walk = func(dir, repo, top string, active time.Time, depth int) {
		defer wg.Done()
		slots <- struct{}{}
		entries, err := os.ReadDir(dir)
		if err != nil {
			<-slots
			return
		}
		var subdirs []string
		var locks []string
		for _, e := range entries {
			name := e.Name()
			if name == ".git" {
				repo, active = gitInfo(dir)
				top = dir
			}
			if e.IsDir() {
				if skipDirs[name] || (strings.HasPrefix(name, ".") && !hiddenOK[name]) || skipPath[filepath.Join(dir, name)] {
					continue
				}
				subdirs = append(subdirs, name)
			} else if parsers[name] != nil && e.Type().IsRegular() {
				locks = append(locks, name)
			}
		}
		if len(locks) > 0 {
			p := Project{Repo: repo, Active: active, Deps: map[string][]string{}}
			if p.Repo == "" {
				p.Repo = dir
			}
			for _, name := range locks {
				path := filepath.Join(dir, name)
				data, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				lang, deps := parsers[name](data)
				p.Deps[lang] = append(p.Deps[lang], deps...)
				p.Active = latest(p.Active, mtime(path))
			}
			p.Deps["python"] = append(p.Deps["python"], installedPython(dir)...)
			// Installing or building touches these even when no source changes.
			for _, f := range []string{"node_modules/.package-lock.json", "node_modules", "target/debug", "target/release", ".venv", "venv", "Pods/Manifest.lock", ".gradle"} {
				p.Active = latest(p.Active, mtime(filepath.Join(dir, f)))
			}
			mu.Lock()
			found[dir] = p
			mu.Unlock()
		}
		made := outputsIn(dir, entries)
		packages := len(made) // from here on, node_modules
		if slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.IsDir() && e.Name() == "node_modules" }) {
			made = append(made, output{lang: "node_modules", path: filepath.Join(dir, "node_modules")})
		}
		if len(made) > 0 {
			mu.Lock()
			seen := latest(active, found[dir].Active)
			mu.Unlock()
			for i := range made {
				o := &made[i]
				o.top, o.git, o.active = cmp.Or(top, dir), top != "", seen
				if o.tool != nil && seen.IsZero() {
					for _, f := range o.tool.beside {
						o.active = latest(o.active, mtime(filepath.Join(dir, f)))
					}
				}
			}
			mu.Lock()
			outputs = append(outputs, made[:packages]...)
			modules = append(modules, made[packages:]...)
			mu.Unlock()
		}
		<-slots
		if depth >= maxDepth {
			return
		}
		for _, s := range subdirs {
			wg.Add(1)
			go walk(filepath.Join(dir, s), repo, top, active, depth+1)
		}
	}
	for _, r := range roots {
		wg.Add(1)
		go walk(filepath.Clean(expand(r)), "", "", time.Time{}, 0)
	}
	wg.Wait()

	// Keep what an earlier scan knew about folders this one could not read.
	saved := filepath.Join(stateDir(), "projects.json")
	if data, err := os.ReadFile(saved); err == nil {
		var old map[string]Project
		if json.Unmarshal(data, &old) == nil {
			for dir, p := range old {
				if _, ok := found[dir]; ok {
					continue
				}
				if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) && !readable(dir, skipPath) {
					found[dir] = p
				}
			}
		}
	}
	if data, err := json.Marshal(found); err == nil {
		_ = writeFileAtomic(saved, data, 0o600) // only a memory aid; the scan itself is complete
	}
	u := newUsage(found)
	u.Outputs, u.Modules = outputs, modules
	return u
}

func readable(dir string, skipped map[string]bool) bool {
	for d := dir; d != filepath.Dir(d); d = filepath.Dir(d) {
		if skipped[d] {
			return false
		}
	}
	_, err := os.ReadDir(dir)
	return err == nil
}

// gitInfo names the repository a folder belongs to and when it was last worked on.
func gitInfo(dir string) (string, time.Time) {
	git := filepath.Join(dir, ".git")
	repo := dir
	if data, err := os.ReadFile(git); err == nil { // a worktree: .git is a file
		if d, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: "); ok {
			if !filepath.IsAbs(d) {
				d = filepath.Join(dir, d)
			}
			git = d
			if main, _, ok := strings.Cut(d, "/.git/worktrees/"); ok {
				repo = main
			}
		}
	}
	return repo, latest(mtime(filepath.Join(git, "index")), latest(mtime(filepath.Join(git, "HEAD")), mtime(filepath.Join(git, "logs", "HEAD"))))
}

func mtime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// installedPython lists what a project's virtual environment holds. Python
// projects often have no lockfile, and requirements.txt leaves out most of it.
func installedPython(dir string) []string {
	var out []string
	for _, venv := range []string{".venv", "venv"} {
		for _, p := range glob(dir, venv, "lib", "python*", "site-packages", "*.dist-info") {
			name, version, _ := cutLast(strings.TrimSuffix(filepath.Base(p), ".dist-info"), "-")
			out = append(out, pyName(name)+"@"+version)
		}
	}
	return out
}

func parsePackageLock(data []byte) (string, []string) {
	type dep struct {
		Name         string                     `json:"name"`
		Version      string                     `json:"version"`
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}
	var lock struct {
		Packages     map[string]dep             `json:"packages"`
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}
	if json.Unmarshal(data, &lock) != nil {
		return "node", nil
	}
	var out []string
	for path, d := range lock.Packages {
		i := strings.LastIndex(path, "node_modules/")
		if i < 0 || d.Version == "" {
			continue
		}
		name := path[i+len("node_modules/"):]
		if d.Name != "" { // an alias: the real package name is given
			name = d.Name
		}
		out = append(out, name+"@"+d.Version)
	}
	if len(lock.Packages) == 0 { // npm 6 and older nest them
		var old func(map[string]json.RawMessage)
		old = func(deps map[string]json.RawMessage) {
			for name, raw := range deps {
				var d dep
				if json.Unmarshal(raw, &d) == nil && d.Version != "" {
					out = append(out, name+"@"+d.Version)
					old(d.Dependencies)
				}
			}
		}
		old(lock.Dependencies)
	}
	return "node", out
}

func matches(re *regexp.Regexp, data []byte) []string {
	var out []string
	for _, m := range re.FindAllSubmatch(data, -1) {
		s := string(m[1])
		if len(m) > 2 {
			s += "@" + string(m[2])
		}
		out = append(out, s)
	}
	return out
}

var (
	pnpmRE    = regexp.MustCompile(`(?m)^  ['"]?/?((?:@[^/@\s'"]+/)?[^/@\s'"]+)@(\d[^:('"\s]*)`)
	yarnRE    = regexp.MustCompile(`(?m)^  resolved "[^"]*?/((?:@[^/"]+/)?[^/"]+)/-/[^/"]*?-(\d[^/"]*?)\.tgz`)
	bunRE     = regexp.MustCompile(`(?m)^\s+"[^"]+": \["((?:@[^/@"]+/)?[^@"]+)@(\d[^"]*)"`)
	goSumRE   = regexp.MustCompile(`(?m)^(\S+) (v[^\s/]+) h1:`)
	goVerRE   = regexp.MustCompile(`(?m)^(?:go|toolchain) (?:go)?(1\.\d+\.\d+)`)
	lockPkgRE = regexp.MustCompile(`(?m)^\[\[package\]\]\r?\nname = "([^"]+)"\r?\nversion = "([^"]+)"`)
	reqRE     = regexp.MustCompile(`(?m)^\s*([A-Za-z0-9][A-Za-z0-9._-]*)(?:\[[^\]]*\])?\s*(?:==\s*([^\s;#,]+))?`)
	podRE     = regexp.MustCompile(`(?m)^  - "?([^\s"/(]+)(?:/[^\s"(]+)? \(([^)=~<>]+)\)`)
	gradleRE  = regexp.MustCompile(`["']([\w.-]+:[\w.-]+):(\d[\w.+-]*)["']`)
	pyNameRE  = regexp.MustCompile(`[-_.]+`)
)

func parsePnpmLock(data []byte) (string, []string)  { return "node", matches(pnpmRE, data) }
func parseYarnLock(data []byte) (string, []string)  { return "node", matches(yarnRE, data) }
func parseBunLock(data []byte) (string, []string)   { return "node", matches(bunRE, data) }
func parseGoSum(data []byte) (string, []string)     { return "go", matches(goSumRE, data) }
func parseCargoLock(data []byte) (string, []string) { return "rust", matches(lockPkgRE, data) }
func parseGradle(data []byte) (string, []string)    { return "java", matches(gradleRE, data) }

// parsePodfileLock also notes each pod by name alone, as "external name":
// CocoaPods files pods that don't come from its registry under a checksum.
func parsePodfileLock(data []byte) (string, []string) {
	out := matches(podRE, data)
	for _, d := range out[:len(out):len(out)] {
		name, _, _ := strings.Cut(d, "@")
		out = append(out, "external "+name)
	}
	return "swift", out
}

// parseGoMod finds the Go toolchains a project asks for; they live in the
// module cache too, at a few hundred megabytes each.
func parseGoMod(data []byte) (string, []string) {
	var out []string
	for _, v := range matches(goVerRE, data) {
		out = append(out, "golang.org/toolchain "+v)
	}
	return "go", out
}

func parsePythonLock(data []byte) (string, []string) {
	out := matches(lockPkgRE, data)
	for i, d := range out {
		name, version, _ := strings.Cut(d, "@")
		out[i] = pyName(name) + "@" + version
	}
	return "python", out
}

func parseRequirements(data []byte) (string, []string) {
	var out []string
	for _, m := range reqRE.FindAllSubmatch(data, -1) {
		d := pyName(string(m[1]))
		if len(m[2]) > 0 {
			d += "@" + string(m[2])
		}
		out = append(out, d)
	}
	return "python", out
}

// pyName gives the one spelling that Python treats Foo.Bar, foo_bar and foo-bar as.
func pyName(s string) string { return strings.ToLower(pyNameRE.ReplaceAllString(s, "-")) }
