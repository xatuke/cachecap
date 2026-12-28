package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

type Config struct {
	// KeepRecent protects anything used this recently, even over the limit.
	KeepRecent string `toml:"keep_recent"`
	// Projects are the folders searched for lockfiles.
	Projects []string `toml:"projects"`
	// Downloaded packages and build output each have their own limits.
	Downloads Limits `toml:"downloads"`
	Builds    Limits `toml:"builds"`

	// From before builds had limits of their own.
	OldTotal  string `toml:"total,omitempty"`
	OldLimits Limits `toml:"limits,omitempty"`
}

// Limits is language -> size. "total" caps them all together, after their own.
type Limits map[string]string

// of returns the limit for a language, or -1 when none is set.
func (l Limits) of(lang string) int64 {
	if l[lang] == "" {
		return -1
	}
	n, err := parseSize(l[lang])
	if err != nil {
		return -1 // loadConfig has rejected these already
	}
	return n
}

// kind is which of the two a cache holds.
type kind int

const (
	downloads kind = iota
	builds
	cleanup // picked by hand, so without limits
)

var kinds = [3]string{"downloads", "builds", "clean up"}

// limited are the kinds that have limits.
var limited = kinds[:cleanup]

func (c Config) limits(k kind) Limits {
	switch k {
	case downloads:
		return c.Downloads
	case builds:
		return c.Builds
	}
	return nil
}

func (c Config) any() bool { return len(c.Downloads)+len(c.Builds) > 0 }

func (c Config) clone() Config {
	c.Downloads, c.Builds = maps.Clone(c.Downloads), maps.Clone(c.Builds)
	return c
}

// limitName names a language's limit where both kinds are listed.
func limitName(lang string, k kind) string {
	if k == builds {
		return lang + " builds"
	}
	return lang
}

func defaultConfig() Config {
	return Config{KeepRecent: "24h", Projects: []string{"~"}, Downloads: Limits{}, Builds: Limits{}}
}

func xdgDir(env, fallback string) string {
	if d := os.Getenv(env); filepath.IsAbs(d) {
		return filepath.Join(d, "cachecap")
	}
	return filepath.Join(home(), fallback, "cachecap")
}

func configPath() string { return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "config.toml") }
func stateDir() string   { return xdgDir("XDG_STATE_HOME", ".local/state") }

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cachecap: cannot find your home folder:", err)
		os.Exit(1)
	}
	return h
}

func expand(p string) string {
	if p == "~" {
		return home()
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home(), rest)
	}
	return p
}

func loadConfig() (Config, error) {
	c := defaultConfig()
	md, err := toml.DecodeFile(configPath(), &c)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("%s: %w", configPath(), err)
	}
	// A misspelt setting must not be ignored: the user would think a limit is on.
	if u := md.Undecoded(); len(u) > 0 {
		return c, fmt.Errorf("%s: unknown setting %q", configPath(), u[0].String())
	}
	if len(c.Downloads) == 0 && c.OldLimits != nil {
		c.Downloads = c.OldLimits
	}
	if c.OldTotal != "" && c.Downloads["total"] == "" {
		c.Downloads["total"] = c.OldTotal
	}
	c.OldTotal, c.OldLimits = "", nil
	for k, name := range limited {
		for lang, size := range c.limits(kind(k)) {
			if lang != "total" && !slices.Contains(languages, lang) {
				return c, fmt.Errorf("%s: unknown language %q under %s; choose from %s", configPath(), lang, name, strings.Join(languages, ", "))
			}
			if _, err := parseSize(size); err != nil {
				return c, fmt.Errorf("%s: %s limit for %s: %w", configPath(), name, lang, err)
			}
		}
	}
	if _, err := parseAge(c.KeepRecent); err != nil {
		return c, fmt.Errorf("%s: keep_recent: %w", configPath(), err)
	}
	return c, nil
}

func (c Config) save() error {
	var b strings.Builder
	b.WriteString("# cachecap settings. `cachecap limit <language> <size>` edits this file.\n")
	if err := toml.NewEncoder(&b).Encode(c); err != nil {
		return err
	}
	return writeFileAtomic(configPath(), []byte(b.String()), 0o644)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cachecap-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err2 := tmp.Close(); err == nil {
		err = err2
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (c Config) keepRecent() time.Duration {
	d, _ := parseAge(c.KeepRecent)
	return d
}
