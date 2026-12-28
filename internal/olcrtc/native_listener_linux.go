//go:build linux

package olcrtc

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func nativeProcessOwnsLoopbackListener(pid, port int) bool {
	if pid < 1 || port < 1 || port > 65535 {
		return false
	}
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "net", "tcp"))
	if err != nil {
		return false
	}
	inodes := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n")[1:] {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		address := strings.Split(fields[1], ":")
		if len(address) != 2 || address[0] != "0100007F" {
			continue
		}
		value, err := strconv.ParseUint(address[1], 16, 16)
		if err == nil && int(value) == port {
			inodes[fields[9]] = true
		}
	}
	if len(inodes) == 0 {
		return false
	}
	fdRoot := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	fds, err := os.ReadDir(fdRoot)
	if err != nil {
		return false
	}
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(fdRoot, fd.Name()))
		if err == nil && strings.HasPrefix(target, "socket:[") && strings.HasSuffix(target, "]") {
			inode := strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")
			if inodes[inode] {
				return true
			}
		}
	}
	return false
}
