package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A buildTool is something that makes a folder of build output inside a
// project, and makes it again when it's missing.
type buildTool struct {
	lang, dir string
	beside    []string       // one of these files is next to it
	inside    []string       // and one of these is in it, where the name alone says too little
	uses      *regexp.Regexp // programs that need it while they run
}

var (
	cargoRuns  = regexp.MustCompile(`(^|/)(cargo|rustc)( |$)`)
	gradleRuns = regexp.MustCompile(`GradleWrapperMain|GradleMain|gradle-launcher`)
	mavenRuns  = regexp.MustCompile(`plexus\.classworlds|(^|/)mvnd?( |$)`)
	swiftRuns  = regexp.MustCompile(`swift-(build|test|run|package)`)
)

var buildTools = []buildTool{
	{"rust", "target", []string{"Cargo.toml"}, []string{"CACHEDIR.TAG", ".rustc_info.json"}, cargoRuns},
	{"java", "target", []string{"pom.xml"}, []string{"classes", "maven-status", "maven-archiver"}, mavenRuns},
	{"java", "build", []string{"build.gradle", "build.gradle.kts"}, []string{"tmp", "intermediates", "classes", "generated", "kotlin", "reports"}, gradleRuns},
	{"java", ".gradle", []string{"settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts"}, nil, gradleRuns},
	{"swift", ".build", []string{"Package.swift"}, nil, swiftRuns},
	{"node", ".next", []string{"package.json"}, nil, regexp.MustCompile(`\bnext\b`)},
	{"node", ".nuxt", []string{"package.json"}, nil, regexp.MustCompile(`\bnuxt`)},
	{"node", ".svelte-kit", []string{"package.json"}, nil, regexp.MustCompile(`\b(vite|svelte-kit)\b`)},
	{"node", ".turbo", []string{"package.json"}, nil, regexp.MustCompile(`\bturbo\b`)},
	{"node", ".parcel-cache", []string{"package.json"}, nil, regexp.MustCompile(`\bparcel\b`)},
	{"node", ".angular", []string{"package.json"}, nil, regexp.MustCompile(`\bng\b`)},
}

// aside is where a build folder goes while it's deleted: next to it, so that
// moving it there is one step. One left by a trim that was cut short is found
// by the next scan.
func aside(lang string) string { return ".cachecap-trash-" + lang }

// output is a folder that may be build output.
type output struct {
	tool   *buildTool // nil for what a trim left behind
	lang   string
	path   string
	top    string // the project, or the checkout it's in
	git    bool
	active time.Time // when the project was last worked on
}

// outputsIn picks the build folders out of a project folder's entries.
func outputsIn(dir string, entries []os.DirEntry) []output {
	var out []output
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if lang, ok := strings.CutPrefix(e.Name(), aside("")); ok {
			out = append(out, output{lang: lang, path: filepath.Join(dir, e.Name())})
			continue
		}
		for i := range buildTools {
			t := &buildTools[i]
			if e.Name() == t.dir && slices.ContainsFunc(entries, func(f os.DirEntry) bool { return !f.IsDir() && slices.Contains(t.beside, f.Name()) }) {
				out = append(out, output{tool: t, lang: t.lang, path: filepath.Join(dir, t.dir)})
				break
			}
		}
	}
	return out
}

// replaceable reports whether a folder is build output and nothing else: it
// looks like what the tool makes, and in a repository git ignores all of it.
// It's asked again right before deleting.
func (o output) replaceable() bool {
	if fi, err := os.Lstat(o.path); err != nil || !fi.IsDir() {
		return false
	}
	if o.tool == nil {
		return true
	}
	dir := filepath.Dir(o.path)
	exists := func(in string) func(string) bool {
		return func(name string) bool { _, err := os.Lstat(filepath.Join(in, name)); return err == nil }
	}
	if !slices.ContainsFunc(o.tool.beside, exists(dir)) || o.tool.inside != nil && !slices.ContainsFunc(o.tool.inside, exists(o.path)) {
		return false
	}
	if !o.git {
		return true
	}
	git := func(args ...string) ([]byte, error) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		return cmd.Output()
	}
	if _, err := git("check-ignore", "-q", "--", o.tool.dir); err != nil {
		return false
	}
	tracked, err := git("ls-files", "--", o.tool.dir)
	return err == nil && len(tracked) == 0
}

// busy reports whether a program is using the folder: one that was started from
// it, or its build tool at work in the same project.
func (o output) busy() bool {
	if o.tool == nil {
		return false
	}
	// Programs are listed by their real folders, whichever way we got here.
	path, top := realPath(o.path), realPath(o.top)
	for _, p := range processes() {
		if strings.Contains(p.command, o.path+"/") || strings.Contains(p.command, path+"/") {
			return true
		}
		program, _, _ := strings.Cut(p.command, " ")
		started := !filepath.IsAbs(program) && strings.Contains(program, o.tool.dir+"/") // ./target/debug/server
		if !started && !o.tool.uses.MatchString(p.command) {
			continue
		}
		dir, known := workingDir(p.pid)
		if !known || dir == top || strings.HasPrefix(dir, top+"/") {
			return true
		}
	}
	return false
}

func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

// scanProjectBuilds measures the build folders inside projects.
func scanProjectBuilds(s *Store, u *Usage) ([]*Entry, int64, error) {
	var mine []output
	for _, o := range u.Outputs {
		if o.lang == s.Lang {
			mine = append(mine, o)
		}
	}
	entries := make([]*Entry, len(mine))
	each(slices.Collect(func(yield func(int) bool) {
		for i := range mine {
			if !yield(i) {
				return
			}
		}
	}), func(i int) {
		o := mine[i]
		if !o.replaceable() {
			return
		}
		size, used := treeSize(o.path)
		if size < 1e6 {
			return // not worth a build
		}
		e := &Entry{Name: strings.Replace(o.path, home(), "~", 1), Size: size, LastUsed: used, Paths: []string{o.path}}
		if o.tool == nil {
			e.Name, e.LastUsed, e.Orphan = "left by a trim that was stopped", time.Time{}, true
		} else {
			e.Refs = []time.Time{o.active}
		}
		if o.busy() {
			e.LastUsed = time.Now()
		}
		e.remove = func() error {
			if _, now := treeSize(o.path); now.After(used) || !o.replaceable() || o.busy() {
				return errLocked
			}
			if o.tool == nil {
				return removeAll(o.path)
			}
			trash := filepath.Join(filepath.Dir(o.path), aside(o.lang))
			defer os.Remove(trash) // only when it's empty
			return discard(o.path, trash)
		}
		entries[i] = e
	})
	return slices.DeleteFunc(entries, func(e *Entry) bool { return e == nil }), 0, nil
}
