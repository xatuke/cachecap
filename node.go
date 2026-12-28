package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Installed packages and the caches of web frameworks, project by project.

// lockfiles say which package manager fills node_modules again, exactly.
var lockfiles = []struct{ name, back string }{
	{"package-lock.json", "npm ci"}, {"npm-shrinkwrap.json", "npm ci"}, {"pnpm-lock.yaml", "pnpm install"},
	{"yarn.lock", "yarn install"}, {"bun.lock", "bun install"}, {"bun.lockb", "bun install"},
}

// installMarks are what package managers leave in a node_modules they made. One
// that came with an app has none of these, and nothing would bring it back.
var installMarks = []string{".package-lock.json", ".yarn-integrity", ".yarn-state.yml", ".modules.yaml", ".pnpm", ".bun", ".bin"}

var frameworks = map[string]string{".next": "Next.js", ".nuxt": "Nuxt", ".svelte-kit": "SvelteKit", ".turbo": "Turborepo", ".parcel-cache": "Parcel", ".angular": "Angular"}

func exists(parts ...string) bool {
	_, err := os.Lstat(filepath.Join(parts...))
	return err == nil
}

// installed reports whether a package manager made this folder, for a project
// that still says what it needs.
func (o output) installed() bool {
	fi, err := os.Lstat(o.path)
	return err == nil && fi.IsDir() && exists(filepath.Dir(o.path), "package.json") &&
		slices.ContainsFunc(installMarks, func(name string) bool { return exists(o.path, name) })
}

// committed reports whether git keeps some of the folder.
func (o output) committed() bool {
	if !o.git {
		return false
	}
	out, err := gitIn(filepath.Dir(o.path), "ls-files", "--", filepath.Base(o.path))
	return err != nil || len(out) > 0
}

// back is the command that installs it again. Without a lockfile there's none
// that gives the same versions.
func (o output) back() string {
	for dir := filepath.Dir(o.path); ; dir = filepath.Dir(dir) {
		for _, l := range lockfiles {
			if exists(dir, l.name) {
				return l.back
			}
		}
		if dir == filepath.Dir(dir) || dir == home() || o.git && dir == o.top {
			return ""
		}
	}
}

var (
	nodeRuns = regexp.MustCompile(`^(node|bun|deno|npm|pnpm|yarn|next-server|esbuild|turbo)$`)
	// These run a package of their own that happened to be started there, such
	// as an agent's tools.
	elsewhere = regexp.MustCompile(`/_npx/|(^|/| )(npm (exec|x)|npx|bunx|pnpm dlx|yarn dlx)( |$)`)
)

// runs names a program that has the packages in use: started from them, or a
// JavaScript program at work in the project.
func (o output) runs() string {
	path, dir := realPath(o.path), realPath(filepath.Dir(o.path))
	for _, p := range processes() {
		if strings.Contains(p.command, o.path+"/") || strings.Contains(p.command, path+"/") {
			return "a program from it is running"
		}
		first, _, _ := strings.Cut(p.command, " ")
		name := filepath.Base(first)
		if !nodeRuns.MatchString(name) || elsewhere.MatchString(p.command) {
			continue
		}
		at, known := workingDir(p.pid)
		if !known {
			return "can't tell where " + name + " is running"
		}
		if at == dir || strings.HasPrefix(at, dir+"/") {
			return name + " is running in the project"
		}
	}
	return ""
}

// label names the project a folder is in, and the folder from there.
func (o output) label() (project, name string) {
	rel, err := filepath.Rel(o.top, o.path)
	if err != nil {
		rel = filepath.Base(o.path)
	}
	return filepath.Base(o.top), rel
}

func scanModules(s *Store, u *Usage) ([]*Entry, int64, error) {
	found := make([]thing, len(u.Modules))
	s.each(len(found), func(i int) {
		o := u.Modules[i]
		if !o.installed() {
			return
		}
		size, used := s.allOf(o.path)
		t := thing{size: size, used: latest(used, o.active), path: o.path}
		t.project, t.name = o.label()
		t.tag = t.project
		for _, v := range u.agentWork() {
			if v.dir == o.top || strings.HasPrefix(v.dir, o.top+"/") {
				t.used = latest(t.used, v.last)
			}
		}
		t.check = func() string {
			if !o.installed() {
				return "it isn't what it was"
			}
			if o.committed() {
				return "it's committed to git"
			}
			return o.runs()
		}
		if back := o.back(); back == "" {
			t.loses = "its exact versions, as there's no lockfile"
		} else if t.note = "back with: " + back; time.Since(t.used) < s.keep {
			t.loses = "an install you used " + formatAge(time.Since(t.used)) + " ago"
		}
		found[i] = t
	})
	return s.entries(found, 1e6), 0, nil
}

func scanFrameworks(s *Store, u *Usage) ([]*Entry, int64, error) {
	var mine []output
	for _, o := range u.Outputs {
		if o.tool != nil && o.lang == "node" || o.lang == "cleanup" {
			mine = append(mine, o)
		}
	}
	found := make([]thing, len(mine))
	s.each(len(found), func(i int) {
		o := mine[i]
		if o.tool == nil { // left by a clean up that was stopped
			found[i], _ = leftBehind(filepath.Dir(o.path))
			return
		}
		if !o.replaceable() {
			return
		}
		size, used := s.allOf(o.path)
		t := thing{size: size, used: used, path: o.path, note: frameworks[o.tool.dir] + " makes it again"}
		t.project, t.name = o.label()
		t.tag = strings.TrimSpace(t.project + " " + o.tool.dir)
		t.check = func() string {
			if !o.replaceable() {
				return "it isn't what it was"
			}
			if o.busy() {
				return frameworks[o.tool.dir] + " is running"
			}
			return ""
		}
		if time.Since(used) < s.keep {
			t.loses = "a build from " + formatAge(time.Since(used)) + " ago"
		}
		found[i] = t
	})
	return s.entries(found, 1e6), 0, nil
}

// apart keeps packages inside an agent's checkout from counting twice. When the
// checkout can go, they're part of it; when it can't, they can go by themselves.
func apart(stores []*Store) {
	var checkouts []*Entry
	for _, s := range stores {
		if s.Lang == "agents" {
			checkouts = append(checkouts, s.Entries...)
		}
	}
	for _, s := range stores {
		if s.Lang != "node_modules" {
			continue
		}
		s.Entries = slices.DeleteFunc(s.Entries, func(e *Entry) bool {
			folder := realPath(e.Folder)
			for _, c := range checkouts {
				if c.Folder == "" || !strings.HasPrefix(folder, realPath(c.Folder)+"/") {
					continue
				}
				if c.Held == "" {
					return true
				}
				c.Size = max(c.Size-e.Size, 0)
				return false
			}
			return false
		})
	}
}
