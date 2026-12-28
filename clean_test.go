package main

import (
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every agent that writes down its folder, in the layout it uses.
func TestEveryAgentsFolders(t *testing.T) {
	home1(t)
	h := os.Getenv("HOME")
	at := func(agent string) string { return "/work/" + strings.ReplaceAll(strings.ToLower(agent), " ", "-") }
	const id = "3f2a1b00-1111-4222-8333-444455556666"
	for file, text := range map[string]string{
		".claude/projects/-work/" + id + ".jsonl":                                                `{"type":"summary"}` + "\n" + `{"type":"user","cwd":"` + at("Claude Code") + `"}`,
		".codex/sessions/2026/12/01/rollout-x-" + id + ".jsonl":                                  `{"type":"session_meta","payload":{"cwd":"` + at("Codex") + `"}}`,
		".cursor/chats/abc/" + id + "/meta.json":                                                 `{"cwd":"` + at("Cursor") + `"}`,
		".gemini/projects.json":                                                                  `{"projects":{"` + at("Gemini") + `":"shop"}}`,
		".qwen/projects/x/chats/" + id + ".jsonl":                                                `{"cwd":"` + at("Qwen Code") + `"}`,
		".copilot/session-state/" + id + "/events.jsonl":                                         `{"type":"session.start","data":{"context":{"cwd":"/work/before"}}}`,
		".copilot/session-state/" + id + "/workspace.yaml":                                       "id: x\ncwd: " + at("Copilot") + "\n",
		".local/share/amp/threads/T-" + id + ".json":                                             `{"env":{"initial":{"trees":[{"uri":"file://` + at("Amp") + `"}]}}}`,
		".factory/sessions/x/" + id + ".jsonl":                                                   `{"type":"session_start","cwd":"` + at("Droid") + `"}`,
		".local/share/goose/sessions/old.jsonl":                                                  `{"working_dir":"` + at("Goose") + `"}`,
		".local/share/crush/projects.json":                                                       `{"projects":[{"path":"` + at("Crush") + `"}]}`,
		".kimi-code/sessions/wd/s1/agents/main/wire.jsonl":                                       `{"type":"metadata"}` + "\n" + `{"type":"config.update","cwd":"` + at("Kimi") + `"}`,
		".kimi/kimi.json":                                                                        `{"work_dirs":[{"path":"/work/old-kimi"}]}`,
		".grok/sessions/x/" + id + "/summary.json":                                               `{"info":{"cwd":"` + at("Grok") + `"}}`,
		".continue/sessions/" + id + ".json":                                                     `{"workspaceDirectory":"file://` + at("Continue") + `"}`,
		".kiro/sessions/01/sess_x/session.json":                                                  `{"workspacePaths":["` + at("Kiro") + `"]}`,
		".pi/agent/sessions/x/" + id + ".jsonl":                                                  `{"type":"session","cwd":"` + at("Pi") + `"}`,
		".augment/sessions-v2/x/" + id + ".jsonl":                                                `{"type":"session","cwd":"` + at("Augment") + `"}`,
		".openhands/conversations/x/base_state.json":                                             `{"workspace":{"working_dir":"` + at("OpenHands") + `"}}`,
		fmt.Sprintf(".cursor/chats/%x/x/store.db", md5.Sum([]byte("/work/known"))):               "x",
		fmt.Sprintf(".gemini/tmp/%x/chats/session-1.json", sha256.Sum256([]byte("/work/known"))): "{}",
		"aided/.aider.chat.history.md":                                                           "x",
	} {
		write(t, filepath.Join(h, file), text)
	}
	databases := map[string]string{
		".gemini/antigravity-cli/conversation_summaries.db": `create table conversation_summaries(conversation_id,workspace_uris,last_modified_time); insert into conversation_summaries values('` + id + `','["file://` + at("Antigravity") + `"]','2026-12-01 10:00:03.5+00:00')`,
		".local/share/opencode/opencode.db":                 `create table session_v2(directory,time_updated); insert into session_v2 values('` + at("opencode") + `',1796119203000)`,
		".local/share/uji/uji.db":                           `create table sessions(directory,time_updated); insert into sessions values('` + at("uji") + `',1796119203000)`,
		".cline/data/db/sessions.db":                        `create table sessions(cwd,updated_at); insert into sessions values('` + at("Cline") + `','2026-12-01T10:00:03.000Z')`,
	}
	agents := []string{"Claude Code", "Codex", "Cursor", "Gemini", "Qwen Code", "Copilot", "Amp", "Droid", "Goose", "Crush", "Kimi", "Grok", "Continue", "Kiro", "Pi", "Augment", "OpenHands"}
	if _, err := exec.LookPath("sqlite3"); err == nil {
		for file, sql := range databases {
			p := filepath.Join(h, file)
			os.MkdirAll(filepath.Dir(p), 0o755)
			if out, err := exec.Command("sqlite3", p, sql).CombinedOutput(); err != nil {
				t.Fatalf("%s: %s", file, out)
			}
		}
		agents = append(agents, "Antigravity", "opencode", "uji", "Cline")
	}
	found := map[string]time.Time{}
	for _, v := range agentVisits([]string{"/work/known", filepath.Join(h, "aided")}) {
		found[v.agent+" "+v.dir] = v.last
	}
	for _, a := range agents {
		last, ok := found[a+" "+at(a)]
		if !ok {
			t.Errorf("%s: its folder isn't found", a)
		}
		if last.IsZero() && a != "Gemini" && a != "Crush" {
			t.Errorf("%s: no date", a)
		}
	}
	for _, more := range []string{"Cursor /work/known", "Gemini /work/known", "Kimi /work/old-kimi", "Aider " + h + "/aided"} {
		if found[more].IsZero() && !strings.HasPrefix(more, "Kimi") {
			t.Errorf("%s isn't found", more)
		}
	}
	for _, bad := range []string{"", "/", h, "relative/path", "[]", "https://example.com/x"} {
		if got := folderOf(bad); got != "" {
			t.Errorf("%q is read as the folder %q", bad, got)
		}
	}
}

func cleanupNow(t *testing.T, c Config) map[string]*Entry {
	t.Helper()
	stores := cleanupStores(c)
	measure(stores, scanProjects([]string{"~"}, false), nil)
	out := map[string]*Entry{}
	for _, s := range stores {
		if s.Err != nil {
			t.Error(s.Err)
		}
		for _, e := range s.Entries {
			out[e.title()] = e
		}
	}
	return out
}

func age(path string, by time.Duration) {
	then := time.Now().Add(-by)
	_ = filepath.WalkDir(path, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, then, then) })
}

func TestCheckoutsKeepWorkThatIsOnlyThere(t *testing.T) {
	w := home1(t)
	shop := w + "/shop"
	write(t, shop+"/go.mod", "module shop")
	write(t, shop+"/.gitignore", ".env\nnode_modules\nnotes\n")
	write(t, shop+"/.env", "SECRET=1")
	git(t, w, "init", "-q", "-b", "main", shop)
	git(t, shop, "add", ".")
	git(t, shop, "commit", "-qm", "one")

	tree := func(name string, args ...string) string {
		dir := shop + "/.claude/worktrees/" + name
		git(t, shop, append([]string{"worktree", "add", "-q", dir}, args...)...)
		write(t, dir+"/node_modules/x/big", strings.Repeat("x", 2e6))
		return dir
	}
	commit := func(dir string) {
		write(t, dir+"/new.go", "package shop // "+dir) // or git makes the same commit twice
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-qm", "two")
	}
	done := tree("done", "-b", "done")
	commit(done) // on a branch, which the project keeps
	write(t, done+"/.env", "SECRET=1")
	changed := tree("changed", "-b", "changed")
	write(t, changed+"/go.mod", "module other")
	loose := tree("loose", "--detach")
	commit(loose) // on no branch
	locked := tree("locked", "-b", "locked")
	git(t, shop, "worktree", "lock", "--reason", "an agent is at work", locked)
	secret := tree("secret", "-b", "secret")
	write(t, secret+"/.env", "SECRET=2")
	late := tree("late", "-b", "late")
	busy := tree("busy", "-b", "busy")
	today := tree("today", "-b", "today")

	server := filepath.Join(os.Getenv("HOME"), "server.git")
	git(t, w, "init", "-q", "--bare", server)
	copyOf := func(name string) string {
		dir := w + "/" + name
		git(t, w, "clone", "-q", shop, dir)
		write(t, dir+"/node_modules/x/big", strings.Repeat("x", 2e6))
		return dir
	}
	same := copyOf("shop-same")
	ahead := copyOf("shop-ahead")
	commit(ahead)
	stashed := copyOf("shop-stashed")
	write(t, stashed+"/go.mod", "module other")
	git(t, stashed, "stash", "-q")
	apart := w + "/shop-apart" // like it by name only, with no server
	git(t, w, "init", "-q", "-b", "main", apart)
	write(t, apart+"/big", strings.Repeat("x", 2e6))
	git(t, apart, "add", ".")
	git(t, apart, "commit", "-qm", "one")
	copyOf("shopping") // another project

	age(w, 90*day)
	age(today, time.Hour)
	inIt := exec.Command("sleep", "60")
	inIt.Dir = busy
	if err := inIt.Start(); err != nil {
		t.Fatal(err)
	}
	defer inIt.Process.Kill()

	refreshProcesses()
	got := cleanupNow(t, defaultConfig())
	for name, want := range map[string]string{
		"worktree done": "", "worktree secret": "loses .env", "worktree late": "", "copy shop-same": "loses a whole folder",
		"worktree changed": "1 changed file", "worktree loose": "1 commit", "worktree locked": "an agent is at work", "worktree busy": "sleep is using it", "worktree today": "used 1 hour ago",
		"copy shop-ahead": "1 commit", "copy shop-stashed": "1 stash", "related folder shop-apart": "1 commit",
	} {
		e := got["shop: "+name]
		if e == nil {
			t.Errorf("%s isn't listed", name)
			continue
		}
		loses, free := strings.CutPrefix(want, "loses ")
		if (e.Held == "") != (want == "" || free) || !strings.Contains(e.Held+e.Loses, strings.TrimPrefix(loses, "loses ")) || want == "" && e.Loses != "" {
			t.Errorf("%s: held %q, loses %q; want %q", name, e.Held, e.Loses, want)
		}
	}
	for name := range got {
		if strings.Contains(name, "shopping") || strings.HasSuffix(name, " shop") {
			t.Errorf("%s is listed", name)
		}
	}

	// Even picked, and even when it changes after the scan.
	write(t, late+"/idea.md", "only here")
	var all []*Entry
	picked := map[*Entry]bool{}
	for _, e := range got {
		all = append(all, e)
		picked[e] = true
	}
	stores := []*Store{}
	for _, e := range all {
		if !slices.Contains(stores, e.Store) {
			stores = append(stores, e.Store)
		}
	}
	p := rank(stores, 0, time.Now()).pick(picked)
	r := p.apply(time.Now(), false, nil)
	for dir, want := range map[string]bool{done: false, secret: false, same: false, late: true, changed: true, loose: true, locked: true, busy: true, today: true, ahead: true, stashed: true, apart: true, shop: true, w + "/shopping": true} {
		if _, err := os.Stat(dir); (err == nil) != want {
			t.Errorf("%s: there is %v, want %v", dir, err == nil, want)
		}
	}
	if r.Count != 3 || len(r.Errors) > 0 || r.Skipped["shop: worktree late"] == "" {
		t.Errorf("cleared %d, skipped %v, errors %v", r.Count, r.Skipped, r.Errors)
	}
	git(t, shop, "cat-file", "-e", "done:new.go") // its commit is still in the project
	if out, _ := exec.Command("git", "-C", shop, "worktree", "list").Output(); strings.Contains(string(out), "worktrees/done") {
		t.Error("git still lists the cleared worktree")
	}
}

func TestScratchFolders(t *testing.T) {
	w := home1(t)
	h := os.Getenv("HOME")
	write(t, w+"/shop/go.mod", "module shop")
	git(t, w, "init", "-q", w+"/shop")
	root := filepath.Join(h, "tmp", "claude-"+strconv.Itoa(os.Getuid()))
	ids := []string{"3f2a1b00-1111-4222-8333-444455556661", "3f2a1b00-1111-4222-8333-444455556662", "3f2a1b00-1111-4222-8333-444455556663"}
	big := strings.Repeat("x", 2e6)
	write(t, root+"/-work-shop/"+ids[0]+"/scratchpad/big", big)
	write(t, root+"/-work-shop/"+ids[1]+"/scratchpad/big", big)
	write(t, root+"/s/123456/scratchpad/big", big)
	write(t, root+"/s/123456/scratchpad/try/.git/HEAD", "x")
	write(t, root+"/-gone/3f2a1b00-1111-4222-8333-444455556669/tasks/big", big)
	write(t, root+"/bundled/skills/big", big) // not a conversation's
	write(t, h+"/.gemini/antigravity-cli/brain/x/scratch/big", big)
	write(t, h+"/.gemini/antigravity-cli/brain/x/plan.md", "x")
	for i, id := range ids {
		text := `{"type":"user","cwd":"` + w + `/shop"}` + "\n"
		if i == 2 {
			text += strings.Repeat("y", 1<<20-20) + " " + root + "/s/123456/scratchpad\n" // where two pieces meet
		} else if i == 0 {
			text += root + "/s/999/scratchpad\n"
		}
		write(t, h+"/.claude/projects/x/"+id+".jsonl", text)
	}
	age(h, 40*day)
	age(h+"/.claude/projects/x/"+ids[1]+".jsonl", time.Minute) // this conversation goes on

	got := map[string][]*Entry{}
	stores := cleanupStores(defaultConfig())
	measure(stores, scanProjects([]string{"~"}, false), nil)
	n := 0
	for _, e := range named(stores, "scratch folders").Entries {
		got[e.title()] = append(got[e.title()], e)
		n++
	}
	if n != 5 || len(got["shop: scratch folder"]) != 3 || len(got["scratch folder"]) != 2 {
		t.Fatalf("found %d: %v", n, got)
	}
	held, checkouts := 0, 0
	for _, e := range got["shop: scratch folder"] {
		if strings.HasPrefix(e.Held, "used ") {
			held++
		} else if strings.Contains(e.Loses, "git checkouts in it (1)") {
			checkouts++
		} else if err := e.remove(); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(root + "/-work-shop/" + ids[0]); held != 1 || checkouts != 1 || err == nil {
		t.Errorf("%d held, %d with a checkout, still there: %v", held, checkouts, err == nil)
	}
	for _, e := range got["scratch folder"] {
		if err := e.remove(); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(h + "/.gemini/antigravity-cli/brain/x/plan.md"); err != nil {
		t.Error("clearing a scratch folder deleted the conversation's plan")
	}
}

// fake puts a program first in the PATH. It notes how it was called.
func fake(t *testing.T, name, script string) (calls func() string) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, name), "#!/bin/sh\necho \"$*\" >> "+dir+"/calls\n"+script)
	os.Chmod(filepath.Join(dir, name), 0o755)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() string { b, _ := os.ReadFile(dir + "/calls"); os.Remove(dir + "/calls"); return string(b) }
}

func TestDocker(t *testing.T) {
	home1(t)
	calls := fake(t, "docker", `case "$1 $2" in
"context inspect") echo unix:///var/run/docker.sock;;
"system df") cat <<'X'
{"Active":"2","Reclaimable":"12.4GB (80%)","Size":"15.5GB","TotalCount":"31","Type":"Images"}
{"Active":"1","Reclaimable":"310.2MB (99%)","Size":"312MB","TotalCount":"9","Type":"Containers"}
{"Active":"1","Reclaimable":"2.1GB (60%)","Size":"3.5GB","TotalCount":"6","Type":"Local Volumes"}
{"Active":"0","Reclaimable":"21.7GB","Size":"21.7GB","TotalCount":"402","Type":"Build Cache"}
X
esac`)
	if got := cleanupNow(t, defaultConfig()); len(got) != 0 || strings.Contains(calls(), "prune") {
		t.Errorf("another computer's Docker is listed: %v", got)
	}
	t.Setenv("DOCKER_HOST", "")
	got := cleanupNow(t, defaultConfig())
	calls()
	for name, want := range map[string]string{"build cache": "builder prune --all --force", "images no container uses": "image prune --all --force", "stopped containers": "container prune --force"} {
		e := got[name]
		if e == nil || e.Held != "" {
			t.Fatalf("%s: %+v", name, e)
		}
		if (e.Loses != "") != (name == "stopped containers") {
			t.Errorf("%s loses %q", name, e.Loses)
		}
		if err := e.remove(); err != nil || strings.TrimSpace(calls()) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if e := got["volumes no container uses"]; e == nil || e.Held == "" {
		t.Error("volumes can be picked, and they hold databases")
	}
	if e := got["build cache"]; e.Size != 21.7e9 {
		t.Errorf("the build cache is %d", e.Size)
	}
}

func TestSimulators(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on macOS")
	}
	home1(t)
	h := os.Getenv("HOME")
	dev := h + "/Library/Developer/CoreSimulator/Devices/"
	for id, used := range map[string]string{"A-1": "2026-01-02T03:04:05Z", "B-2": "2026-01-02T03:04:05Z", "C-3": time.Now().UTC().Format(time.RFC3339)} {
		write(t, dev+id+"/data/big", strings.Repeat("x", 2e6))
		write(t, dev+id+"/device.plist", `<?xml version="1.0"?><plist version="1.0"><dict><key>lastUsedAt</key><date>`+used+`</date></dict></plist>`)
	}
	write(t, h+"/Library/Developer/Xcode/iOS DeviceSupport/iPhone 27.1/Symbols/big", strings.Repeat("x", 2e6))
	age(h+"/Library/Developer/Xcode", 60*day)
	calls := fake(t, "xcrun", `case "$2 $3" in
"list devices") echo '{"devices":{"com.apple.SimRuntime.iOS-27":[{"udid":"A-1","name":"Old","state":"Shutdown"},{"udid":"B-2","name":"On","state":"Booted"},{"udid":"C-3","name":"New","state":"Shutdown"}]}}';;
"runtime list") echo '{"R-9":{"runtimeIdentifier":"com.apple.SimRuntime.iOS-27","sizeBytes":8000000000,"deletable":true,"lastUsedAt":"2026-01-02T03:04:05Z"}}';;
esac`)
	got := cleanupNow(t, defaultConfig())
	if e := got["On"]; e == nil || e.Held != "it's running" {
		t.Errorf("a running simulator: %+v", e)
	}
	if e := got["New"]; e == nil || !strings.HasPrefix(e.Held, "used ") {
		t.Errorf("one used just now: %+v", e)
	}
	if e := got["simulator system iOS-27"]; e == nil || !strings.Contains(e.Loses, "3 simulators") {
		t.Errorf("a system: %+v", e)
	}
	e := got["Old"]
	if e == nil || e.Held != "" || e.Loses == "" || e.LastUsed.Year() != 2026 {
		t.Fatalf("an old one: %+v", e)
	}
	calls()
	if err := e.remove(); err != nil || !strings.Contains(calls(), "simctl delete A-1") {
		t.Errorf("clearing it: %v", err)
	}
	if err := got["debug files for iPhone 27.1"].remove(); err != nil {
		t.Error(err)
	}
	if left := glob(h, "Library/Developer/Xcode/iOS DeviceSupport", "*"); len(left) > 0 {
		t.Errorf("left: %v", left)
	}
}

func TestAndroidAppsAndModels(t *testing.T) {
	home1(t)
	h := os.Getenv("HOME")
	big := strings.Repeat("x", 2e6)
	t.Setenv("ANDROID_HOME", h+"/sdk")
	write(t, h+"/sdk/system-images/android-36/google_apis/arm64/system.img", big)
	write(t, h+"/sdk/system-images/android-30/google_apis/arm64/system.img", big)
	write(t, h+"/.android/avd/Pixel.avd/config.ini", "image.sysdir.1 = system-images/android-36/google_apis/arm64/\n")
	write(t, h+"/.android/avd/Pixel.avd/data.img", big)
	write(t, h+"/.android/avd/Pixel.ini", "path=x")
	caches := h + "/xdg"
	huge := func(p string) {
		write(t, p+"/x", "")
		os.WriteFile(p+"/x", make([]byte, 60e6), 0o644)
	}
	huge(caches + "/ms-playwright")
	huge(caches + "/com.example.app")
	huge(caches + "/homemade")
	huge(caches + "/uv/wheels") // counted under downloads
	huge(h + "/.cache/huggingface/hub/models--org--small")
	write(t, h+"/.ollama/models/manifests/registry.ollama.ai/library/tiny/latest", `{"layers":[{"digest":"sha256:aa"}]}`)
	os.MkdirAll(h+"/.ollama/models/blobs", 0o755)
	os.WriteFile(h+"/.ollama/models/blobs/sha256-aa", make([]byte, 60e6), 0o644)
	age(h, 60*day)

	got := cleanupNow(t, defaultConfig())
	for name, want := range map[string]string{
		"emulator system android-36/google_apis/arm64": "held", "emulator system android-30/google_apis/arm64": "easy", "emulator Pixel": "loses",
		"ms-playwright": "easy", "com.example.app": "easy", "homemade": "loses", "uv": "", "org/small": "easy", "tiny:latest": "loses",
	} {
		is := ""
		if e := got[name]; e != nil {
			is = "easy"
			if e.Held != "" {
				is = "held"
			} else if e.Loses != "" {
				is = "loses"
			}
		}
		if is != want {
			t.Errorf("%s is %q, want %q", name, is, want)
		}
	}
	for _, name := range []string{"emulator Pixel", "emulator system android-30/google_apis/arm64", "homemade"} {
		if e := got[name]; e != nil {
			if err := e.remove(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	if left := append(glob(h, ".android/avd/*"), glob(caches, "homemade")...); len(left) > 0 {
		t.Errorf("left: %v", left)
	}
}

func TestCleaningUpFromTheScreen(t *testing.T) {
	w := home1(t)
	h := os.Getenv("HOME")
	write(t, w+"/shop/go.mod", "module shop")
	git(t, w, "init", "-q", w+"/shop")
	root := filepath.Join(h, "tmp", "claude-"+strconv.Itoa(os.Getuid()), "-x")
	old, precious, on := root+"/3f2a1b00-1111-4222-8333-444455556661", root+"/3f2a1b00-1111-4222-8333-444455556662", root+"/3f2a1b00-1111-4222-8333-444455556663"
	for i, dir := range []string{old, precious, on} {
		write(t, dir+"/scratchpad/big", strings.Repeat("x", (4-i)*1e6))
		write(t, h+"/.claude/projects/x/"+filepath.Base(dir)+".jsonl", `{"cwd":"`+w+`/shop"}`)
	}
	write(t, precious+"/scratchpad/try/.git/HEAD", "x")
	age(h, 40*day)
	age(on, time.Minute)

	p := fly(t, newApp(defaultConfig()))
	p.press("1", "m", "b", "enter") // a limit on the builds tab, not saved
	p.press("tab")
	p.until("the clean up tab", func() bool { return p.a.kind == cleanup && p.a.phase == ready && p.a.leaving == nil })
	if len(p.a.lanes) != 1 || len(p.a.lanes[0].items) != 3 {
		t.Fatalf("it shows\n%s", p.screen())
	}
	p.press("t")
	if p.a.ask != "" || !strings.Contains(p.screen(), "Nothing is picked yet") {
		t.Errorf("it offers to clear nothing:\n%s", p.screen())
	}
	p.press("left", "s", "b", "w", "5") // these belong to limits
	if len(p.a.plan.Drop) != 0 || p.a.weeks || p.a.typing != "" || p.a.background {
		t.Error("a key for limits did something here")
	}
	p.press("space") // the group: only what loses nothing
	if len(p.a.plan.Drop) != 1 || !strings.Contains(p.screen(), "one by one") {
		t.Errorf("space picked %d\n%s", len(p.a.plan.Drop), p.screen())
	}
	p.press("enter", "home", "down", "space") // the one with a checkout
	if len(p.a.plan.Drop) != 2 {
		t.Errorf("picked %d\n%s", len(p.a.plan.Drop), p.screen())
	}
	p.press("space", "down", "space") // let it go again; the next is in use
	if len(p.a.plan.Drop) != 1 || !strings.Contains(p.screen(), "Can't clear") {
		t.Errorf("picked %d\n%s", len(p.a.plan.Drop), p.screen())
	}
	p.press("t")
	if s := p.screen(); !strings.Contains(s, "1 thing?") {
		t.Errorf("it asks\n%s", s)
	}
	p.press("y")
	p.until("the clean up", func() bool { return p.a.phase == freed })
	for dir, want := range map[string]bool{old: false, precious: true, on: true} {
		if _, err := os.Stat(dir); (err == nil) != want {
			t.Errorf("%s: there is %v, want %v", dir, err == nil, want)
		}
	}
	if _, err := os.Stat(configPath()); err == nil {
		t.Error("clearing saved a limit that was only being tried")
	}
	if p.a.freedSoFar == 0 || len(p.a.picked) != 0 || len(loadHistory().Items) != 0 {
		t.Errorf("freed %d, still picked %d", p.a.freedSoFar, len(p.a.picked))
	}
	for _, s := range findStores(nil) {
		if s.kind() == cleanup {
			t.Errorf("a trim, and so the schedule, would look at %s", s.Name)
		}
	}
}
