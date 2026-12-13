package olcrtc

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var nativeInterfaceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)

type nativeInterfaceCounters struct {
	rx uint64
	tx uint64
}

func (c nativeInterfaceCounters) total() (uint64, error) {
	if c.tx > ^uint64(0)-c.rx {
		return 0, errors.New("OlcRTC interface traffic counter overflow")
	}
	return c.rx + c.tx, nil
}

// readNativeInterfaceCounters reads only an explicitly assigned local
// interface. The future isolation owner must establish and retain that
// assignment; an interface index alone does not establish ownership.
// The caller supplies the sysfs root for tests. This function does not
// configure interfaces, change routing or modify the host firewall.
func readNativeInterfaceCounters(root, name string, expectedIndex uint64) (nativeInterfaceCounters, error) {
	var result nativeInterfaceCounters
	if !filepath.IsAbs(root) || !nativeInterfaceName.MatchString(name) || expectedIndex == 0 {
		return result, errors.New("invalid OlcRTC interface identity")
	}
	base := filepath.Join(root, name)
	readNumber := func(path string) (uint64, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return 0, err
		}
		return strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	}
	checkIndex := func() bool {
		index, err := readNumber(filepath.Join(base, "ifindex"))
		return err == nil && index == expectedIndex
	}
	if !checkIndex() {
		return result, errors.New("OlcRTC interface identity is no longer available")
	}
	rx, err := readNumber(filepath.Join(base, "statistics", "rx_bytes"))
	if err != nil {
		return result, errors.New("OlcRTC receive counter unavailable")
	}
	tx, err := readNumber(filepath.Join(base, "statistics", "tx_bytes"))
	if err != nil {
		return result, errors.New("OlcRTC transmit counter unavailable")
	}
	if !checkIndex() {
		return result, errors.New("OlcRTC interface identity changed during measurement")
	}
	result = nativeInterfaceCounters{rx: rx, tx: tx}
	if _, err := result.total(); err != nil {
		return nativeInterfaceCounters{}, err
	}
	return result, nil
}
