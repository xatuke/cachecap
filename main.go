// Command cachecap keeps package and build caches under a size limit per
// language, and keeps the parts your projects use most.
package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
)

const usageText = `cachecap keeps developer caches under a size you choose, and keeps what you use most.

  cachecap                       open the interactive screen
  cachecap status                show each language's caches, sizes and limits
  cachecap limit go 10GB         limit what's downloaded (or: limit total 40GB, limit go none)
  cachecap limit go builds 10GB  limit what's built (or: limit total builds 40GB)
  cachecap plan [language]       show what a trim would delete, and why
  cachecap trim [language]       delete down to the limits
  cachecap list <language>       list what is cached, most useful first (--all for everything)
  cachecap schedule on|off       trim by itself every 6 hours
  cachecap clean                 list what else fills the disk: agents' folders, Docker, simulators

Languages: %s
Settings:  %s
`

func main() {
	if err := cli(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "cachecap:", err)
		os.Exit(1)
	}
}

func cli(args []string) error {
	flags := map[string]bool{}
	var words []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flags[strings.TrimLeft(a, "-")] = true
		} else {
			words = append(words, a)
		}
	}
	cmdName := ""
	if len(words) > 0 {
		cmdName, words = words[0], words[1:]
	}
	if flags["help"] || flags["h"] || cmdName == "help" {
		fmt.Printf(usageText, strings.Join(languages, ", "), configPath())
		return nil
	}
	allowed := map[string][]string{"trim": {"scheduled", "force"}, "list": {"all"}}
	for f := range flags {
		if !slices.Contains(allowed[cmdName], f) {
			return fmt.Errorf("%s has no option --%s; see cachecap help", cmdName, f)
		}
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	switch cmdName {
	case "":
		if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) && os.Getenv("TERM") != "dumb" {
			return runTUI(c)
		}
		return status(c)
	case "status":
		return status(c)
	case "limit":
		return setLimit(c, words)
	case "plan", "trim":
		langs, err := langArgs(words)
		if err != nil {
			return err
		}
		return trim(c, langs, cmdName == "plan", flags["scheduled"], flags["force"])
	case "list":
		langs, err := langArgs(words)
		if err != nil || len(langs) == 0 {
			return cmp.Or(err, errors.New("say which language, such as: cachecap list go"))
		}
		return list(c, langs, flags["all"])
	case "clean":
		return cleanupList(c)
	case "schedule":
		return schedule(words)
	}
	return fmt.Errorf("no command %q; see cachecap help", cmdName)
}

func langArgs(words []string) (map[string]bool, error) {
	langs := map[string]bool{}
	for _, w := range words {
		if !slices.Contains(languages, w) {
			return nil, fmt.Errorf("unknown language %q; choose from %s", w, strings.Join(languages, ", "))
		}
		langs[w] = true
	}
	return langs, nil
}

func status(c Config) error {
	stores := loadStores(scanProjects(c.Projects, false), nil)
	fmt.Printf("%-28s %9s   %s\n", "", "Size", "Limit")
	row := func(name string, size, limit int64) {
		note := "none"
		if limit >= 0 {
			note = formatSize(limit)
			if size > limit {
				note += "  (over by " + formatSize(size-limit) + ")"
			}
		}
		fmt.Printf("%-28s %9s   %s\n", name, formatSize(size), note)
	}
	largest, most := "", int64(-1)
	for k, title := range limited {
		limits := c.limits(kind(k))
		var all int64
		bySize := map[string]int64{}
		mine := ofKind(stores, kind(k))
		for _, s := range mine {
			bySize[s.Lang] += s.Size()
			all += s.Size()
		}
		langs := slices.Clone(languages)
		slices.SortStableFunc(langs, func(a, b string) int { return cmp.Compare(bySize[b], bySize[a]) })
		if n := bySize[langs[0]]; n > most {
			largest, most = limitName(langs[0], kind(k)), n
		}
		slices.SortFunc(mine, func(a, b *Store) int { return cmp.Compare(b.Size(), a.Size()) })
		if k > 0 {
			fmt.Println()
		}
		row(title, all, limits.of("total"))
		for _, lang := range langs {
			if bySize[lang] == 0 && limits.of(lang) < 0 {
				continue
			}
			row("  "+lang, bySize[lang], limits.of(lang))
			for _, s := range mine {
				if s.Lang != lang || s.Size() == 0 {
					continue
				}
				note := ""
				if len(s.Entries) == 0 {
					note = "   measured only"
				}
				fmt.Printf("    %-24s %9s%s\n", s.Name, formatSize(s.Size()), note)
			}
		}
	}
	fmt.Println()
	switch {
	case !c.any():
		fmt.Println("No limits yet, so nothing is ever deleted. Set one: cachecap limit " + largest + " 10GB")
	case scheduled():
		fmt.Println("Trimming by itself every 6 hours. Log: " + logPath())
	default:
		fmt.Println("Trim with: cachecap trim   Or let it run by itself: cachecap schedule on")
	}
	return storeErrors(stores)
}

func storeErrors(stores []*Store) error {
	var errs []error
	for _, s := range stores {
		if s.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, s.Err))
		}
	}
	return errors.Join(errs...)
}

func setLimit(c Config, words []string) error {
	if len(words) < 2 {
		return errors.New("write it like: cachecap limit go 10GB")
	}
	lang, k := words[0], downloads
	if words = words[1:]; words[0] == "builds" {
		k, words = builds, words[1:]
	}
	size := strings.Join(words, "")
	if size == "" {
		return errors.New("write it like: cachecap limit go builds 10GB")
	}
	if lang != "total" {
		if _, err := langArgs([]string{lang}); err != nil {
			return err
		}
	}
	if size == "none" {
		size = ""
	} else if _, err := parseSize(size); err != nil {
		return err
	}
	c.limits(k)[lang] = size
	if size == "" {
		delete(c.limits(k), lang)
	}
	if err := c.save(); err != nil {
		return err
	}
	if size == "" {
		fmt.Printf("%s has no limit now.\n", limitName(lang, k))
		return nil
	}
	n, _ := parseSize(size)
	fmt.Printf("%s: limited to %s. See what that would delete: cachecap plan\n", limitName(lang, k), formatSize(n))
	return nil
}

func trim(c Config, langs map[string]bool, dry, background, force bool) error {
	if len(langs) > 0 {
		c = c.clone() // a total covers every language, so it needs a full run
		delete(c.Downloads, "total")
		delete(c.Builds, "total")
		for lang := range langs {
			if c.Downloads.of(lang) < 0 && c.Builds.of(lang) < 0 {
				return fmt.Errorf("%s has no limit; set one: cachecap limit %s 10GB", lang, lang)
			}
		}
	} else if !c.any() {
		return errors.New("no limits set, so there is nothing to do; set one: cachecap limit go 10GB")
	}
	now := time.Now()
	if background {
		fmt.Println(now.Format("2006-01-02 15:04"))
	}
	stores := loadStores(scanProjects(c.Projects, background), langs)
	p := makePlan(stores, c, now)

	for _, s := range stores {
		var mine []*Entry
		var size int64
		for _, e := range p.Drop {
			if e.Store == s {
				mine = append(mine, e)
				size += e.Size
			}
		}
		if len(mine) == 0 {
			continue
		}
		fmt.Printf("%s: %s of %s\n", s.Name, formatSize(size), formatSize(s.Size()))
		for _, line := range describe(mine, now) {
			fmt.Println("  " + line)
		}
		if why := s.inUse(); why != "" && dry {
			fmt.Printf("  A trim would skip this right now: %s.\n", why)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Over)) {
		fmt.Printf("%s would stay %s over its limit: the rest was used in the last %s, or can't be deleted.\n", name, formatSize(p.Over[name]), c.KeepRecent)
	}
	if len(p.Drop) == 0 {
		fmt.Println("Nothing to delete.")
		return storeErrors(stores)
	}
	if dry {
		var size int64
		for _, e := range p.Drop {
			size += e.Size
		}
		fmt.Printf("\nA trim would free %s. Nothing was deleted.\n", formatSize(size))
		return storeErrors(stores)
	}
	findBirths(p.Drop)
	r := p.apply(now, force, nil)
	h := loadHistory()
	h.check(stores)
	h.record(r.Gone, now)
	histErr := h.save()
	for name, why := range r.Skipped {
		fmt.Printf("Skipped %s: %s.\n", name, why)
	}
	fmt.Printf("\nFreed %s (%s items).\n", formatSize(r.Freed), formatCount(r.Count))
	return errors.Join(storeErrors(stores), errors.Join(r.Errors...), histErr)
}

func list(c Config, langs map[string]bool, all bool) error {
	now := time.Now()
	stores := loadStores(scanProjects(c.Projects, false), langs)
	var entries []*Entry
	unnamed := 0
	for _, s := range stores {
		for _, e := range s.Entries {
			if e.Name == "" {
				unnamed++
			} else {
				entries = append(entries, e)
			}
		}
	}
	slices.SortFunc(entries, func(a, b *Entry) int {
		return cmp.Or(cmp.Compare(b.score(now), a.score(now)), cmp.Compare(b.Size, a.Size), cmp.Compare(a.Name, b.Name))
	})
	const some = 40
	for i, e := range entries {
		if i == some && !all {
			fmt.Printf("%8s  and %s more; add --all to see them\n", "", formatCount(len(entries)-some))
			break
		}
		fmt.Printf("%8s  %s  (%s)\n", formatSize(e.Size), e.Name, e.why(now))
	}
	if unnamed > 0 {
		fmt.Printf("%8s  plus %s unnamed build files, kept by last use\n", "", formatCount(unnamed))
	}
	return storeErrors(stores)
}

func schedule(words []string) error {
	switch strings.Join(words, " ") {
	case "on":
		if err := scheduleOn(); err != nil {
			return err
		}
		fmt.Println("On: cachecap trims every 6 hours. Log: " + logPath())
	case "off":
		if err := scheduleOff(); err != nil {
			return err
		}
		fmt.Println("Off: cachecap only trims when you run it.")
	default:
		return errors.New("write it like: cachecap schedule on")
	}
	return nil
}
