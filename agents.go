package main

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Coding agents write down which folder each conversation ran in. That's how
// their worktrees and scratch folders are found, and tied to a project.

// visit is a conversation an agent had in a folder.
type visit struct {
	agent, dir string
	id         string    // the conversation, where it's needed to find its scratch folder
	last       time.Time // zero when only the folder is known
}

// records are the agents that keep conversations as JSON: one document, or one
// to a line. A folder is at one of keys; * stands for everything in a list.
var records = []struct {
	agent string
	files []string
	keys  []string
	dated bool // the file is one conversation, so its date is that conversation's
}{
	{"Codex", []string{"~/.codex/sessions/*/*/*/rollout-*.jsonl", "~/.codex/archived_sessions/rollout-*.jsonl"}, []string{"payload.cwd"}, true},
	{"Cursor", []string{"~/.cursor/chats/*/*/meta.json", "~/.config/cursor/chats/*/*/meta.json"}, []string{"cwd"}, true},
	{"Gemini", []string{"~/.gemini/projects.json"}, []string{"projects.@"}, false},
	{"Qwen Code", []string{"~/.qwen/projects/*/chats/*.jsonl"}, []string{"cwd"}, true},
	{"Copilot", []string{"~/.copilot/session-state/*/events.jsonl"}, []string{"data.context.cwd"}, true},
	{"Amp", []string{"~/.local/share/amp/threads/T-*.json"}, []string{"env.initial.trees.*.uri"}, true},
	{"Droid", []string{"~/.factory/sessions/*.jsonl", "~/.factory/sessions/*/*.jsonl"}, []string{"cwd"}, true},
	{"Goose", []string{"~/.local/share/goose/sessions/*.jsonl"}, []string{"working_dir"}, true},
	{"Crush", []string{"~/.local/share/crush/projects.json"}, []string{"projects.*.path"}, false},
	{"Kimi", []string{"~/.kimi-code/sessions/*/*/agents/main/wire.jsonl", "~/.kimi-code/sessions/*/*/state.json"}, []string{"cwd"}, true},
	{"Kimi", []string{"~/.kimi/kimi.json"}, []string{"work_dirs.*.path"}, false},
	{"Grok", []string{"~/.grok/sessions/*/*/summary.json"}, []string{"info.cwd"}, true},
	{"Continue", []string{"~/.continue/sessions/*-*.json"}, []string{"workspaceDirectory"}, true},
	{"Kiro", []string{"~/.kiro/sessions/*/sess_*/session.json", "~/.kiro/sessions/cli/*.json"}, []string{"cwd", "workspacePaths.*"}, true},
	{"Pi", []string{"~/.pi/agent/sessions/*/*.jsonl"}, []string{"cwd"}, true},
	{"Augment", []string{"~/.augment/sessions-v2/*/*.jsonl"}, []string{"cwd"}, true},
	{"OpenHands", []string{"~/.openhands/conversations/*/base_state.json"}, []string{"workspace.working_dir"}, true},
}

// databases are the agents that keep them in SQLite. A query that doesn't fit
// the version in use just finds nothing.
var databases = []struct{ agent, file, query string }{
	{"Codex", "~/.codex/state_*.sqlite", "select cwd as dir, max(updated_at) as last from threads group by cwd"},
	{"Antigravity", "~/.gemini/antigravity-cli/conversation_summaries.db", "select conversation_id as id, workspace_uris as dir, last_modified_time as last from conversation_summaries"},
	{"opencode", "$DATA/opencode/opencode.db", "select directory as dir, max(time_updated) as last from session group by directory"},
	{"opencode", "$DATA/opencode/opencode.db", "select directory as dir, max(time_updated) as last from session_v2 group by directory"},
	{"uji", "$DATA/uji/uji.db", "select directory as dir, max(time_updated) as last from sessions group by directory"},
	{"Goose", "~/.local/share/goose/sessions/sessions.db", "select working_dir as dir, max(updated_at) as last from sessions group by working_dir"},
	{"Cline", "~/.cline/data/db/sessions.db", "select cwd as dir, max(updated_at) as last from sessions group by cwd"},
}

// history of every agent on this computer. known are folders with projects,
// for agents that name a folder only by its hash or keep their log in it.
func agentVisits(known []string) []visit {
	var mu sync.Mutex
	var out []visit
	add := func(agent, dir, id string, last time.Time) {
		if dir = folderOf(dir); dir != "" {
			mu.Lock()
			out = append(out, visit{agent, dir, id, last})
			mu.Unlock()
		}
	}
	var jobs []func()
	for _, r := range records {
		for _, pattern := range r.files {
			for _, f := range glob(expand(pattern)) {
				jobs = append(jobs, func() {
					last := time.Time{}
					if r.dated {
						last = mtime(f)
					}
					for _, dir := range foldersIn(f, r.keys) {
						add(r.agent, dir, "", last)
					}
				})
			}
		}
	}
	data := envOr("XDG_DATA_HOME", filepath.Join(home(), ".local", "share"))
	for _, d := range databases {
		for _, f := range glob(expand(strings.Replace(d.file, "$DATA", data, 1))) {
			jobs = append(jobs, func() {
				for _, row := range sqlite(f, d.query) {
					id, _ := row["id"].(string)
					dir, _ := row["dir"].(string)
					add(d.agent, dir, id, anyTime(row["last"]))
				}
			})
		}
	}
	for _, f := range glob(claudeHome(), "projects", "*", "*.jsonl") {
		jobs = append(jobs, func() {
			for _, dir := range foldersIn(f, []string{"cwd"}) {
				add("Claude Code", dir, strings.TrimSuffix(filepath.Base(f), ".jsonl"), mtime(f))
			}
		})
	}
	for _, f := range glob(home(), ".copilot", "session-state", "*", "workspace.yaml") { // where it is now
		jobs = append(jobs, func() {
			text, _ := os.ReadFile(f)
			for line := range strings.Lines(string(text)) {
				if dir, ok := strings.CutPrefix(line, "cwd:"); ok {
					add("Copilot", strings.Trim(strings.TrimSpace(dir), `"'`), "", mtime(f))
				}
			}
		})
	}
	each(jobs, func(job func()) { job() })

	// The rest say it in a way that only a folder already known can answer.
	folders := map[string]bool{}
	for _, d := range known {
		folders[d] = true
	}
	for _, v := range out {
		folders[v.dir] = true
	}
	hashed := func(agent, pattern string, hash func(string) string) {
		by := map[string]string{}
		for d := range folders {
			by[hash(d)] = d
		}
		for _, f := range glob(expand(pattern)) {
			if root, err := os.ReadFile(filepath.Join(f, ".project_root")); err == nil {
				add(agent, strings.TrimSpace(string(root)), "", newestIn(f))
			} else if d := by[filepath.Base(f)]; d != "" {
				add(agent, d, "", newestIn(f))
			}
		}
	}
	hashed("Cursor", "~/.cursor/chats/*", func(d string) string { h := md5.Sum([]byte(d)); return hex.EncodeToString(h[:]) })
	hashed("Cursor", "~/.config/cursor/chats/*", func(d string) string { h := md5.Sum([]byte(d)); return hex.EncodeToString(h[:]) })
	hashed("Gemini", "~/.gemini/tmp/*", func(d string) string { h := sha256.Sum256([]byte(d)); return hex.EncodeToString(h[:]) })
	hashed("Qwen Code", "~/.qwen/tmp/*", func(d string) string { h := sha256.Sum256([]byte(d)); return hex.EncodeToString(h[:]) })
	for d := range maps.Clone(folders) {
		if t := mtime(filepath.Join(d, ".aider.chat.history.md")); !t.IsZero() {
			add("Aider", d, "", t)
		}
	}
	return out
}

func claudeHome() string { return envOr("CLAUDE_CONFIG_DIR", filepath.Join(home(), ".claude")) }

// newestIn is the last change to a folder of conversations.
func newestIn(dir string) time.Time {
	t := mtime(dir)
	for _, f := range append(glob(dir, "*"), glob(dir, "*", "*")...) {
		t = latest(t, mtime(f))
	}
	return t
}

// folderOf reads a folder as agents write it: a path, a file:// address, or a
// list of those. Anything else, and the home folder itself, is no project.
func folderOf(s string) string {
	var list []string
	if json.Unmarshal([]byte(s), &list) == nil {
		if len(list) == 0 {
			return ""
		}
		s = list[0]
	}
	if u, err := url.Parse(s); err == nil && u.Scheme == "file" {
		s = u.Path
	}
	if !filepath.IsAbs(s) || filepath.Clean(s) == "/" || filepath.Clean(s) == home() {
		return ""
	}
	return filepath.Clean(s)
}

// foldersIn looks through the start of a conversation for the folder it's in.
func foldersIn(file string, keys []string) []string {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	d := json.NewDecoder(f)
	for range 60 {
		var v any
		if d.Decode(&v) != nil {
			return nil
		}
		for _, k := range keys {
			if found := lookIn(v, strings.Split(k, ".")); len(found) > 0 {
				return found
			}
		}
	}
	return nil
}

func lookIn(v any, path []string) []string {
	if len(path) == 0 {
		if s, ok := v.(string); ok && s != "" {
			return []string{s}
		}
		return nil
	}
	switch v := v.(type) {
	case map[string]any:
		if path[0] == "@" { // the keys themselves
			var out []string
			for k := range v {
				out = append(out, k)
			}
			return out
		}
		return lookIn(v[path[0]], path[1:])
	case []any:
		var out []string
		if path[0] == "*" {
			for _, x := range v {
				out = append(out, lookIn(x, path[1:])...)
			}
		}
		return out
	}
	return nil
}

// sqlite asks a database something, with the program that comes with macOS and
// most Linux systems. It only reads.
func sqlite(file, query string) []map[string]any {
	out, err := runFor(10*time.Second, "", "sqlite3", "-init", os.DevNull, "-readonly", "-json", "-cmd", ".timeout 2000", "file:"+(&url.URL{Path: file}).EscapedPath()+"?mode=ro", query)
	var rows []map[string]any
	if err != nil || json.Unmarshal(out, &rows) != nil {
		return nil
	}
	return rows
}

// anyTime reads a time as seconds, milliseconds or text.
func anyTime(v any) time.Time {
	switch v := v.(type) {
	case float64:
		if v > 1e11 {
			v /= 1000
		}
		if v > 0 {
			return time.Unix(int64(v), 0)
		}
	case string:
		for _, form := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05"} {
			if t, err := time.Parse(form, v); err == nil {
				return t
			}
		}
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return anyTime(n)
		}
	}
	return time.Time{}
}

// scratchRE finds the numbered scratch folders that conversations mention.
var scratchRE = regexp.MustCompile(`/claude-\d+/s/(\d+)`)

// scratchOwners says which conversation each numbered scratch folder belongs
// to: the one that mentions it most.
func scratchOwners() map[string]string {
	var mu sync.Mutex
	most, owner := map[string]int{}, map[string]string{}
	each(glob(claudeHome(), "projects", "*", "*.jsonl"), func(file string) {
		f, err := os.Open(file)
		if err != nil {
			return
		}
		defer f.Close()
		count := map[string]int{}
		const overlap = 64 // so that nothing is missed where two pieces meet
		buf := make([]byte, 1<<20+overlap)
		kept := 0
		for {
			n, err := io.ReadFull(f, buf[kept:])
			piece := buf[:kept+n]
			if bytes.Contains(piece, []byte("/claude-")) {
				for _, m := range scratchRE.FindAllSubmatch(piece, -1) {
					count[string(m[1])]++
				}
			}
			if err != nil {
				break
			}
			kept = copy(buf, piece[len(piece)-overlap:])
		}
		id := strings.TrimSuffix(filepath.Base(file), ".jsonl")
		mu.Lock()
		for n, times := range count {
			if times > most[n] {
				most[n], owner[n] = times, id
			}
		}
		mu.Unlock()
	})
	return owner
}

// runFor runs a program that has to answer within a time, in a folder if given.
func runFor(limit time.Duration, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	late := time.AfterFunc(limit, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	if !late.Stop() && err != nil {
		return nil, fmt.Errorf("%s took too long", name)
	}
	if err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(bad.String()), "\n"); line != "" {
			return nil, fmt.Errorf("%s", line)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out.Bytes(), nil
}
