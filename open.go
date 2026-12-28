package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// opened is every file and working folder that this person's programs have
// open, sorted. Like processes, it's read once per scan and before deleting.
var opened struct {
	sync.Mutex
	files []openFile
	read  bool
	known bool
}

type openFile struct{ path, by string }

// openIn names a program that has something open in a folder. It's not known
// when the computer won't say.
func openIn(dir string) (by string, known bool) {
	opened.Lock()
	defer opened.Unlock()
	if !opened.read {
		opened.files, opened.known = listOpen()
		opened.read = true
		slices.SortFunc(opened.files, func(a, b openFile) int { return strings.Compare(a.path, b.path) })
	}
	dir = realPath(dir)
	for _, p := range []string{dir, dir + "/"} { // the folder itself, then what's in it
		i, _ := slices.BinarySearchFunc(opened.files, p, func(f openFile, p string) int { return strings.Compare(f.path, p) })
		if i < len(opened.files) && (opened.files[i].path == dir || strings.HasPrefix(opened.files[i].path, dir+"/")) {
			return opened.files[i].by, true
		}
	}
	return "", opened.known
}

func refreshOpen() {
	opened.Lock()
	opened.read = false
	opened.Unlock()
}

func listOpen() ([]openFile, bool) {
	var out []openFile
	me := strconv.Itoa(os.Getpid())
	// The scan itself has git look into these folders at the same time.
	ours := func(pid, parent, by string) bool { return pid == me || parent == me && by == "git" }
	add := func(path, by string) {
		if strings.HasPrefix(path, "/") && !strings.HasPrefix(by, "mdworker") { // Spotlight reads everything
			out = append(out, openFile{strings.TrimSuffix(path, " (deleted)"), by})
		}
	}
	if runtime.GOOS == "linux" {
		for _, p := range glob("/proc", "[0-9]*") {
			name, _ := os.ReadFile(filepath.Join(p, "comm"))
			stat, _ := os.ReadFile(filepath.Join(p, "stat")) // "12 (name) S 11 ..."
			parent := ""
			if f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:])); len(f) > 1 {
				parent = f[1]
			}
			if ours(filepath.Base(p), parent, strings.TrimSpace(string(name))) {
				continue
			}
			for _, link := range append(glob(p, "fd", "*"), filepath.Join(p, "cwd"), filepath.Join(p, "exe")) {
				if to, err := os.Readlink(link); err == nil {
					add(to, strings.TrimSpace(string(name)))
				}
			}
		}
		return out, true
	}
	// It reports failure when even one program can't be read, so go by what it says.
	list, _ := exec.Command("lsof", "-w", "-n", "-P", "-u", strconv.Itoa(os.Getuid()), "-FpRcn").Output()
	pid, parent, by := "", "", ""
	for line := range strings.Lines(string(list)) {
		switch line = strings.TrimSuffix(line, "\n"); line[:min(1, len(line))] {
		case "p":
			pid, parent = line[1:], ""
		case "R":
			parent = line[1:]
		case "c":
			by = line[1:]
		case "n":
			if !ours(pid, parent, by) {
				add(line[1:], by)
			}
		}
	}
	return out, len(out) > 0
}
