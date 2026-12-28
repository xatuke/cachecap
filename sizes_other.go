//go:build !darwin

package main

import "time"

func readSizes(string, func(string, bool, int64, time.Time)) bool { return false }
