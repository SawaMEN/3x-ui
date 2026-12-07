package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
)

const antiDPISourcesKey = "antiDPISourcesV1"

type AntiDPISourceSettings struct {
	Auto          bool     `json:"auto"`
	IntervalHours int      `json:"intervalHours"`
	TSPU          bool     `json:"tspu"`
	Gov           bool     `json:"gov"`
	Countries     []string `json:"countries"`
	GeoAction     string   `json:"geoAction"`
	GeoNew        bool     `json:"geoNew"`
}

type antiDPICache struct {
	Entries      []string  `json:"entries"`
	Hash         string    `json:"hash"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"lastModified,omitempty"`
	LastSuccess  time.Time `json:"lastSuccess"`
	LastAttempt  time.Time `json:"lastAttempt"`
	Error        string    `json:"error,omitempty"`
}

type AntiDPISourceStatus struct {
	antidpi.Source
	IPv4        int       `json:"ipv4"`
	IPv6        int       `json:"ipv6"`
	Hash        string    `json:"hash,omitempty"`
	LastSuccess time.Time `json:"lastSuccess"`
	LastAttempt time.Time `json:"lastAttempt"`
	Error       string    `json:"error,omitempty"`
	CanRollback bool      `json:"canRollback"`
	Enabled     bool      `json:"enabled"`
	NextAttempt time.Time `json:"nextAttempt"`
}

type AntiDPIStatus struct {
	Settings         AntiDPISourceSettings   `json:"settings"`
	Sources          []AntiDPISourceStatus   `json:"sources"`
	Refreshing       bool                    `json:"refreshing"`
	Runtime          AntiDPIRuntime          `json:"runtime"`
	Policy           AntiDPIPolicyState      `json:"policy"`
	EligiblePorts    []int                   `json:"eligiblePorts"`
	DomesticBlock    bool                    `json:"domesticBlock"`
	DomesticPolicy   DomesticBlockPolicy     `json:"domesticPolicy"`
	DomesticInbounds []DomesticInboundOption `json:"domesticInbounds"`
}

var (
	antiDPISourceMu        sync.Mutex
	antiDPISettingsMu      sync.Mutex
	errAntiDPICorruptCache = errors.New("invalid Anti-DPI cache")
)

func readAntiDPISourceSettings() (AntiDPISourceSettings, error) {
	settings := AntiDPISourceSettings{}
	raw, err := firewallSetting(antiDPISourcesKey, `{"auto":false,"intervalHours":6,"tspu":true,"gov":true}`)
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return settings, err
	}
	return normalizeAntiDPISettings(settings)
}

func validateAntiDPISettings(settings AntiDPISourceSettings) error {
	_, err := normalizeAntiDPISettings(settings)
	return err
}

func normalizeAntiDPISettings(settings AntiDPISourceSettings) (AntiDPISourceSettings, error) {
	var err error
	settings.Countries, err = antidpi.NormalizeCountries(settings.Countries)
	if err != nil {
		return settings, err
	}
	if settings.GeoAction == "" {
		settings.GeoAction = "deny"
	}
	if settings.GeoAction != "deny" && settings.GeoAction != "allow" {
		return settings, fmt.Errorf("invalid GeoIP action")
	}
	if settings.GeoNew && (settings.GeoAction != "deny" || len(settings.Countries) == 0) {
		return settings, fmt.Errorf("GeoIP new connections require a nonempty country deny list")
	}
	if settings.IntervalHours < 1 || settings.IntervalHours > 168 {
		return settings, fmt.Errorf("update interval must be 1..168 hours")
	}
	if settings.Auto && !settings.TSPU && !settings.Gov && len(settings.Countries) == 0 {
		return settings, fmt.Errorf("select at least one source for automatic updates")
	}
	return settings, nil
}

func SaveAntiDPISourceSettings(settings AntiDPISourceSettings) error {
	settings, err := normalizeAntiDPISettings(settings)
	if err != nil {
		return err
	}
	// Serialize port-policy validation with policy changes and runtime updates.
	firewallMu.Lock()
	defer firewallMu.Unlock()
	if settings.GeoNew {
		policy, err := readAntiDPIPolicy()
		if err != nil {
			return err
		}
		if len(policy.Current.Ports) == 0 {
			return fmt.Errorf("select inbound ports explicitly before enabling GeoIP new connections")
		}
	}
	antiDPISettingsMu.Lock()
	defer antiDPISettingsMu.Unlock()
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return (&SettingService{}).setString(antiDPISourcesKey, string(raw))
}

func antiDPICachePath(id string) string {
	return filepath.Join(config.GetDBFolderPath(), "anti-dpi", id+".json")
}

func readAntiDPICache(id string) (antiDPICache, error) {
	return readAntiDPICacheAt(antiDPICachePath(id))
}

func readAntiDPICacheAt(path string) (antiDPICache, error) {
	var cache antiDPICache
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return cache, nil
	}
	if err != nil {
		return cache, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, antidpi.MaxSourceBytes+1))
	if err != nil {
		return cache, err
	}
	if len(data) > antidpi.MaxSourceBytes {
		return cache, fmt.Errorf("%w: size limit", errAntiDPICorruptCache)
	}
	if err := json.Unmarshal(data, &cache); err != nil {
		return cache, fmt.Errorf("%w: %w", errAntiDPICorruptCache, err)
	}
	if len(cache.Entries) > antidpi.MaxSourceEntries {
		return cache, fmt.Errorf("%w: entry limit", errAntiDPICorruptCache)
	}
	if (len(cache.Entries) == 0 && cache.Hash != "") || (len(cache.Entries) > 0 && cache.Hash != antidpi.SourceHash(cache.Entries)) {
		return cache, fmt.Errorf("%w: checksum mismatch", errAntiDPICorruptCache)
	}
	return cache, nil
}

// Publish complete metadata and entries together. Failed downloads leave
// the previous accepted list intact; no firewall state is modified here.
func writeAntiDPICache(id string, cache antiDPICache) error {
	return writeAntiDPICacheAt(antiDPICachePath(id), cache)
}

func writeAntiDPICacheAt(path string, cache antiDPICache) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".source-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(cache); err != nil {
		_ = f.Close()
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	if info.Size() > antidpi.MaxSourceBytes {
		_ = f.Close()
		return fmt.Errorf("cache exceeds size limit")
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func allAntiDPISources(settings AntiDPISourceSettings) []antidpi.Source {
	return append(antidpi.Sources(), antidpi.CountrySources(settings.Countries)...)
}

func antiDPISourceEnabled(settings AntiDPISourceSettings, id string) bool {
	switch id {
	case "tspublock":
		return settings.TSPU
	case "govips":
		return settings.Gov
	default:
		return antidpi.CountrySourceFamily(id) != 0
	}
}

func GetAntiDPIStatus() (AntiDPIStatus, error) {
	settings, err := readAntiDPISourceSettings()
	status := AntiDPIStatus{Settings: settings, Sources: []AntiDPISourceStatus{}}
	if err != nil {
		return status, err
	}
	if antiDPISourceMu.TryLock() {
		antiDPISourceMu.Unlock()
	} else {
		status.Refreshing = true
	}
	for _, source := range allAntiDPISources(settings) {
		entry := AntiDPISourceStatus{Source: source, Enabled: antiDPISourceEnabled(settings, source.ID)}
		cache, err := antiDPISummarizeCache(antiDPICachePath(source.ID))
		if err != nil {
			entry.Error = err.Error()
		} else {
			entry.Hash, entry.LastSuccess, entry.LastAttempt, entry.Error = cache.hash, cache.lastSuccess, cache.lastAttempt, cache.message
			entry.IPv4, entry.IPv6 = cache.ipv4, cache.ipv6
			if entry.Enabled && settings.Auto {
				entry.NextAttempt = cache.lastAttempt.Add(time.Duration(settings.IntervalHours) * time.Hour)
				if cache.lastAttempt.IsZero() {
					entry.NextAttempt = time.Now().UTC()
				}
			}
		}
		if previous, err := antiDPISummarizeCache(antiDPICachePath(source.ID) + ".previous"); err == nil && previous.hash != "" && previous.hash != entry.Hash {
			entry.CanRollback = true
		}
		status.Sources = append(status.Sources, entry)
	}
	status.DomesticPolicy, err = readDomesticBlockPolicy()
	if err != nil {
		return status, err
	}
	status.DomesticBlock = status.DomesticPolicy.Enabled
	status.DomesticInbounds, err = domesticBlockOptions()
	if err != nil {
		return status, err
	}
	status.Policy, err = readAntiDPIPolicy()
	if err != nil {
		return status, err
	}
	rules, err := (&FirewallService{}).managedDesiredRules(true, rememberedFirewallSafetyPort())
	if err != nil {
		return status, err
	}
	status.EligiblePorts = append([]int{}, antiDPIPorts(rules)...)
	status.Runtime = GetAntiDPIRuntime()
	return status, nil
}

var antiDPIHTTP = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

func downloadAntiDPISource(ctx context.Context, source antidpi.Source, old antiDPICache) (antiDPICache, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source.URL, nil)
	if err != nil {
		return old, err
	}
	if len(old.Entries) > 0 {
		if old.ETag != "" {
			req.Header.Set("If-None-Match", old.ETag)
		}
		if old.LastModified != "" {
			req.Header.Set("If-Modified-Since", old.LastModified)
		}
	}
	res, err := antiDPIHTTP.Do(req)
	if err != nil {
		return old, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified && len(old.Entries) > 0 {
		return old, nil
	}
	if res.StatusCode != http.StatusOK {
		return old, fmt.Errorf("source returned HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, antidpi.MaxSourceBytes+1))
	if err != nil {
		return old, err
	}
	if len(body) > antidpi.MaxSourceBytes {
		return old, fmt.Errorf("source exceeds size limit")
	}
	entries, err := antidpi.ParseSource(source.ID, bytes.NewReader(body))
	if err != nil {
		return old, err
	}
	if err := antidpi.ValidateSourceChange(old.Entries, entries); err != nil {
		return old, err
	}
	return antiDPICache{
		Entries: entries, Hash: antidpi.SourceHash(entries),
		ETag: res.Header.Get("ETag"), LastModified: res.Header.Get("Last-Modified"),
	}, nil
}

func refreshAntiDPISources(ctx context.Context, automatic bool) error {
	if !antiDPISourceMu.TryLock() {
		if automatic {
			return nil
		}
		return fmt.Errorf("source refresh already running")
	}
	defer antiDPISourceMu.Unlock()
	settings, err := readAntiDPISourceSettings()
	if err != nil {
		return err
	}
	if automatic && !settings.Auto {
		return nil
	}
	var failures []error
	var failuresMu sync.Mutex
	var workers sync.WaitGroup
	slots := make(chan struct{}, 3)
	addFailure := func(err error) {
		failuresMu.Lock()
		defer failuresMu.Unlock()
		failures = append(failures, err)
	}
	for _, source := range allAntiDPISources(settings) {
		if ctx.Err() != nil {
			break
		}
		if !antiDPISourceEnabled(settings, source.ID) {
			continue
		}
		workers.Add(1)
		go func(source antidpi.Source) {
			defer workers.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			if ctx.Err() != nil {
				return
			}
			old, err := readAntiDPICache(source.ID)
			if errors.Is(err, errAntiDPICorruptCache) {
				// A validated backup is the only automatic recovery baseline.
				// Never overwrite that backup with a corrupt current generation.
				if recoveryErr := rollbackAntiDPICache(source.ID); recoveryErr != nil {
					addFailure(fmt.Errorf("%s: %w", source.ID, errors.Join(err, recoveryErr)))
					return
				}
				old, err = readAntiDPICache(source.ID)
			}
			if err != nil {
				addFailure(fmt.Errorf("%s: %w", source.ID, err))
				return
			}
			now := time.Now().UTC()
			if automatic && !old.LastAttempt.IsZero() && now.Sub(old.LastAttempt) < time.Duration(settings.IntervalHours)*time.Hour {
				return
			}
			next, err := downloadAntiDPISource(ctx, source, old)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				next = old
				next.Error = err.Error()
				addFailure(fmt.Errorf("%s: %w", source.ID, err))
			} else {
				next.LastSuccess = now
				next.Error = ""
			}
			next.LastAttempt = now
			if err := publishAntiDPICache(source.ID, old, next); err != nil {
				addFailure(fmt.Errorf("%s cache: %w", source.ID, err))
			}
		}(source)
	}
	workers.Wait()
	return errors.Join(append(failures, ctx.Err())...)
}

func RefreshAntiDPISources(ctx context.Context) error {
	err := refreshAntiDPISources(ctx, false)
	// Source downloads are independently useful on unsupported systems.
	// Reconcile errors are exposed in runtime status.
	_ = ReconcileAntiDPI(ctx)
	return err
}

// Uses the existing panel lifecycle. Disabled by default; enabling it only
// downloads data; runtime reconciliation uses a separately saved opt-in mode.
func RunAntiDPISourceScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := errors.Join(refreshAntiDPISources(ctx, true), ReconcileAntiDPI(ctx)); err != nil && ctx.Err() == nil {
				logger.Debug("Anti-DPI source update:", err)
			}
		}
	}
}

// Preserve the last accepted generation before replacing it. Metadata-only
// changes (304 responses or errors) never rotate the previous list.
func publishAntiDPICache(id string, old, next antiDPICache) error {
	if old.Hash != "" && old.Hash != next.Hash {
		if err := writeAntiDPICacheAt(antiDPICachePath(id)+".previous", old); err != nil {
			return fmt.Errorf("save previous source: %w", err)
		}
	}
	return writeAntiDPICache(id, next)
}

func rollbackAntiDPICache(id string) error {
	previous, err := readAntiDPICacheAt(antiDPICachePath(id) + ".previous")
	if err != nil {
		return err
	}
	if previous.Hash == "" {
		return fmt.Errorf("no previous source generation")
	}
	current, err := readAntiDPICache(id)
	if err != nil && !errors.Is(err, errAntiDPICorruptCache) {
		return err
	}
	if err == nil && previous.Hash == current.Hash {
		return fmt.Errorf("previous source is already current")
	}
	// Validate the local backup as data again, including its source format.
	var input strings.Builder
	for _, entry := range previous.Entries {
		if id == "govips" {
			input.WriteString("add blacklist-v4 ")
		}
		input.WriteString(entry)
		input.WriteByte('\n')
	}
	normalized, err := antidpi.ParseSource(id, strings.NewReader(input.String()))
	if err != nil {
		return err
	}
	if antidpi.SourceHash(normalized) != previous.Hash {
		return fmt.Errorf("invalid previous source generation")
	}
	previous.Entries = normalized
	previous.LastAttempt = time.Now().UTC()
	previous.Error = ""
	// Restore without rotating the backup; one previous accepted generation
	// remains until the next successful changed download.
	return writeAntiDPICache(id, previous)
}

func RollbackAntiDPISource(ctx context.Context, id string) error {
	settings, err := readAntiDPISourceSettings()
	if err != nil {
		return err
	}
	valid := false
	for _, source := range allAntiDPISources(settings) {
		if source.ID == id {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("unknown source")
	}
	if !antiDPISourceMu.TryLock() {
		return fmt.Errorf("source refresh already running")
	}
	err = rollbackAntiDPICache(id)
	antiDPISourceMu.Unlock()
	if err != nil {
		return err
	}
	return ReconcileAntiDPI(ctx)
}
