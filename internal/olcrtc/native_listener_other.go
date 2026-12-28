//go:build !linux

package olcrtc

func nativeProcessOwnsLoopbackListener(pid, port int) bool {
	return false
}
