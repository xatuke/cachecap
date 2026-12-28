package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The clean up tab lists what fills a disk but has no use for a limit: folders
// that agents leave behind, Docker, simulators and so on. Someone picks from
// it and clears that once. No limit and no schedule ever touches these.

var groups = []string{"node_modules", "agents", "docker", "xcode", "android", "apps", "models"}

// heldError is why something can't be cleared after all.
type heldError string

func (e heldError) Error() string { return string(e) }

func cleanupStores(c Config) []*Store {
	keep := c.keepRecent()
	stores := []*Store{
		{Name: "installed packages", Lang: "node_modules", scan: scanModules},
		{Name: "web build caches", Lang: "node_modules", scan: scanFrameworks},
		{Name: "worktrees and copies", Lang: "agents", scan: scanCheckouts},
		{Name: "scratch folders", Lang: "agents", scan: scanScratch},
		{Name: "Docker", Lang: "docker", scan: scanDocker},
		{Name: "Android", Lang: "android", scan: scanAndroid},
		{Name: "app caches", Lang: "apps", scan: scanApps},
		{Name: "AI models", Lang: "models", scan: scanModels},
	}
	if runtime.GOOS == "darwin" {
		stores = append(stores, &Store{Name: "simulators", Lang: "xcode", scan: scanSimulators}, &Store{Name: "device support", Lang: "xcode", scan: scanDeviceSupport})
	}
	for _, s := range stores {
		s.cleanup, s.inProjects, s.keep = true, true, keep
	}
	return stores
}

// thing is something to clear. clear is only called after held was asked again.
type thing struct {
	project, name, tag string
	size               int64
	used               time.Time
	held               string // why it can't be picked
	loses              string // what doesn't come back; such things are only picked one by one
	note               string // how it comes back, or whose it is
	path               string // must be in no program's use
	check              func() string
	clear              func() error
}

// entry makes it something a trim can delete.
func (s *Store) entry(t thing) *Entry {
	e := &Entry{Name: t.name, Tag: cmp.Or(t.tag, t.name), Project: t.project, Size: t.size, LastUsed: t.used, Held: t.held, Loses: t.loses, Note: t.note, Folder: t.path}
	now := func(looked time.Time) string {
		if t.path != "" {
			if by, known := openIn(t.path); by != "" {
				return by + " is using it"
			} else if !known {
				return "can't tell whether it's in use"
			}
			if !looked.IsZero() {
				// Linux dates files by a clock that can be some milliseconds behind.
				if _, changed := allOf(t.path); changed.After(looked.Add(-20 * time.Millisecond)) {
					return "changed just now"
				}
			}
		}
		if t.check != nil {
			return t.check()
		}
		return ""
	}
	if e.Held == "" {
		e.Held = now(time.Time{})
	}
	looked := time.Now()
	e.remove = func() error {
		if why := now(looked); why != "" {
			return heldError(why)
		}
		if t.clear != nil {
			return t.clear()
		}
		return clearAway(t.path)
	}
	return e
}

// clearAway moves a folder aside in one step before deleting it, so nothing
// ever finds half of it. What a stopped run left is listed the next time.
func clearAway(path string) error {
	trash := filepath.Join(filepath.Dir(path), aside("cleanup"))
	defer os.Remove(trash) // only when it's empty
	return discard(path, trash)
}

// leftBehind is a folder of clearAway's that a stopped run left.
func leftBehind(dir string) (thing, bool) {
	path := filepath.Join(dir, aside("cleanup"))
	size, _ := allOf(path)
	return thing{name: "left by a clean up that was stopped", tag: "left over", size: size, path: path, clear: func() error { return removeAll(path) }}, size > 0
}

// allOf adds up a folder, and finds the newest change anywhere in it.
func allOf(path string) (int64, time.Time) { return measureTree(path, 1<<30, nil) }

func recent(t time.Time, keep time.Duration) string {
	if age := time.Since(t); age < keep {
		return "used " + formatAge(age) + " ago"
	}
	return ""
}

// allOf is allOf, and shows how far it is.
func (s *Store) allOf(path string) (int64, time.Time) { return measureTree(path, 1<<30, s.work) }

// each does something for each of n things, a few at a time.
func (s *Store) each(n int, f func(i int)) {
	at := make([]int, n)
	for i := range at {
		at[i] = i
	}
	s.work.expect(n)
	each(at, func(i int) {
		f(i)
		s.work.finish()
	})
}

func (s *Store) entries(things []thing, least int64) []*Entry {
	out := make([]*Entry, len(things))
	at := make([]int, len(things))
	for i := range at {
		at[i] = i
	}
	each(at, func(i int) {
		if things[i].size >= least {
			out[i] = s.entry(things[i])
		}
	})
	return slices.DeleteFunc(out, func(e *Entry) bool { return e == nil })
}

// agentWork is what both of the agents' stores need, so it's read once.
func (u *Usage) agentWork() []visit {
	u.once.Do(func() {
		var known []string
		for dir := range u.Projects {
			known = append(known, dir)
		}
		u.visits = agentVisits(known)
	})
	return u.visits
}

func scanCheckouts(s *Store, u *Usage) ([]*Entry, int64, error) {
	var dirs []string
	for dir := range u.Projects {
		dirs = append(dirs, dir)
	}
	found := findCheckouts(dirs, u.agentWork())
	things := make([]thing, len(found))
	parents := map[string]bool{} // where a stopped run may have left something
	for _, p := range u.Projects {
		parents[filepath.Dir(p.Repo)] = true
	}
	for _, c := range found {
		parents[filepath.Dir(c.dir)] = true
	}
	for _, o := range u.Outputs { // the web build caches list these
		if o.lang == "cleanup" {
			delete(parents, filepath.Dir(o.path))
		}
	}
	s.each(len(found), func(i int) {
		c := found[i]
		size, used := s.allOf(c.dir)
		if size < 1e6 {
			return
		}
		held, loses := c.look()
		used = latest(used, c.last)
		if held == "" {
			held = recent(used, s.keep)
		}
		project := filepath.Base(c.main)
		t := thing{project: project, tag: filepath.Base(c.dir), size: size, used: used, held: held, loses: loses, path: c.dir, clear: c.remove}
		if c.worktree {
			t.name, t.note = "worktree "+filepath.Base(c.dir), "its commits stay in "+project
		} else {
			t.name, t.note = "copy "+filepath.Base(c.dir), "all of it is in "+project+" or on its server"
			if c.related {
				t.name, t.note = "related folder "+filepath.Base(c.dir), "all of it is on its server"
			}
			t.loses = cmp.Or(t.loses, "a whole folder of yours")
		}
		if c.agent != "" {
			t.note = c.agent + "; " + t.note
		}
		things[i] = t
	})
	for dir := range parents {
		if t, ok := leftBehind(dir); ok {
			things = append(things, t)
		}
	}
	return s.entries(things, 1e6), 0, nil
}

var sessionRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f-]{27}$`)

// tempDirs are where programs may keep temporary folders.
var tempDirs = []string{"/tmp", os.TempDir(), os.Getenv("CLAUDE_CODE_TMPDIR")}

// scratchHomes are where Claude Code keeps its temporary folders.
func scratchHomes() []string {
	name := "claude-" + strconv.Itoa(os.Getuid())
	var out []string
	for _, tmp := range tempDirs {
		if dir := realPath(filepath.Join(tmp, name)); !slices.Contains(out, dir) {
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				out = append(out, dir)
			}
		}
	}
	return out
}

func scanScratch(s *Store, u *Usage) ([]*Entry, int64, error) {
	of := map[string]visit{}
	for _, v := range u.agentWork() {
		if v.id != "" {
			of[v.id] = v
		}
	}
	type place struct{ path, id string }
	var places []place
	var things []thing
	owners := map[string]string{}
	for _, dir := range scratchHomes() {
		numbered := glob(dir, "s", "*")
		if len(numbered) > 0 && len(owners) == 0 {
			owners = scratchOwners()
		}
		for _, p := range numbered {
			places = append(places, place{p, owners[filepath.Base(p)]})
		}
		for _, p := range glob(dir, "*", "*") {
			if sessionRE.MatchString(filepath.Base(p)) {
				places = append(places, place{p, filepath.Base(p)})
			}
			if d := filepath.Dir(p); filepath.Base(p) == aside("cleanup") {
				if t, ok := leftBehind(d); ok {
					things = append(things, t)
				}
			}
		}
	}
	for _, p := range glob(home(), ".gemini", "antigravity-cli", "brain", "*", "scratch") {
		places = append(places, place{p, filepath.Base(filepath.Dir(p))})
	}
	found := make([]thing, len(places))
	s.each(len(places), func(i int) {
		p := places[i]
		if strings.HasPrefix(filepath.Base(p.path), ".") {
			return
		}
		size, used := s.allOf(p.path)
		v, known := of[p.id]
		used = latest(used, v.last)
		t := thing{name: "scratch folder", size: size, used: used, held: recent(used, s.keep), path: p.path, note: "of a conversation that's gone"}
		if known {
			t.project, t.note = projectOf(v.dir), "of a "+v.agent+" conversation"
		}
		t.tag = strings.TrimSpace(t.project + " scratch")
		if n := repositoriesIn(p.path, 4); n > 0 {
			t.loses = "the git checkouts in it (" + strconv.Itoa(n) + ")"
		}
		found[i] = t
	})
	return s.entries(append(things, found...), 1e6), 0, nil
}

// projectOf names the project a conversation was in.
func projectOf(dir string) string {
	if _, common := gitDir(dir); filepath.Base(common) == ".git" {
		return filepath.Base(filepath.Dir(common))
	}
	return filepath.Base(dir)
}

func repositoriesIn(dir string, depth int) int {
	entries, _ := os.ReadDir(dir)
	n := 0
	for _, e := range entries {
		if e.Name() == ".git" {
			return n + 1
		}
		if e.IsDir() && depth > 0 && !skipDirs[e.Name()] {
			n += repositoriesIn(filepath.Join(dir, e.Name()), depth-1)
		}
	}
	return n
}

// ---------- Docker ----------

func docker(limit time.Duration, args ...string) ([]byte, error) {
	return runFor(limit, "", "docker", args...)
}

func scanDocker(s *Store, _ *Usage) ([]*Entry, int64, error) {
	if _, err := exec.LookPath("docker"); err != nil {
		return nil, 0, nil
	}
	// Never someone else's Docker, on another computer.
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		out, _ := docker(5*time.Second, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		host = strings.TrimSpace(string(out))
	}
	if !strings.HasPrefix(host, "unix:") {
		s.Note = "Docker here is set to another computer, so it's left out."
		return nil, 0, nil
	}
	out, err := docker(20*time.Second, "system", "df", "--format", "json")
	if err != nil {
		s.Note = "Docker isn't running, so what it holds isn't counted. Start it and press r."
		return nil, 0, nil
	}
	var things []thing
	var kept int64
	d := json.NewDecoder(bytes.NewReader(out))
	for {
		var row struct{ Type, Size, Reclaimable string }
		if d.Decode(&row) != nil {
			break
		}
		all, _ := parseSize(row.Size)
		amount, _, _ := strings.Cut(row.Reclaimable, " ")
		free, _ := parseSize(amount)
		prune := func(args ...string) func() error {
			return func() error { _, err := docker(20*time.Minute, args...); return err }
		}
		t := thing{size: free}
		switch row.Type {
		case "Build Cache":
			t.name, t.note, t.clear = "build cache", "the next docker build takes longer", prune("builder", "prune", "--all", "--force")
		case "Images":
			t.name, t.note, t.clear = "images no container uses", "pulled again when needed; ones you built are built again", prune("image", "prune", "--all", "--force")
		case "Containers":
			t.name, t.loses, t.clear = "stopped containers", "what was changed inside them", prune("container", "prune", "--force")
		case "Local Volumes":
			t.name, t.held = "volumes no container uses", "may hold databases; clear them with docker volume prune"
		default:
			continue
		}
		kept += max(all-free, 0)
		things = append(things, t)
	}
	return s.entries(things, 1e6), kept, nil
}

// ---------- Xcode ----------

// xcrun runs one of Xcode's tools, also when another set of developer tools is
// the selected one.
func xcrun(limit time.Duration, args ...string) ([]byte, error) {
	out, err := runFor(limit, "", "xcrun", args...)
	if err == nil {
		return out, nil
	}
	for _, app := range glob("/Applications", "Xcode*.app") {
		dir := "DEVELOPER_DIR=" + filepath.Join(app, "Contents", "Developer")
		if out, err2 := runFor(limit, "", "env", append([]string{dir, "xcrun"}, args...)...); err2 == nil {
			return out, nil
		}
	}
	return nil, err
}

func scanSimulators(s *Store, _ *Usage) ([]*Entry, int64, error) {
	root := filepath.Join(home(), "Library/Developer/CoreSimulator")
	if len(glob(root, "Devices", "*", "device.plist")) == 0 {
		return nil, 0, nil
	}
	list := func() (map[string][]simulator, error) {
		out, err := xcrun(30*time.Second, "simctl", "list", "devices", "-j")
		var all struct{ Devices map[string][]simulator }
		if err == nil {
			err = json.Unmarshal(out, &all)
		}
		return all.Devices, err
	}
	all, err := list()
	if err != nil {
		s.Note = "The simulators can't be read without Xcode."
		return nil, 0, nil
	}
	var things []thing
	on := map[string]int{} // simulators by system
	for system, devices := range all {
		for _, d := range devices {
			on[system]++
			dir := filepath.Join(root, "Devices", d.UDID)
			size, _ := s.allOf(dir)
			t := thing{name: d.Name, size: size, used: plistDate(filepath.Join(dir, "device.plist"), "lastUsedAt"), path: dir,
				loses: "its apps and their data", note: "a new one is made in Xcode"}
			t.check = func() string {
				now, err := list()
				if err != nil {
					return "Xcode can't check it"
				}
				for _, x := range now[system] {
					if x.UDID == d.UDID && x.State != "Shutdown" {
						return "it's running"
					}
				}
				return ""
			}
			if t.held = recent(t.used, s.keep); d.State != "Shutdown" {
				t.held = "it's running"
			}
			t.clear = func() error { _, err := xcrun(5*time.Minute, "simctl", "delete", d.UDID); return err }
			things = append(things, t)
		}
	}
	if out, err := xcrun(30*time.Second, "simctl", "runtime", "list", "-j"); err == nil {
		var systems map[string]struct {
			RuntimeIdentifier string
			SizeBytes         int64
			Deletable         bool
			LastUsedAt        string
		}
		_ = json.Unmarshal(out, &systems)
		for id, r := range systems {
			if !r.Deletable {
				continue
			}
			name := r.RuntimeIdentifier[strings.LastIndex(r.RuntimeIdentifier, ".")+1:]
			t := thing{name: "simulator system " + name, tag: name, size: r.SizeBytes, used: anyTime(r.LastUsedAt), note: "downloaded again in Xcode's settings"}
			if n := on[r.RuntimeIdentifier]; n > 0 {
				t.loses = plural(n, "simulator") + " until then"
			}
			t.held = recent(t.used, s.keep)
			t.clear = func() error { _, err := xcrun(5*time.Minute, "simctl", "runtime", "delete", id); return err }
			things = append(things, t)
		}
	}
	return s.entries(things, 1e6), 0, nil
}

type simulator struct{ UDID, Name, State string }

// plistDate reads one date from a settings file of Apple's.
func plistDate(file, key string) time.Time {
	out, err := runFor(5*time.Second, "", "plutil", "-convert", "xml1", "-o", "-", file)
	if err != nil {
		return time.Time{}
	}
	_, rest, _ := strings.Cut(string(out), "<key>"+key+"</key>")
	value, _, _ := strings.Cut(strings.TrimSpace(rest), "</date>")
	t, _ := time.Parse(time.RFC3339, strings.TrimPrefix(value, "<date>"))
	return t
}

func scanDeviceSupport(s *Store, _ *Usage) ([]*Entry, int64, error) {
	var things []thing
	for _, dir := range glob(home(), "Library/Developer/Xcode", "* DeviceSupport") {
		if t, ok := leftBehind(dir); ok {
			things = append(things, t)
		}
		for _, p := range glob(dir, "*") {
			name := filepath.Base(p)
			if fi, err := os.Lstat(p); err != nil || !fi.IsDir() || strings.HasPrefix(name, ".") {
				continue
			}
			size, used := s.allOf(p)
			things = append(things, thing{name: "debug files for " + name, tag: name, size: size, used: used, path: p, note: "copied again when that device is connected"})
		}
	}
	return s.entries(things, 1e6), 0, nil
}

// ---------- Android ----------

func scanAndroid(s *Store, _ *Usage) ([]*Entry, int64, error) {
	var things []thing
	users := map[string][]string{} // system image -> the emulators that need it
	avds := envOr("ANDROID_AVD_HOME", filepath.Join(home(), ".android", "avd"))
	if t, ok := leftBehind(avds); ok {
		things = append(things, t)
	}
	for _, dir := range glob(avds, "*.avd") {
		name := strings.TrimSuffix(filepath.Base(dir), ".avd")
		conf, _ := os.ReadFile(filepath.Join(dir, "config.ini"))
		for line := range strings.Lines(string(conf)) {
			if k, v, _ := strings.Cut(line, "="); strings.HasPrefix(strings.TrimSpace(k), "image.sysdir.") {
				image := filepath.Clean(strings.TrimSpace(v))
				users[image] = append(users[image], name)
			}
		}
		size, used := s.allOf(dir)
		things = append(things, thing{name: "emulator " + name, tag: name, size: size, used: used, held: recent(used, s.keep), path: dir,
			loses: "its apps and their data", note: "a new one is made in Android Studio",
			clear: func() error {
				return errors.Join(clearAway(dir), os.Remove(strings.TrimSuffix(dir, ".avd")+".ini"))
			}})
	}
	sdk := envOr("ANDROID_HOME", os.Getenv("ANDROID_SDK_ROOT"))
	for _, d := range []string{"Library/Android/sdk", "Android/Sdk"} {
		if sdk == "" && len(glob(home(), d, "system-images")) > 0 {
			sdk = filepath.Join(home(), d)
		}
	}
	if sdk == "" {
		return s.entries(things, 1e6), 0, nil
	}
	for _, p := range glob(sdk, "system-images", "*", "*", "*") {
		rel, _ := filepath.Rel(sdk, p)
		if fi, err := os.Lstat(p); err != nil || !fi.IsDir() || strings.HasPrefix(filepath.Base(filepath.Dir(p)), ".") {
			continue
		}
		size, _ := s.allOf(p)
		api, _, _ := strings.Cut(strings.TrimPrefix(rel, "system-images/"), "/")
		t := thing{name: "emulator system " + strings.TrimPrefix(rel, "system-images/"), tag: api, size: size, used: mtime(p), path: p,
			note: "no emulator uses it; downloaded again in Android Studio"}
		if by := users[rel]; len(by) > 0 {
			t.held = "the emulator " + strings.Join(by, ", ") + " needs it"
		}
		things = append(things, t)
	}
	return s.entries(things, 1e6), 0, nil
}

// ---------- apps ----------

// comesBack says how the best known caches are filled again.
var comesBack = map[string]string{
	"ms-playwright": "back with: npx playwright install", "puppeteer": "back with: npx puppeteer browsers install", "Cypress": "back with: npx cypress install",
	"electron": "downloaded again", "electron-builder": "downloaded again", "node-gyp": "downloaded again", "typescript": "downloaded again", "deno": "downloaded again",
	"Yarn": "downloaded again", "yarn": "downloaded again", "pnpm": "downloaded again", "pre-commit": "downloaded again", "prisma": "downloaded again", "nix": "downloaded again",
	"JetBrains": "indexed again", "ollama": "old updates of the app", "Firefox": "made again as you browse", "Mozilla": "made again as you browse", "BraveSoftware": "made again as you browse",
	"Microsoft Edge": "made again as you browse", "google-chrome": "made again as you browse", "chromium": "made again as you browse", "mozilla": "made again as you browse",
}

var modelCaches = []string{"huggingface", "torch", "whisper", "lm-studio"}

func scanApps(s *Store, _ *Usage) ([]*Entry, int64, error) {
	var others []string // folders that the other two tabs count
	for _, st := range allStores() {
		if st.Root != "" {
			others = append(others, st.Root, realPath(st.Root))
		}
	}
	places := []string{envOr("XDG_CACHE_HOME", filepath.Join(home(), ".cache"))}
	if runtime.GOOS == "darwin" {
		places = append(places, filepath.Join(home(), "Library", "Caches"))
	}
	var things []thing
	var paths []string
	for _, dir := range places {
		for _, d := range []string{dir, filepath.Join(dir, "Google")} {
			if t, ok := leftBehind(d); ok {
				things = append(things, t)
			}
		}
		for _, p := range glob(dir, "*") {
			name := filepath.Base(p)
			if fi, err := os.Lstat(p); err != nil || !fi.IsDir() || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "com.apple.") || slices.Contains(modelCaches, name) || name == "cachecap" {
				continue
			}
			if name == "Google" {
				paths = append(paths, glob(p, "*")...)
				continue
			}
			paths = append(paths, p)
		}
	}
	paths = slices.DeleteFunc(paths, func(p string) bool {
		return strings.HasPrefix(filepath.Base(p), ".") || slices.ContainsFunc(others, func(o string) bool { return o == p || strings.HasPrefix(o, p+"/") })
	})
	found := make([]thing, len(paths))
	s.each(len(paths), func(i int) {
		p := paths[i]
		name := filepath.Base(p)
		size, used := s.allOf(p)
		t := thing{name: name, size: size, used: used, path: p}
		switch back, known := comesBack[name]; {
		case known:
			t.note = back
		case filepath.Base(filepath.Dir(p)) == "Google", strings.Count(name, ".") >= 2: // an app's own, by its id
			t.note = "the app makes it again"
		default:
			t.loses = "anything its program can't make again"
		}
		found[i] = t
	})
	return s.entries(append(things, found...), 50e6), 0, nil
}

// ---------- models ----------

func scanModels(s *Store, _ *Usage) ([]*Entry, int64, error) {
	var things []thing
	add := func(p, name, note, loses string) {
		size, used := s.allOf(p)
		things = append(things, thing{name: name, tag: name[strings.LastIndex(name, "/")+1:], size: size, used: used, held: recent(used, s.keep), path: p, note: note, loses: loses})
	}
	hub := envOr("HF_HUB_CACHE", filepath.Join(envOr("HF_HOME", filepath.Join(home(), ".cache", "huggingface")), "hub"))
	for _, p := range glob(hub, "*--*") {
		_, name, _ := strings.Cut(filepath.Base(p), "--")
		add(p, strings.ReplaceAll(name, "--", "/"), "Hugging Face; downloaded again when used", "")
	}
	for _, dir := range []string{".lmstudio/models", ".cache/lm-studio/models"} {
		for _, p := range glob(home(), dir, "*", "*") {
			add(p, filepath.Base(filepath.Dir(p))+"/"+filepath.Base(p), "LM Studio", "a model you may have put there yourself")
		}
	}
	for _, name := range []string{"torch", "whisper"} {
		if p := filepath.Join(home(), ".cache", name); len(glob(p, "*")) > 0 {
			add(p, name, "downloaded again when used", "")
		}
	}
	for _, d := range []string{hub, filepath.Join(home(), ".cache")} {
		if t, ok := leftBehind(d); ok && d == hub {
			things = append(things, t)
		}
	}
	models := envOr("OLLAMA_MODELS", filepath.Join(home(), ".ollama", "models"))
	counted := map[string]bool{} // models share parts
	for _, f := range glob(models, "manifests", "*", "*", "*", "*") {
		var m struct {
			Config struct{ Digest string }
			Layers []struct{ Digest string }
		}
		data, _ := os.ReadFile(f)
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		rel, _ := filepath.Rel(filepath.Join(models, "manifests"), f)
		p := strings.Split(rel, "/")
		name := p[2] + ":" + p[3]
		if p[1] != "library" {
			name = p[1] + "/" + name
		}
		if p[0] != "registry.ollama.ai" {
			name = p[0] + "/" + name
		}
		var size int64
		for _, l := range append(m.Layers, struct{ Digest string }{m.Config.Digest}) {
			if fi, err := os.Stat(filepath.Join(models, "blobs", strings.Replace(l.Digest, ":", "-", 1))); err == nil && !counted[l.Digest] {
				counted[l.Digest] = true
				size += diskSize(fi)
			}
		}
		things = append(things, thing{name: name, size: size, used: mtime(f), held: recent(mtime(f), s.keep), note: "back with: ollama pull " + name, loses: "it, if you made it yourself",
			clear: func() error { _, err := runFor(time.Minute, "", "ollama", "rm", name); return err }})
	}
	return s.entries(things, 50e6), 0, nil
}

// cleanup lists all of this without the interactive screen.
func cleanupList(c Config) error {
	stores := cleanupStores(c)
	measure(stores, scanProjects(c.Projects, false), nil)
	apart(stores)
	now := time.Now()
	for _, g := range groups {
		var entries []*Entry
		var size int64
		for _, s := range stores {
			if s.Lang == g {
				entries = append(entries, s.Entries...)
				size += s.Size()
				if s.Note != "" {
					fmt.Println(s.Note)
				}
			}
		}
		if len(entries) == 0 {
			continue
		}
		fmt.Printf("%-12s %9s\n", g, formatSize(size))
		sortThings(entries)
		for _, e := range entries {
			fmt.Printf("  %9s  %s  (%s)\n", formatSize(e.Size), e.title(), e.why(now))
		}
	}
	fmt.Println("\nNothing here goes by itself. To clear some of it, run cachecap and press tab until you're at clean up.")
	return storeErrors(stores)
}

func (e *Entry) title() string {
	if e.Project != "" {
		return e.Project + ": " + e.Name
	}
	return e.Name
}

// sortThings puts the largest project first, and in it the largest thing.
func sortThings(entries []*Entry) {
	all := map[string]int64{}
	of := func(e *Entry) string { return cmp.Or(e.Project, e.Name) }
	for _, e := range entries {
		all[of(e)] += e.Size
	}
	slices.SortStableFunc(entries, func(a, b *Entry) int {
		return cmp.Or(cmp.Compare(all[of(b)], all[of(a)]), cmp.Compare(of(a), of(b)), cmp.Compare(b.Size, a.Size))
	})
}
