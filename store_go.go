package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode"
)

// goEnv reads a Go setting from the environment or from `go env -w`'s file.
func goEnv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	if cfg, err := os.UserConfigDir(); err == nil {
		data, _ := os.ReadFile(envOr("GOENV", filepath.Join(cfg, "go", "env")))
		for line := range strings.Lines(string(data)) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), name+"="); ok && v != "" {
				return v
			}
		}
	}
	return fallback
}

// scanGoMod pairs each downloaded module zip with its unpacked folder. The
// small .mod and .info files stay, so Go can still resolve versions offline.
func scanGoMod(s *Store, u *Usage) ([]*Entry, int64, error) {
	download := filepath.Join(s.Root, "cache", "download")
	var zips []string
	var other int64
	_ = filepath.WalkDir(download, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, ".zip") && filepath.Base(filepath.Dir(p)) == "@v" {
			zips = append(zips, p)
		} else if fi, err := d.Info(); err == nil {
			other += diskSize(fi)
		}
		return nil
	})
	if vcs, _ := treeSize(filepath.Join(s.Root, "cache", "vcs")); vcs > 0 {
		other += vcs
	}

	entries := make([]*Entry, 0, len(zips))
	var mu sync.Mutex
	each(zips, func(zip string) {
		rel, _ := filepath.Rel(download, zip)
		escaped, file, _ := strings.Cut(rel, "/@v/")
		escVersion := strings.TrimSuffix(file, ".zip")
		module, version := goUnescape(escaped), goUnescape(escVersion)
		base := strings.TrimSuffix(zip, ".zip")
		dir := filepath.Join(s.Root, escaped+"@"+escVersion)

		e := &Entry{Name: module + "@" + version, Refs: u.lookup("go", module, version)}
		if module == "golang.org/toolchain" { // v0.0.1-go1.27.3.darwin-arm64
			v := strings.TrimPrefix(version, "v0.0.1-go")
			if i := strings.LastIndex(v, "."); i > 0 {
				v = v[:i]
			}
			e.Name = "Go toolchain " + v
			e.Refs = u.lookup("go", "golang.org/toolchain "+v, "")
			if running(dir) {
				e.LastUsed = latest(e.LastUsed, mtime(dir))
			}
		}
		if fi, err := os.Stat(zip); err == nil {
			e.Size, e.LastUsed = diskSize(fi), fi.ModTime()
		}
		if n, _ := treeSize(dir); n > 0 {
			e.Size += n
			e.LastUsed = latest(e.LastUsed, mtime(dir))
		}
		// Go trusts the unpacked folder only while .ziphash exists, so it goes first.
		e.Paths = []string{base + ".ziphash", dir, zip}
		e.remove = func() error {
			unlock, err := flock(base + ".lock") // the lock Go itself takes for this version
			if err != nil {
				return err
			}
			defer unlock()
			for _, p := range e.Paths {
				if err := discard(p, trashDir(s)); err != nil {
					return err
				}
			}
			return nil
		}
		mu.Lock()
		entries = append(entries, e)
		mu.Unlock()
	})
	return entries, other, nil
}

// goUnescape undoes the module cache's spelling of capitals: !burnt!sushi.
func goUnescape(s string) string {
	var b strings.Builder
	up := false
	for _, r := range s {
		switch {
		case r == '!':
			up = true
		case up:
			b.WriteRune(unicode.ToUpper(r))
			up = false
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// scanGoBuild reads compiled outputs. Go updates a file's modification time
// when it uses it, so here "last used" is exact to the hour.
func scanGoBuild(s *Store, u *Usage) ([]*Entry, int64, error) {
	var mu sync.Mutex
	var entries []*Entry
	each(glob(s.Root, "[0-9a-f][0-9a-f]"), func(shard string) {
		files, _ := os.ReadDir(shard)
		var mine []*Entry
		for _, f := range files {
			fi, err := f.Info()
			if err != nil {
				continue
			}
			e := &Entry{Size: diskSize(fi), LastUsed: fi.ModTime(), Paths: []string{filepath.Join(shard, f.Name())}}
			if f.IsDir() {
				e.Size, _ = treeSize(e.Paths[0])
			}
			mine = append(mine, e)
		}
		mu.Lock()
		entries = append(entries, mine...)
		mu.Unlock()
	})
	return entries, 0, nil
}

// flock takes a tool's own lock file without waiting for it.
func flock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errLocked
	}
	return func() { f.Close() }, nil
}
