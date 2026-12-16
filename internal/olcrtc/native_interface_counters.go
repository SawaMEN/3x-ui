package olcrtc

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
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

// Rates are bytes per second on the room's dedicated host-side veth.
// Host RX is room-originated (up); host TX is room-bound (down).
// Each room entry belongs to one generation, so fresh starts never inherit
// a previous generation's counter baseline. Rates are transient UI data.
type nativeWireRate struct {
	at        time.Time
	counters  nativeInterfaceCounters
	up, down  float64
	available bool
}

func (r *nativeWireRate) observe(counts nativeInterfaceCounters, now time.Time) {
	if r.at.IsZero() || counts.rx < r.counters.rx || counts.tx < r.counters.tx {
		*r = nativeWireRate{at: now, counters: counts}
		return
	}
	elapsed := now.Sub(r.at)
	// A second checkpoint during an edit or shutdown is not a new speed
	// interval. Retain the prior baseline for the next periodic sample.
	if elapsed < time.Second {
		return
	}
	r.up = float64(counts.rx-r.counters.rx) / elapsed.Seconds()
	r.down = float64(counts.tx-r.counters.tx) / elapsed.Seconds()
	r.counters, r.at, r.available = counts, now, true
}

func (r nativeWireRate) fresh(now time.Time) bool {
	age := now.Sub(r.at)
	return r.available && age >= 0 && age <= 45*time.Second
}
