package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const label = "cachecap.trim"

// Settings that move a cache. Background jobs don't get the shell's
// environment, so the schedule carries a copy.
var cacheEnv = []string{
	"npm_config_cache", "BUN_INSTALL", "BUN_INSTALL_CACHE_DIR", "PIP_CACHE_DIR", "UV_CACHE_DIR", "GOPATH", "GOMODCACHE",
	"GOCACHE", "GOENV", "CARGO_HOME", "GRADLE_USER_HOME", "HOMEBREW_CACHE", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME",
}

func schedulePath() string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home(), "Library", "LaunchAgents", label+".plist")
	}
	return filepath.Join(filepath.Dir(xdgDir("XDG_CONFIG_HOME", ".config")), "systemd", "user", label+".timer")
}

func logPath() string { return filepath.Join(stateDir(), "trim.log") }

func scheduled() bool {
	_, err := os.Stat(schedulePath())
	return err == nil
}

func scheduleOn() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.Contains(exe, "go-build") {
		return errors.New("build cachecap first; `go run` leaves no program to schedule")
	}
	if err := os.MkdirAll(stateDir(), 0o755); err != nil {
		return err
	}
	if runtime.GOOS != "darwin" {
		return systemdOn(exe)
	}
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var env strings.Builder
	for _, k := range cacheEnv {
		if v := os.Getenv(k); v != "" {
			fmt.Fprintf(&env, "\t\t<key>%s</key><string>%s</string>\n", k, esc(v))
		}
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key>
	<array><string>%s</string><string>trim</string><string>--scheduled</string></array>
	<key>EnvironmentVariables</key>
	<dict>
%s	</dict>
	<key>StartInterval</key><integer>21600</integer>
	<key>ProcessType</key><string>Background</string>
	<key>LowPriorityIO</key><true/>
	<key>StandardOutPath</key><string>%s</string>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, label, esc(exe), env.String(), esc(logPath()), esc(logPath()))
	if err := writeFileAtomic(schedulePath(), []byte(plist), 0o644); err != nil {
		return err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	_ = exec.Command("launchctl", "bootout", domain+"/"+label).Run() // not loaded the first time
	return run("launchctl", "bootstrap", domain, schedulePath())
}

func systemdOn(exe string) error {
	var env strings.Builder
	for _, k := range cacheEnv {
		if v := os.Getenv(k); v != "" {
			fmt.Fprintf(&env, "Environment=%q\n", k+"="+v)
		}
	}
	service := fmt.Sprintf("[Unit]\nDescription=Keep developer caches under their limits\n\n[Service]\nType=oneshot\nNice=19\nIOSchedulingClass=idle\n%sExecStart=%q trim --scheduled\nStandardOutput=append:%s\nStandardError=append:%s\n", env.String(), exe, logPath(), logPath())
	timer := "[Unit]\nDescription=Keep developer caches under their limits\n\n[Timer]\nOnStartupSec=15min\nOnUnitActiveSec=6h\n\n[Install]\nWantedBy=timers.target\n"
	if err := writeFileAtomic(strings.TrimSuffix(schedulePath(), ".timer")+".service", []byte(service), 0o644); err != nil {
		return err
	}
	if err := writeFileAtomic(schedulePath(), []byte(timer), 0o644); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	return run("systemctl", "--user", "enable", "--now", label+".timer")
}

func scheduleOff() error {
	if !scheduled() {
		return nil
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), label)).Run()
	} else {
		if err := run("systemctl", "--user", "disable", "--now", label+".timer"); err != nil {
			return err
		}
		_ = os.Remove(strings.TrimSuffix(schedulePath(), ".timer") + ".service")
	}
	if err := os.Remove(schedulePath()); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func run(name string, args ...string) error {
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
