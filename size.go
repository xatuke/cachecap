package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// parseSize reads sizes such as "10GB", "500 MB" or "2GiB". Like Finder and
// disk makers, GB means 1000^3; GiB means 1024^3.
func parseSize(s string) (int64, error) {
	t := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
	i := strings.IndexFunc(t, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i < 0 {
		return 0, fmt.Errorf("%q needs a unit, such as 10GB or 500MB", s)
	}
	units := map[string]float64{
		"B": 1, "K": 1e3, "KB": 1e3, "M": 1e6, "MB": 1e6, "G": 1e9, "GB": 1e9, "T": 1e12, "TB": 1e12,
		"KIB": 1 << 10, "MIB": 1 << 20, "GIB": 1 << 30, "TIB": 1 << 40,
	}
	n, err := strconv.ParseFloat(t[:i], 64)
	unit, ok := units[t[i:]]
	if err != nil || !ok {
		return 0, fmt.Errorf("%q is not a size; write it like 10GB or 500MB", s)
	}
	return int64(n * unit), nil
}

func formatSize(n int64) string {
	f := float64(n)
	switch {
	case f >= 1e12:
		return trimZero(f/1e12) + " TB"
	case f >= 1e9:
		return trimZero(f/1e9) + " GB"
	case f >= 1e6:
		return fmt.Sprintf("%.0f MB", f/1e6)
	case f >= 1e3:
		return fmt.Sprintf("%.0f KB", f/1e3)
	}
	return fmt.Sprintf("%d B", n)
}

func trimZero(f float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(f, 'f', 1, 64), ".0")
}

// parseAge reads durations such as "24h" or "3d".
func parseAge(s string) (time.Duration, error) {
	if d, ok := strings.CutSuffix(strings.TrimSpace(s), "d"); ok {
		n, err := strconv.ParseFloat(d, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%q is not a length of time; write it like 24h or 3d", s)
		}
		return time.Duration(n * 24 * float64(time.Hour)), nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%q is not a length of time; write it like 24h or 3d", s)
	}
	return d, nil
}

func formatAge(d time.Duration) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch h := d.Hours(); {
	case h < 1:
		return "under an hour"
	case h < 48:
		return plural(int(h), "hour")
	case h < 24*60:
		return plural(int(h/24), "day")
	default:
		return plural(int(h/24/30), "month")
	}
}
