package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var errLocked = errors.New("in use by another program")

// scanPip pairs pip's hash-named files (headers, and a .body with the package).
func scanPip(s *Store, u *Usage) ([]*Entry, int64, error) {
	var mu sync.Mutex
	var entries []*Entry
	pairs := map[string]*Entry{}
	for _, top := range []string{"http-v2", "http"} {
		_ = filepath.WalkDir(filepath.Join(s.Root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			key := strings.TrimSuffix(p, ".body")
			e := pairs[key]
			if e == nil {
				e = &Entry{}
				pairs[key] = e
				entries = append(entries, e)
			}
			e.Size += diskSize(fi)
			e.LastUsed = latest(e.LastUsed, fi.ModTime())
			e.Paths = append(e.Paths, p)
			return nil
		})
	}
	each(entries, func(e *Entry) {
		for _, p := range e.Paths {
			if name, version := pythonArchive(p); name != "" {
				e.Name = name + "@" + version
				e.Refs = u.lookup("python", pyName(name), version)
			}
		}
	})
	_ = filepath.WalkDir(filepath.Join(s.Root, "wheels"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".whl") {
			return nil
		}
		dir := filepath.Dir(p)
		size, used := treeSize(dir)
		e := &Entry{Size: size, LastUsed: used, Paths: []string{dir}}
		if name, version := pythonArchive(p); name != "" {
			e.Name = name + "@" + version + " (built here)"
			e.Refs = u.lookup("python", pyName(name), version)
		}
		mu.Lock()
		entries = append(entries, e)
		mu.Unlock()
		return filepath.SkipDir
	})
	return entries, 0, nil
}

var distInfoRE = regexp.MustCompile(`^([^/]+?)-(\d[^/-]*)(?:\.dist-info)?/`)

// pythonArchive finds which package a wheel (zip) or source archive holds.
func pythonArchive(path string) (name, version string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	magic := make([]byte, 2)
	if _, err := f.ReadAt(magic, 0); err != nil {
		return "", ""
	}
	switch string(magic) {
	case "PK":
		fi, err := f.Stat()
		if err != nil {
			return "", ""
		}
		z, err := zip.NewReader(f, fi.Size())
		if err != nil {
			return "", ""
		}
		for i := len(z.File) - 1; i >= 0; i-- { // .dist-info comes last
			if strings.Contains(z.File[i].Name, ".dist-info/") {
				if m := distInfoRE.FindStringSubmatch(z.File[i].Name); m != nil {
					return m[1], m[2]
				}
			}
		}
	case "\x1f\x8b":
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", ""
		}
		if h, err := tar.NewReader(gz).Next(); err == nil {
			if m := distInfoRE.FindStringSubmatch(h.Name + "/"); m != nil {
				return m[1], m[2]
			}
		}
	}
	return "", ""
}

// scanUv reads uv's unpacked packages. Newer versions hard-link their files to
// files-v*, where a copy stays behind until sweepUv removes it.
func scanUv(s *Store, u *Usage) ([]*Entry, int64, error) {
	total, _ := treeSize(s.Root)
	if uvSymlinks() {
		return nil, total, nil // environments point into the cache and would break
	}
	links := map[string][]string{}
	for _, top := range append(glob(s.Root, "wheels-v*"), glob(s.Root, "environments-v*")...) {
		_ = filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type()&fs.ModeSymlink != 0 {
				if t, err := os.Readlink(p); err == nil {
					links[filepath.Base(t)] = append(links[filepath.Base(t)], p)
				}
			}
			return nil
		})
	}
	entries := dirEntries(glob(s.Root, "archive-v*", "*"), func(dir string, e *Entry) {
		e.Paths = append(links[filepath.Base(dir)], dir)
		e.Name = "uvx environment"
		if info := glob(dir, "*.dist-info"); len(info) > 0 {
			name, version, _ := cutLast(strings.TrimSuffix(filepath.Base(info[0]), ".dist-info"), "-")
			e.Name = name + "@" + version
			e.Refs = u.lookup("python", pyName(name), version)
		}
		if len(glob(s.Root, "files-v*")) > 0 {
			e.Size *= 2 // the other half of each hard link goes with it
		}
		if running(dir) {
			e.LastUsed = time.Now()
		}
	})
	for _, e := range entries {
		total -= e.Size
	}
	return entries, max(total, 0), nil
}

// uvSymlinks reports whether uv was told to link environments to its cache.
func uvSymlinks() bool {
	if os.Getenv("UV_LINK_MODE") == "symlink" {
		return true
	}
	data, _ := os.ReadFile(filepath.Join(home(), ".config", "uv", "uv.toml"))
	return regexp.MustCompile(`(?m)^\s*link-mode\s*=\s*"symlink"`).Match(data)
}

// lockUv takes the lock that `uv cache prune` takes, so no uv is running.
func lockUv(s *Store) (func(), error) { return flock(filepath.Join(s.Root, ".lock")) }

// sweepUv removes files that no unpacked package links to any more.
func sweepUv(s *Store) error {
	for _, top := range glob(s.Root, "files-v*") {
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink == 1 {
				return os.Remove(p)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// scanCargo pairs each .crate with its unpacked source, and adds git
// dependencies. Cargo's own database says when it last used each one.
func scanCargo(s *Store, u *Usage) ([]*Entry, int64, error) {
	used := cargoLastUse(filepath.Join(s.Root, ".global-cache"))
	byName := map[string]*Entry{}
	var paths []string
	for _, p := range append(glob(s.Root, "registry", "cache", "*", "*.crate"), glob(s.Root, "registry", "src", "*", "*")...) {
		key := filepath.Base(filepath.Dir(p)) + "/" + strings.TrimSuffix(filepath.Base(p), ".crate")
		if byName[key] == nil {
			byName[key] = &Entry{}
			paths = append(paths, key)
		}
		byName[key].Paths = append(byName[key].Paths, p)
	}
	var entries []*Entry
	for _, key := range paths {
		entries = append(entries, byName[key])
	}
	each(paths, func(key string) {
		e := byName[key]
		crate := key[strings.Index(key, "/")+1:]
		name, version := splitCrate(crate)
		e.Name = name + "@" + version
		e.Refs = u.lookup("rust", name, version)
		for _, p := range e.Paths {
			n, _ := treeSize(p)
			e.Size += n
			// The folder's own times: files inside keep the author's dates.
			if fi, err := os.Lstat(p); err == nil {
				e.LastUsed = latest(e.LastUsed, fi.ModTime())
			}
		}
		if t, ok := used[crate]; ok {
			e.LastUsed = t
		}
	})
	entries = append(entries, dirEntries(append(glob(s.Root, "git", "checkouts", "*", "*"), glob(s.Root, "git", "db", "*")...), func(dir string, e *Entry) {
		rel, _ := filepath.Rel(s.Root, dir)
		e.Name = rel
		if t, ok := used[filepath.Base(dir)]; ok {
			e.LastUsed = t
		}
	})...)
	index, _ := treeSize(filepath.Join(s.Root, "registry", "index"))
	return entries, index, nil
}

var crateRE = regexp.MustCompile(`^(.+?)-(\d+\.\d+\.\d+.*)$`)

// splitCrate splits serde-json-1.0.1 at the dash that starts the version.
func splitCrate(s string) (string, string) {
	if m := crateRE.FindStringSubmatch(s); m != nil {
		return m[1], m[2]
	}
	return s, ""
}

// cargoLastUse reads Cargo's last-use database with the sqlite3 command, which
// macOS has. Without it, file dates and lockfiles are used.
func cargoLastUse(db string) map[string]time.Time {
	used := map[string]time.Time{}
	if _, err := os.Stat(db); err != nil {
		return used
	}
	out, err := exec.Command("sqlite3", "-readonly", "-separator", "\t", db, `
		select name, max(timestamp) from (
			select replace(name, '.crate', '') as name, timestamp from registry_crate
			union all select name, timestamp from registry_src
			union all select name, timestamp from git_db
			union all select name, timestamp from git_checkout) group by name`).Output()
	if err != nil {
		return used
	}
	for line := range strings.Lines(string(out)) {
		name, ts, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if n, err := strconv.ParseInt(ts, 10, 64); err == nil {
			used[name] = time.Unix(n, 0)
		}
	}
	return used
}

func lockCargo(s *Store) (func(), error) {
	a, err := flock(filepath.Join(s.Root, ".package-cache-mutate"))
	if err != nil {
		return nil, err
	}
	b, err := flock(filepath.Join(s.Root, ".package-cache"))
	if err != nil {
		a()
		return nil, err
	}
	return func() { b(); a() }, nil
}

func scanGradleLibraries(s *Store, u *Usage) ([]*Entry, int64, error) {
	libs := dirEntries(glob(s.Root, "modules-*", "files-*", "*", "*", "*"), func(dir string, e *Entry) {
		version := filepath.Base(dir)
		name := filepath.Base(filepath.Dir(filepath.Dir(dir))) + ":" + filepath.Base(filepath.Dir(dir))
		e.Name = name + ":" + version
		e.Refs = u.lookup("java", name, version)
	})
	// Small ones are mostly descriptions (POMs) that other libraries need to
	// resolve. Dropping them frees next to nothing and breaks offline builds.
	libs = slices.DeleteFunc(libs, func(e *Entry) bool { return e.Size < 100_000 })
	return libs, gradleOther(glob(s.Root, "modules-*"), libs), nil
}

// scanGradleBuilds covers transformed copies of libraries, Gradle's own build
// cache, and the scripts it has compiled.
func scanGradleBuilds(s *Store, u *Usage) ([]*Entry, int64, error) {
	entries := dirEntries(append(glob(s.Root, "*", "transforms", "*"), glob(s.Root, "build-cache-*", "*")...), func(dir string, e *Entry) {
		e.Name = ""
	})
	rest := slices.DeleteFunc(glob(s.Root, "*"), func(p string) bool { return strings.HasPrefix(filepath.Base(p), "modules-") })
	return entries, gradleOther(rest, entries), nil
}

func gradleOther(dirs []string, entries []*Entry) int64 {
	var n int64
	for _, d := range dirs {
		size, _ := treeSize(d)
		n += size
	}
	for _, e := range entries {
		n -= e.Size
	}
	return max(n, 0)
}

// scanDerivedData uses the date and project path Xcode writes in each folder.
func scanDerivedData(s *Store, u *Usage) ([]*Entry, int64, error) {
	return dirEntries(glob(s.Root, "*"), func(dir string, e *Entry) {
		if i := strings.LastIndex(e.Name, "-"); i > 0 {
			e.Name = e.Name[:i] + " (Xcode build)"
		}
		info := filepath.Join(dir, "info.plist")
		if t, err := time.Parse(time.RFC3339, plist(info, "LastAccessedDate")); err == nil {
			e.LastUsed = latest(e.LastUsed, t)
		}
		if ws := plist(info, "WorkspacePath"); ws != "" {
			e.Name = "Xcode build of " + strings.Replace(ws, home(), "~", 1)
			// Only when the folder it was in can be seen: a drive may be unplugged.
			if _, err := os.Stat(ws); errors.Is(err, fs.ErrNotExist) && !strings.HasPrefix(ws, "/Volumes/") {
				e.Orphan = true
			}
		}
	}), 0, nil
}

func plist(path, key string) string {
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	out, err := exec.Command("plutil", "-extract", key, "raw", "-o", "-", path).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func scanCocoaPods(s *Store, u *Usage) ([]*Entry, int64, error) {
	entries := dirEntries(append(glob(s.Root, "Pods", "Release", "*", "*"), glob(s.Root, "Pods", "External", "*", "*")...), func(dir string, e *Entry) {
		name := filepath.Base(filepath.Dir(dir))
		version, _, _ := cutLast(filepath.Base(dir), "-")
		e.Name = name + "@" + version
		e.Refs = u.lookup("swift", name, version)
		if filepath.Base(filepath.Dir(filepath.Dir(dir))) == "External" {
			e.Name = name
			e.Refs = u.lookup("swift", "external "+name, "")
		}
	})
	specs, _ := treeSize(filepath.Join(s.Root, "Pods", "Specs"))
	return entries, specs, nil
}

func scanSwiftPM(s *Store, u *Usage) ([]*Entry, int64, error) {
	return dirEntries(append(glob(s.Root, "repositories", "*"), glob(s.Root, "artifacts", "*")...), func(dir string, e *Entry) {
		e.Name, _, _ = cutLast(e.Name, "-")
	}), 0, nil
}

// scanHomebrew covers downloaded bottles, and the links brew keeps to them.
func scanHomebrew(s *Store, u *Usage) ([]*Entry, int64, error) {
	links := map[string][]string{}
	for _, p := range append(glob(s.Root, "*"), glob(s.Root, "Cask", "*")...) {
		if t, err := os.Readlink(p); err == nil {
			if !filepath.IsAbs(t) {
				t = filepath.Join(filepath.Dir(p), t)
			}
			links[t] = append(links[t], p)
		}
	}
	entries := dirEntries(glob(s.Root, "downloads", "*"), func(p string, e *Entry) {
		if _, name, ok := strings.Cut(e.Name, "--"); ok {
			e.Name = name
		}
		if fi, err := os.Lstat(p); err == nil {
			e.LastUsed = fi.ModTime()
		}
		e.Paths = append(e.Paths, links[p]...)
	})
	total, _ := treeSize(s.Root)
	for _, e := range entries {
		total -= e.Size
	}
	return entries, max(total, 0), nil
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}
