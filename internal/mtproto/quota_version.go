package mtproto

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var telemtVersionPattern = regexp.MustCompile(`([0-9]+)\.([0-9]+)\.([0-9]+)`)

type quotaVersionCache struct {
	sync.Mutex
	path    string
	info    os.FileInfo
	err     error
	retryAt time.Time
}

var calendarQuotaVersion quotaVersionCache

func validateCalendarQuotaVersion(output string) error {
	match := telemtVersionPattern.FindStringSubmatch(output)
	if len(match) != 4 {
		return fmt.Errorf("mtproto: unknown Telemt version; calendar quotas require 3.5.15+")
	}
	major, e1 := strconv.Atoi(match[1])
	minor, e2 := strconv.Atoi(match[2])
	patch, e3 := strconv.Atoi(match[3])
	if e1 != nil || e2 != nil || e3 != nil {
		return fmt.Errorf("mtproto: invalid Telemt version")
	}
	if major < 3 || major == 3 && (minor < 5 || minor == 5 && patch < 15) {
		return fmt.Errorf("mtproto: Telemt %s does not support calendar quotas; update to 3.5.15+", match[0])
	}
	return nil
}

func sameVersionBinary(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// The official updater replaces the binary atomically. Cache only against the
// observed filesystem identity; an upgrade or rollback triggers a new probe.
func (c *quotaVersionCache) check(path string, probe func(string) (string, error)) error {
	c.Lock()
	defer c.Unlock()
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("mtproto: stat Telemt binary: %w", err)
	}
	if c.path == path && sameVersionBinary(c.info, info) && (c.err == nil || time.Now().Before(c.retryAt)) {
		return c.err
	}
	output, err := probe(path)
	if err != nil {
		err = fmt.Errorf("mtproto: verify Telemt >= 3.5.15 for calendar quotas: %w", err)
	} else {
		err = validateCalendarQuotaVersion(output)
	}
	after, statErr := os.Stat(path)
	if statErr != nil || !sameVersionBinary(info, after) {
		return fmt.Errorf("mtproto: Telemt binary changed during version check; retry")
	}
	c.path, c.info, c.err = path, after, err
	c.retryAt = time.Now().Add(30 * time.Second)
	return err
}

func checkTelemtQuotaPeriodVersion(inst Instance) error {
	if !slices.ContainsFunc(inst.Secrets, func(e SecretEntry) bool { return e.QuotaPeriod != "" }) {
		return nil
	}
	return calendarQuotaVersion.check(GetBinaryPath(), func(path string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, path, "--version").Output()
		return strings.TrimSpace(string(out)), err
	})
}
