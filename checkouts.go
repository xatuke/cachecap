package main

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// checkout is a second folder of a project: a git worktree, or a repository
// kept next to it under a name that starts the same (shop, shop-login).
type checkout struct {
	dir, main string // main is the project it belongs to
	worktree  bool
	related   bool   // its history isn't the project's: only the name says they belong together
	locked    string // what git was told when it was locked
	agent     string
	last      time.Time // the last conversation in it
}

func gitIn(dir string, args ...string) ([]byte, error) {
	// Nothing here may start a program that the folder's own settings name.
	return runFor(time.Minute, "", "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-C", dir}, args...)...)
}

// gitDir finds the checkout a folder is in, and the repository behind it, which
// its worktrees share.
func gitDir(dir string) (top, common string) {
	for d := dir; d != filepath.Dir(d); d = filepath.Dir(d) {
		git := filepath.Join(d, ".git")
		fi, err := os.Stat(git)
		if err != nil {
			continue
		}
		if fi.IsDir() {
			return d, git
		}
		data, _ := os.ReadFile(git)
		own, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
		if !ok {
			return "", ""
		}
		if !filepath.IsAbs(own) {
			own = filepath.Join(d, own)
		}
		shared, err := os.ReadFile(filepath.Join(own, "commondir"))
		if err != nil {
			return "", "" // a submodule: part of its project
		}
		if common = strings.TrimSpace(string(shared)); !filepath.IsAbs(common) {
			common = filepath.Join(own, common)
		}
		return d, filepath.Clean(common)
	}
	return "", ""
}

// worktreeHomes are where agents put worktrees outside the project.
var worktreeHomes = []string{
	"~/.codex/worktrees/*/*", "~/.cursor/worktrees/*/*", "~/.claude/worktrees/*", "~/.gemini/worktrees/*",
	"~/.local/share/opencode/worktree/*/*", "~/conductor/workspaces/*/*",
}

// agentOf tells whose worktree it is from where it is.
func agentOf(dir string) string {
	for mark, agent := range map[string]string{"/.claude/": "Claude Code", "/.codex/": "Codex", "/.cursor/": "Cursor", "/.gemini/": "Gemini", "/opencode/": "opencode", "/conductor/": "Conductor"} {
		if strings.Contains(dir, mark) {
			return agent
		}
	}
	return ""
}

// findCheckouts lists the worktrees and copies of every project that is known.
func findCheckouts(dirs []string, visits []visit) []checkout {
	for _, v := range visits {
		dirs = append(dirs, v.dir)
	}
	for _, p := range worktreeHomes {
		dirs = append(dirs, glob(expand(p))...)
	}
	repos := map[string]bool{}
	seen := map[string]bool{}
	for _, d := range dirs {
		if !seen[d] {
			seen[d] = true
			if _, common := gitDir(d); filepath.Base(common) == ".git" {
				repos[realPath(common)] = true
			}
		}
	}
	mains := map[string]bool{}
	for common := range repos {
		mains[filepath.Dir(common)] = true
	}
	var out []checkout
	taken := map[string]bool{}
	for common := range repos {
		main := filepath.Dir(common)
		for _, about := range glob(common, "worktrees", "*") {
			data, err := os.ReadFile(filepath.Join(about, "gitdir"))
			dir := filepath.Dir(strings.TrimSpace(string(data)))
			if err != nil || !filepath.IsAbs(dir) || taken[dir] {
				continue
			}
			if _, back := gitDir(dir); realPath(back) != common {
				continue // gone, or something else is there now
			}
			taken[dir] = true
			c := checkout{dir: dir, main: main, worktree: true, agent: agentOf(dir)}
			if why, err := os.ReadFile(filepath.Join(about, "locked")); err == nil {
				c.locked = cmp.Or(strings.TrimSpace(string(why)), "no reason given")
			}
			out = append(out, c)
		}
		entries, _ := os.ReadDir(filepath.Dir(main))
		for _, e := range entries {
			dir := filepath.Join(filepath.Dir(main), e.Name())
			rest, ok := strings.CutPrefix(e.Name(), filepath.Base(main))
			if !ok || rest == "" || !strings.Contains("-_.", rest[:1]) || !e.IsDir() || taken[dir] {
				continue
			}
			// shop-web-login is a copy of shop-web, if there is one, before shop.
			if slices.ContainsFunc(slices.Collect(keysOf(mains)), func(m string) bool {
				return len(m) > len(main) && m != dir && strings.HasPrefix(dir, m) && strings.Contains("-_.", dir[len(m):len(m)+1])
			}) {
				continue
			}
			if top, common := gitDir(dir); top != dir || common != filepath.Join(dir, ".git") {
				continue
			}
			taken[dir] = true
			out = append(out, checkout{dir: dir, main: main, related: !sameProject(dir, main)})
		}
	}
	for i := range out {
		c := &out[i]
		real := realPath(c.dir)
		for _, v := range visits {
			if in := realPath(v.dir); (in == real || strings.HasPrefix(in, real+"/")) && !v.last.Before(c.last) {
				c.last, c.agent = v.last, v.agent
			}
		}
	}
	return out
}

func keysOf(m map[string]bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// sameProject reports whether two clones share their history.
func sameProject(a, b string) bool {
	first, err := gitIn(a, "rev-list", "--max-parents=0", "HEAD")
	if err != nil {
		return false
	}
	for root := range strings.FieldsSeq(string(first)) {
		if _, err := gitIn(b, "cat-file", "-e", root+"^{commit}"); err == nil {
			return true
		}
	}
	return false
}

// regrown are ignored files that come back by themselves or don't matter.
var regrown = map[string]bool{
	"node_modules": true, "target": true, "build": true, "dist": true, "out": true, ".next": true, ".nuxt": true, ".turbo": true, ".svelte-kit": true,
	".parcel-cache": true, ".angular": true, ".cache": true, ".vite": true, ".expo": true, ".venv": true, "venv": true, "__pycache__": true, ".pytest_cache": true, ".mypy_cache": true,
	".ruff_cache": true, ".tox": true, ".gradle": true, ".kotlin": true, ".cxx": true, ".build": true, "DerivedData": true, "Pods": true, "vendor": true, "coverage": true,
	".DS_Store": true, ".idea": true, "xcuserdata": true, "tsconfig.tsbuildinfo": true, "next-env.d.ts": true, ".swiftpm": true, ".eslintcache": true,
}

// look says what would be lost with this checkout: held is work that's nowhere
// else, for which it can't be cleared; loses is what someone may still want.
func (c checkout) look() (held, loses string) {
	if c.locked != "" {
		return "git has it locked: " + c.locked, ""
	}
	status, err := gitIn(c.dir, "status", "--porcelain", "-z", "--ignored")
	if err != nil {
		return "git can't check it: " + err.Error(), ""
	}
	changed := 0
	var ignored []string
	parts := strings.Split(string(status), "\x00")
	for i := 0; i < len(parts); i++ {
		if len(parts[i]) < 4 {
			continue
		}
		code, path := parts[i][:2], strings.TrimSuffix(parts[i][3:], "/")
		if code[0] == 'R' || code[0] == 'C' { // its old name follows
			i++
		}
		if code != "!!" {
			changed++
		} else if !slices.ContainsFunc(strings.Split(path, "/"), func(p string) bool { return regrown[p] }) && !strings.HasSuffix(path, ".log") && !c.inMain(path) {
			ignored = append(ignored, path)
		}
	}
	commits, err := c.onlyHere()
	if err != nil {
		return "git can't check it: " + err.Error(), ""
	}
	var only []string
	if changed > 0 {
		only = append(only, plural(changed, "changed file"))
	}
	if commits > 0 {
		only = append(only, plural(commits, "commit"))
	}
	if !c.worktree {
		if stash, _ := gitIn(c.dir, "stash", "list"); len(stash) > 0 {
			only = append(only, plural(bytes.Count(stash, []byte("\n")), "stash"))
		}
		if len(glob(c.dir, ".git", "worktrees", "*")) > 0 {
			only = append(only, "worktrees of its own")
		}
	}
	if len(only) > 0 {
		return "only here: " + strings.Join(only, ", "), ""
	}
	if n := len(ignored); n > 0 {
		loses = strings.Join(ignored[:min(n, 2)], ", ")
		if n > 2 {
			loses += fmt.Sprintf(" and %d more", n-2)
		}
		loses += ", which git ignores"
	}
	return "", loses
}

// inMain reports whether the project has the same file, as with a copied .env.
func (c checkout) inMain(path string) bool {
	a, b := filepath.Join(c.dir, path), filepath.Join(c.main, path)
	fa, err := os.Stat(a)
	fb, err2 := os.Stat(b)
	if err != nil || err2 != nil || fa.IsDir() || fb.IsDir() || fa.Size() != fb.Size() || fa.Size() > 1<<20 {
		return false
	}
	da, err := os.ReadFile(a)
	db, err2 := os.ReadFile(b)
	return err == nil && err2 == nil && bytes.Equal(da, db)
}

// onlyHere counts the commits that would go. A worktree's branches stay in the
// project, so only commits on no branch count. A clone's have to be in the
// project too, or on a server.
func (c checkout) onlyHere() (int, error) {
	if c.worktree {
		out, err := gitIn(c.dir, "rev-list", "--count", "HEAD", "--not", "--branches", "--tags", "--remotes")
		if err != nil {
			return 0, err
		}
		n := 0
		_, err = fmt.Sscan(string(out), &n)
		return n, err
	}
	args := []string{"rev-list", "HEAD", "--branches", "--tags"}
	urls, _ := gitIn(c.dir, "remote", "-v")
	onServer := len(urls) > 0
	for line := range strings.Lines(string(urls)) {
		if f := strings.Fields(line); len(f) < 2 || strings.HasPrefix(f[1], "/") || strings.HasPrefix(f[1], ".") || strings.HasPrefix(f[1], "file:") {
			onServer = false // another folder on this computer
		}
	}
	if onServer {
		args = append(args, "--not", "--remotes")
	}
	mine, err := gitIn(c.dir, args...)
	if err != nil {
		return 0, err
	}
	theirs, err := gitIn(c.main, "rev-list", "--branches", "--tags", "--remotes")
	if err != nil {
		return 0, err
	}
	have := map[string]bool{}
	for sha := range strings.FieldsSeq(string(theirs)) {
		have[sha] = true
	}
	n := 0
	for sha := range strings.FieldsSeq(string(mine)) {
		if !have[sha] {
			n++
		}
	}
	return n, nil
}

func (c checkout) remove() error {
	if held, _ := c.look(); held != "" {
		return heldError(held)
	}
	if c.worktree { // git checks once more, and forgets it properly
		_, err := gitIn(c.main, "worktree", "remove", c.dir)
		return err
	}
	return clearAway(c.dir)
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	if strings.HasSuffix(what, "sh") {
		what += "e"
	}
	return formatCount(n) + " " + what + "s"
}
