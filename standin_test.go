package main

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// The tests are also the program that stands in for a server at work. The
// system's own sleep won't run under another name on every Linux.
func TestMain(m *testing.M) {
	if os.Getenv("CACHECAP_STAND_IN") != "" {
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func standIn(t *testing.T, dir, program string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(program, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "CACHECAP_STAND_IN=1")
	return cmd
}
