package service

import (
	"os"
	"strings"
	"sync"
	"time"
)

// Cache only small summaries, not the lists themselves. The file identity
// changes on every atomic rename; same-size replacements are not missed.
// A short TTL also bounds stale results after an external in-place edit.
type antiDPICacheSummary struct {
	info        os.FileInfo
	checkedAt   time.Time
	ipv4, ipv6  int
	hash        string
	lastSuccess time.Time
	lastAttempt time.Time
	message     string
}

var (
	antiDPISummaryMu sync.Mutex
	antiDPISummaries = map[string]antiDPICacheSummary{}
)

func antiDPISummarizeCache(path string) (antiDPICacheSummary, error) {
	before, err := os.Stat(path)
	if os.IsNotExist(err) {
		antiDPISummaryMu.Lock()
		delete(antiDPISummaries, path)
		antiDPISummaryMu.Unlock()
		return antiDPICacheSummary{}, nil
	}
	if err != nil {
		return antiDPICacheSummary{}, err
	}
	antiDPISummaryMu.Lock()
	cached, ok := antiDPISummaries[path]
	antiDPISummaryMu.Unlock()
	if ok && time.Since(cached.checkedAt) < time.Minute && os.SameFile(before, cached.info) &&
		before.Size() == cached.info.Size() && before.ModTime().Equal(cached.info.ModTime()) {
		return cached, nil
	}
	cache, err := readAntiDPICacheAt(path)
	if err != nil {
		return antiDPICacheSummary{}, err
	}
	summary := antiDPICacheSummary{
		info: before, checkedAt: time.Now(), hash: cache.Hash,
		lastSuccess: cache.LastSuccess, lastAttempt: cache.LastAttempt, message: cache.Error,
	}
	for _, entry := range cache.Entries {
		if strings.ContainsRune(entry, ':') {
			summary.ipv6++
		} else {
			summary.ipv4++
		}
	}
	after, err := os.Stat(path)
	if err == nil && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) {
		antiDPISummaryMu.Lock()
		if len(antiDPISummaries) >= 32 {
			clear(antiDPISummaries)
		}
		antiDPISummaries[path] = summary
		antiDPISummaryMu.Unlock()
	}
	return summary, nil
}
