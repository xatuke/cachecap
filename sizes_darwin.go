package main

import (
	"encoding/binary"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// What to ask about each file; see getattrlistbulk(2) and sys/attr.h.
const (
	sysGetattrlistbulk = 461
	attrName           = 0x00000001
	attrType           = 0x00000008
	attrModified       = 0x00000400
	attrError          = 0x20000000
	attrReturned       = 0x80000000
	attrLinks          = 0x00000001
	attrAllocated      = 0x00000004
	typeDir            = 2
)

var sizeBuffers = sync.Pool{New: func() any { b := make([]byte, 128<<10); return &b }}

// readSizes reports everything in a folder with its size on disk. macOS tells
// this for a whole folder at once, which takes a fraction of the time of asking
// about each file. It returns false when this disk can't do that.
func readSizes(dir string, found func(name string, isDir bool, size int64, changed time.Time)) bool {
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer syscall.Close(fd)
	want := struct {
		count, _                       uint16
		common, volume, dir, file, two uint32
	}{count: 5, common: attrReturned | attrError | attrName | attrType | attrModified, file: attrLinks | attrAllocated}
	pooled := sizeBuffers.Get().(*[]byte)
	defer sizeBuffers.Put(pooled)
	buf := *pooled
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(buf[at:]) }
	u64 := func(at int) int64 { return int64(binary.LittleEndian.Uint64(buf[at:])) }
	for first := true; ; first = false {
		n, _, e := syscall.Syscall6(sysGetattrlistbulk, uintptr(fd), uintptr(unsafe.Pointer(&want)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
		if e == syscall.EINTR {
			continue
		}
		if e != 0 {
			return !first // part of it is better than counting that part twice
		}
		if n == 0 {
			return true
		}
		at := 0
		for range int(n) {
			next := at + int(u32(at))
			common, file := u32(at+4), u32(at+16)
			p := at + 24
			var name string
			var kind uint32
			var changed time.Time
			links, size := uint32(1), int64(0)
			if common&attrError != 0 {
				p += 4
			}
			if common&attrName != 0 {
				from := p + int(int32(u32(p)))
				name = string(buf[from : from+int(u32(p+4))-1]) // without the zero at its end
				p += 8
			}
			if common&attrType != 0 {
				kind = u32(p)
				p += 4
			}
			if common&attrModified != 0 {
				changed = time.Unix(u64(p), u64(p+8))
				p += 16
			}
			if file&attrLinks != 0 {
				links = u32(p)
				p += 4
			}
			if file&attrAllocated != 0 {
				size = u64(p)
			}
			if name != "" {
				found(name, kind == typeDir, size/int64(max(links, 1)), changed)
			}
			at = next
		}
	}
}
