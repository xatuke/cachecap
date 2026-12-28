package main

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// npmrcCache reads a cache folder set in ~/.npmrc.
func npmrcCache(fallback string) string {
	data, _ := os.ReadFile(filepath.Join(home(), ".npmrc"))
	for line := range strings.Lines(string(data)) {
		k, v, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(k) == "cache" {
			return expand(strings.ReplaceAll(strings.Trim(strings.TrimSpace(v), `"'`), "${HOME}", home()))
		}
	}
	return fallback
}

type npmIndexLine struct {
	Key       string `json:"key"`
	Integrity string `json:"integrity"`
	Time      int64  `json:"time"`
}

// scanNpm reads npm's cache: index-v5 maps request URLs to files in content-v2,
// which are named by their hash.
func scanNpm(s *Store, u *Usage) ([]*Entry, int64, error) {
	type ref struct{ bucket, key string }
	var mu sync.Mutex
	byContent := map[string]*Entry{}
	refs := map[string][]ref{}
	var other int64

	each(glob(s.Root, "index-v5", "*"), func(dir string) {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			live := npmBucket(data)
			mu.Lock()
			defer mu.Unlock()
			if fi, err := d.Info(); err == nil {
				other += diskSize(fi)
			}
			for key, l := range live {
				c := npmContentPath(s.Root, l.Integrity)
				if c == "" {
					continue
				}
				e := byContent[c]
				if e == nil {
					e = &Entry{Paths: []string{c}}
					byContent[c] = e
				}
				refs[c] = append(refs[c], ref{p, key})
				e.LastUsed = latest(e.LastUsed, time.UnixMilli(l.Time))
				if name, version := npmPackage(key); name != "" {
					e.Name = name
					if version != "" {
						e.Name += "@" + version
						e.Refs = u.lookup("node", name, version)
					} else {
						e.Name += " (package info)"
					}
				}
			}
			return nil
		})
	})

	var entries []*Entry
	each(glob(s.Root, "content-v2", "*", "*"), func(dir string) {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			e := byContent[p]
			if e == nil { // left behind: npm can no longer find it
				e = &Entry{Name: "leftover download", Paths: []string{p}}
			}
			e.Size = diskSize(fi)
			e.LastUsed = latest(e.LastUsed, fi.ModTime())
			buckets := refs[p]
			e.remove = func() error {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					return err
				}
				for _, r := range buckets {
					if err := npmForget(r.bucket, r.key); err != nil {
						return err
					}
				}
				return nil
			}
			entries = append(entries, e)
			return nil
		})
	})
	return entries, other, nil
}

// npmBucket parses an index file, in which the last line for a key wins and a
// line without integrity means the key was deleted.
func npmBucket(data []byte) map[string]npmIndexLine {
	live := map[string]npmIndexLine{}
	for line := range bytes.Lines(data) {
		_, js, ok := bytes.Cut(bytes.TrimSpace(line), []byte("\t"))
		var l npmIndexLine
		if !ok || json.Unmarshal(js, &l) != nil {
			continue
		}
		if l.Integrity == "" {
			delete(live, l.Key)
		} else {
			live[l.Key] = l
		}
	}
	return live
}

// npmForget drops a key from an index file. If npm writes to the file at the
// same moment that write can be lost, which only costs npm a fresh download.
func npmForget(bucket, key string) error {
	data, err := os.ReadFile(bucket)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var keep bytes.Buffer
	for line := range bytes.Lines(data) {
		line = bytes.TrimSpace(line)
		_, js, ok := bytes.Cut(line, []byte("\t"))
		var l npmIndexLine
		if !ok || json.Unmarshal(js, &l) != nil || l.Key == key {
			continue
		}
		keep.WriteByte('\n')
		keep.Write(line)
	}
	if keep.Len() == 0 {
		return os.Remove(bucket)
	}
	return writeFileAtomic(bucket, keep.Bytes(), 0o644)
}

// npmContentPath turns "sha512-<base64>" into the file npm keeps it in.
func npmContentPath(root, integrity string) string {
	first, _, _ := strings.Cut(integrity, " ")
	algo, b64, ok := strings.Cut(first, "-")
	sum, err := base64.StdEncoding.DecodeString(b64)
	if !ok || err != nil || len(sum) < 4 || strings.ContainsAny(algo, "/.") {
		return ""
	}
	h := hex.EncodeToString(sum)
	return filepath.Join(root, "content-v2", algo, h[:2], h[2:4], h[4:])
}

// npmPackage finds the package in a cache key, which ends in a registry URL:
// …/@scope/name/-/name-1.2.3.tgz for a package, …/@scope%2fname for its info.
func npmPackage(key string) (name, version string) {
	i := strings.Index(key, "http")
	if i < 0 {
		return "", ""
	}
	parsed, err := url.Parse(key[i:])
	if err != nil {
		return "", ""
	}
	path := strings.TrimPrefix(parsed.Path, "/")
	pkg, file, ok := strings.Cut(path, "/-/")
	parts := strings.Split(pkg, "/")
	name = parts[len(parts)-1]
	if len(parts) > 1 && strings.HasPrefix(parts[len(parts)-2], "@") {
		name = parts[len(parts)-2] + "/" + name
	}
	if !ok {
		return name, ""
	}
	base := name[strings.LastIndex(name, "/")+1:]
	version = strings.TrimSuffix(strings.TrimPrefix(file, base+"-"), ".tgz")
	return name, version
}

// scanNpx reads the installs that `npx <tool>` leaves behind.
func scanNpx(s *Store, u *Usage) ([]*Entry, int64, error) {
	return dirEntries(glob(s.Root, "*"), func(dir string, e *Entry) {
		var pkg struct {
			Npx struct {
				Packages []string `json:"packages"`
			} `json:"_npx"`
		}
		if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
			_ = json.Unmarshal(data, &pkg)
		}
		e.Name = strings.Join(append([]string{"npx"}, pkg.Npx.Packages...), " ")
		if running(dir) {
			e.LastUsed = time.Now()
		}
	}), 0, nil
}

// scanBun reads Bun's cache: folders such as react@19.0.0@@@1, with scoped
// packages one level down. Next to each name is a folder of links to versions.
func scanBun(s *Store, u *Usage) ([]*Entry, int64, error) {
	var dirs []string
	var other int64
	for _, p := range append(glob(s.Root, "*"), glob(s.Root, "@*", "*")...) {
		if strings.Contains(filepath.Base(p)[1:], "@") {
			dirs = append(dirs, p)
		} else if fi, err := os.Lstat(p); err == nil && !fi.IsDir() {
			other += diskSize(fi)
		}
	}
	return dirEntries(dirs, func(dir string, e *Entry) {
		rel, _ := filepath.Rel(s.Root, dir)
		i := strings.LastIndex(strings.TrimRight(strings.Split(rel, "@@")[0], "@"), "@")
		name, version := rel[:i], strings.Split(rel[i+1:], "@@")[0]
		e.Name = name + "@" + version
		e.Refs = u.lookup("node", name, version)
	}), other, nil
}

// dirEntries makes one entry of each folder; describe fills in what it is.
func dirEntries(dirs []string, describe func(dir string, e *Entry)) []*Entry {
	entries := make([]*Entry, len(dirs))
	idx := make([]int, len(dirs))
	for i := range idx {
		idx[i] = i
	}
	each(idx, func(i int) {
		e := &Entry{Name: filepath.Base(dirs[i]), Paths: []string{dirs[i]}}
		e.Size, e.LastUsed = treeSize(dirs[i])
		describe(dirs[i], e)
		entries[i] = e
	})
	return entries
}
