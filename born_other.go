//go:build !darwin

package main

import (
	"io/fs"
	"time"
)

// Linux doesn't report when a file was created here; its last change is close.
func birth(fi fs.FileInfo) time.Time { return fi.ModTime() }
