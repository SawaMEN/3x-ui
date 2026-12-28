package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/dnstt"
	"github.com/SawaMEN/3x-ui/v3/internal/externalvpn"
	"github.com/SawaMEN/3x-ui/v3/internal/naiveproxy"
	"github.com/SawaMEN/3x-ui/v3/internal/olcrtc"
	"github.com/SawaMEN/3x-ui/v3/internal/oxidns"
	"github.com/SawaMEN/3x-ui/v3/internal/sudoku"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service"
	"github.com/SawaMEN/3x-ui/v3/internal/zapret2"
)

var componentKeys = []string{
	"naiveproxy", "zapret2", "hysteria2", "sudoku", "pingtunnel", "vetroff",
	"openflux", "trusttunnel", "oxidns", "dnstt", "olcrtc", "telemt",
}

// Serialize the settings-page jobs with the legacy local component endpoints.
// The native asynchronous installers also have their own process-wide locks.
var componentLifecycleGate sync.Mutex

func knownComponent(key string) bool {
	for _, k := range componentKeys {
		if k == key {
			return true
		}
	}
	return false
}

func nativeComponentBusy() bool {
	return olcrtc.OperationBusy() || externalvpn.GetOpenFluxInstallation().State == "running"
}

func componentLifecycleMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost {
			c.Next()
			return
		}
		switch relAPIPath(c.FullPath()) {
		case "/setting/zapret2/update", "/setting/zapret2/remove", "/setting/sudoku/update",
			"/naiveproxy/update", "/server/externalvpn/update/:protocol",
			"/server/components/remove/:protocol", "/server/openflux/install",
			"/oxidns/install", "/oxidns/update", "/oxidns/remove",
			"/dnstt/install", "/dnstt/update", "/dnstt/remove",
			"/olcrtc/install", "/olcrtc/update", "/olcrtc/remove", "/olcrtc/restart", "/olcrtc/migration/activate",
			"/telemt/install", "/telemt/remove", "/telemt/action":
		default:
			c.Next()
			return
		}
		if !componentLifecycleGate.TryLock() {
			jsonObj(c, nil, errors.New("another component operation is in progress"))
			c.Abort()
			return
		}
		defer componentLifecycleGate.Unlock()
		// Native asynchronous endpoints are idempotent or report their own
		// busy state. Other operations must not replace their dependencies.
		path := relAPIPath(c.FullPath())
		if nativeComponentBusy() && (path != "/server/openflux/install" || olcrtc.OperationBusy()) {
			jsonObj(c, nil, errors.New("another component operation is in progress"))
			c.Abort()
			return
		}
		c.Next()
	}
}

type componentJob struct {
	RunID      string `json:"runId"`
	Key        string `json:"key"`
	Operation  string `json:"operation"`
	Automatic  bool   `json:"automatic"`
	State      string `json:"state"`
	Stage      string `json:"stage"`
	Error      string `json:"error,omitempty"`
	Detail     string `json:"detail,omitempty"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

type componentUpdateSnapshot struct {
	Enabled map[string]bool         `json:"enabled"`
	Jobs    map[string]componentJob `json:"jobs"`
	Active  string                  `json:"active,omitempty"`
}

type componentUpdateManager struct {
	mu      sync.Mutex
	ctx     context.Context
	wg      sync.WaitGroup
	loaded  bool
	enabled map[string]bool
	jobs    map[string]componentJob
	next    map[string]time.Time
	active  string
	loadErr error
	inspect func(context.Context, string, bool) (componentInspection, error)
	apply   func(context.Context, string, string) error
}

func newComponentUpdateManager() *componentUpdateManager {
	return &componentUpdateManager{
		enabled: make(map[string]bool),
		jobs:    make(map[string]componentJob),
		next:    make(map[string]time.Time),
		inspect: inspectComponent,
		apply:   applyComponent,
	}
}

func componentPreferencesPath() string {
	return filepath.Join(config.GetDBFolderPath(), "component-auto-updates.json")
}

// The file stores only explicit opt-ins. Never enable new components by default.
func (m *componentUpdateManager) loadLocked() error {
	if m.loaded {
		return m.loadErr
	}
	m.loaded = true
	data, err := os.ReadFile(componentPreferencesPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		m.loadErr = err
		return err
	}
	var saved map[string]bool
	if err := json.Unmarshal(data, &saved); err != nil {
		m.loadErr = err
		return err
	}
	for key, enabled := range saved {
		if knownComponent(key) && enabled {
			m.enabled[key] = true
		}
	}
	return nil
}

func writeComponentPreferences(enabled map[string]bool) error {
	path := componentPreferencesPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".component-updates-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(enabled); err != nil {
		_ = f.Close()
		return err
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

func (m *componentUpdateManager) snapshot() (componentUpdateSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.loadLocked(); err != nil {
		return componentUpdateSnapshot{}, err
	}
	s := componentUpdateSnapshot{Enabled: make(map[string]bool), Jobs: make(map[string]componentJob), Active: m.active}
	for key, enabled := range m.enabled {
		s.Enabled[key] = enabled
	}
	for key, job := range m.jobs {
		s.Jobs[key] = job
	}
	return s, nil
}

func (m *componentUpdateManager) setAuto(ctx context.Context, key string, enabled bool) error {
	if !knownComponent(key) {
		return errors.New("unknown component")
	}
	if enabled {
		check, err := m.inspect(ctx, key, true)
		if err != nil {
			return err
		}
		if !check.installed || !check.eligible {
			return errors.New("automatic updates require an installed, independently managed component")
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.loadLocked(); err != nil {
		return err
	}
	next := make(map[string]bool, len(m.enabled))
	for k, v := range m.enabled {
		next[k] = v
	}
	if enabled {
		next[key] = true
	} else {
		delete(next, key)
	}
	if err := writeComponentPreferences(next); err != nil {
		return err
	}
	m.enabled = next
	delete(m.next, key)
	return nil
}

func (m *componentUpdateManager) register(g *gin.RouterGroup) {
	g.GET("", func(c *gin.Context) {
		s, err := m.snapshot()
		jsonObj(c, s, err)
	})
	g.POST("/:key/auto", func(c *gin.Context) {
		enabled, err := strconv.ParseBool(c.Query("enabled"))
		if err != nil {
			jsonObj(c, nil, errors.New("enabled must be true or false"))
			return
		}
		if err := m.setAuto(c.Request.Context(), c.Param("key"), enabled); err != nil {
			jsonObj(c, nil, err)
			return
		}
		s, err := m.snapshot()
		jsonObj(c, s, err)
	})
	g.POST("/:key/run", func(c *gin.Context) {
		operation := c.Query("operation")
		if operation != "install" && operation != "update" {
			jsonObj(c, nil, errors.New("operation must be install or update"))
			return
		}
		job, err := m.submit(c.Param("key"), operation, false)
		jsonObj(c, job, err)
	})
}

func (m *componentUpdateManager) run(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.ctx = nil
		m.mu.Unlock()
		m.wg.Wait()
	}()
	// Let the core and its managed services finish starting before maintenance.
	startup := time.NewTimer(45 * time.Second)
	defer startup.Stop()
	select {
	case <-ctx.Done():
		return
	case <-startup.C:
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		m.scheduleDue()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *componentUpdateManager) scheduleDue() {
	m.mu.Lock()
	if m.active != "" || m.loadLocked() != nil {
		m.mu.Unlock()
		return
	}
	var due string
	now := time.Now()
	for _, key := range componentKeys {
		if m.enabled[key] && !now.Before(m.next[key]) {
			due = key
			break
		}
	}
	m.mu.Unlock()
	if due != "" {
		// A busy manual operation is retried at the next scheduler tick.
		_, _ = m.submit(due, "update", true)
	}
}

func (m *componentUpdateManager) submit(key, operation string, automatic bool) (componentJob, error) {
	if !knownComponent(key) {
		return componentJob{}, errors.New("unknown component")
	}
	if !componentLifecycleGate.TryLock() {
		return componentJob{}, errors.New("another component operation is in progress")
	}
	if nativeComponentBusy() {
		componentLifecycleGate.Unlock()
		return componentJob{}, errors.New("another component operation is in progress")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil || m.ctx.Err() != nil || m.active != "" {
		componentLifecycleGate.Unlock()
		return componentJob{}, errors.New("component maintenance worker is unavailable or busy")
	}
	if automatic && (m.loadLocked() != nil || !m.enabled[key]) {
		componentLifecycleGate.Unlock()
		return componentJob{}, errors.New("automatic updates are disabled")
	}
	ctx := m.ctx
	now := time.Now()
	job := componentJob{
		RunID: fmt.Sprint(now.UnixNano()), Key: key, Operation: operation,
		Automatic: automatic, State: "running", Stage: "checking", StartedAt: now.UTC().Format(time.RFC3339),
	}
	m.active = key
	m.jobs[key] = job
	if automatic {
		m.next[key] = now.Add(24 * time.Hour)
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.execute(ctx, job)
	}()
	return job, nil
}

func (m *componentUpdateManager) publish(job componentJob) {
	m.mu.Lock()
	m.jobs[job.Key] = job
	m.mu.Unlock()
}

func (m *componentUpdateManager) execute(parent context.Context, job componentJob) {
	ctx, cancel := context.WithTimeout(parent, 40*time.Minute)
	defer cancel()
	defer func() {
		if recover() != nil {
			job.State, job.Error = "failed", "component maintenance failed unexpectedly"
		}
		if job.State == "running" {
			job.State, job.Error = "failed", "component maintenance ended without a result"
		}
		job.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		m.mu.Lock()
		m.jobs[job.Key] = job
		m.active = ""
		m.mu.Unlock()
		componentLifecycleGate.Unlock()
	}()
	fail := func(err error) {
		job.State, job.Error = "failed", err.Error()
	}
	check, err := m.inspect(ctx, job.Key, false)
	if err != nil {
		fail(err)
		return
	}
	if job.Automatic {
		m.mu.Lock()
		enabled := m.enabled[job.Key]
		m.mu.Unlock()
		if !enabled || !check.installed || !check.eligible || !check.update {
			// A removed component must never be automatically reinstalled.
			if enabled && !check.installed {
				if err := m.setAuto(ctx, job.Key, false); err != nil {
					fail(err)
					return
				}
			}
			job.State, job.Stage = "skipped", "complete"
			if !check.installed || !check.eligible {
				job.Detail = "not-installed-or-managed"
			} else if !enabled {
				job.Detail = "disabled"
			} else {
				job.Detail = "up-to-date"
			}
			return
		}
	} else if !check.eligible || (job.Operation == "update" && !check.installed) || (job.Operation == "install" && check.installed) {
		fail(errors.New("component is unsupported, unmanaged or its installation state has changed"))
		return
	}
	if err := ctx.Err(); err != nil {
		fail(err)
		return
	}
	job.Stage = "applying"
	m.publish(job)
	if err := m.apply(ctx, job.Key, job.Operation); err != nil {
		fail(err)
		return
	}
	job.Stage = "verifying"
	m.publish(job)
	verified, err := m.inspect(ctx, job.Key, true)
	if err != nil {
		fail(err)
		return
	}
	if !verified.installed {
		fail(errors.New("installer completed but the component is not installed"))
		return
	}
	job.State, job.Stage = "success", "complete"
}

type componentInspection struct {
	installed bool
	eligible  bool
	update    bool
}

func inspectComponent(ctx context.Context, key string, local bool) (componentInspection, error) {
	switch key {
	case "naiveproxy":
		s, err := naiveproxy.GetStatus(ctx)
		if err == nil && !local && s.Installed && s.Supported && s.LatestVersion == "" {
			err = errors.New("could not check NaiveProxy release")
		}
		return componentInspection{s.Installed, s.Supported, s.UpdateAvailable}, err
	case "zapret2":
		s, err := zapret2.GetStatus(ctx)
		if err == nil && !local && s.Installed && s.Supported && s.LatestVersion == "" {
			err = errors.New("could not check Zapret2 release")
		}
		return componentInspection{s.Installed, s.Supported, s.UpdateAvailable}, err
	case "sudoku":
		s, err := sudoku.GetStatus(ctx, local)
		if err == nil && !local && s.Installed && s.Supported && s.LatestVersion == "" {
			err = errors.New("could not check Sudoku release")
		}
		return componentInspection{s.Installed, s.Supported, s.UpdateAvailable}, err
	case "oxidns":
		s, err := oxidns.CurrentStatus(ctx)
		if !local {
			s, err = oxidns.StatusWithUpdates(ctx)
			if err == nil && s.Installed && s.Supported && s.LatestVersion == "" {
				err = errors.New("could not check OxiDNS release")
			}
		}
		return componentInspection{s.Installed, s.Supported, s.UpdateAvailable}, err
	case "dnstt":
		s, err := dnstt.StatusNow(ctx)
		return componentInspection{s.Installed, s.Supported, s.UpdateAvailable}, err
	case "olcrtc":
		s := olcrtc.GetStatus(ctx)
		return componentInspection{s.Installed, s.Supported && (!s.Installed || s.Managed), s.UpdateAvailable}, nil
	case "telemt":
		s := (service.TelemtService{}).Status()
		if !local && s.Installed && s.Supported && s.LatestVersion == "" {
			return componentInspection{}, errors.New("could not check Telemt release")
		}
		return componentInspection{s.Installed, s.Supported, s.UpdateAvailable}, nil
	default:
		protocol, err := parseExternalVPNProtocol(key)
		if err != nil {
			return componentInspection{}, err
		}
		s := externalvpn.ComponentUpdateStatus(ctx, protocol, local)
		if !local && s.LatestVersion == "" && s.Error != "" {
			return componentInspection{}, errors.New(s.Error)
		}
		return componentInspection{s.Installed, s.Supported, s.UpdateAvailable}, nil
	}
}

func applyComponent(ctx context.Context, key, operation string) error {
	switch key {
	case "naiveproxy":
		return service.InstallProtocolServer(ctx, model.NaiveProxy, func(ctx context.Context) error {
			_, err := naiveproxy.Update(ctx)
			return err
		})
	case "zapret2":
		_, err := zapret2.Update(ctx)
		return err
	case "sudoku":
		return service.UpdateSudoku(ctx)
	case "oxidns":
		if operation == "install" {
			return oxidns.InstallOnly(ctx)
		}
		return oxidns.Upgrade(ctx)
	case "dnstt":
		if operation == "install" {
			return dnstt.Install(ctx)
		}
		return dnstt.Upgrade(ctx)
	case "olcrtc":
		if err := olcrtc.Start(operation); err != nil {
			return err
		}
		return waitComponent(ctx, func() (bool, error) {
			s := olcrtc.GetStatus(ctx)
			if s.Busy {
				return false, nil
			}
			if s.Error != "" {
				return true, errors.New(s.Error)
			}
			return true, nil
		})
	case "openflux":
		started := externalvpn.StartOpenFluxInstallation()
		return waitComponent(ctx, func() (bool, error) {
			s := externalvpn.GetOpenFluxInstallation()
			if s.RunID != started.RunID {
				return true, errors.New("OpenFlux installation job changed")
			}
			switch s.State {
			case "success":
				return true, nil
			case "failed":
				return true, errors.New(s.Error)
			default:
				return false, nil
			}
		})
	case "telemt":
		return (service.TelemtService{}).Apply(operation)
	default:
		protocol, err := parseExternalVPNProtocol(key)
		if err != nil {
			return err
		}
		if protocol == model.Hysteria {
			return service.InstallProtocolServer(ctx, protocol, func(ctx context.Context) error {
				return externalvpn.Update(ctx, protocol)
			})
		}
		return externalvpn.Update(ctx, protocol)
	}
}

func waitComponent(ctx context.Context, check func() (bool, error)) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if done, err := check(); done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
