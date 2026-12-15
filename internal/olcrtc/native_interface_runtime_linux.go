//go:build linux

package olcrtc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Prepare an exclusively leased interface runtime, without starting rooms or
// changing the legacy Manager's service. The caller must own a durable
// cutover decision and must check for orphaned legacy engines as well as
// service state. Kernel recovery refuses to reopen after an interrupted
// interface generation whose final counters may be unavailable.
func prepareNativeInterfaceService(ctx context.Context, store *nativeAccountingStore, root, engine, record string, checkLegacyStopped func(context.Context) (bool, error)) (*nativePreparedService, error) {
	if checkLegacyStopped == nil {
		return nil, errors.New("legacy OlcRTC ownership observation unavailable")
	}
	release, err := acquireNativeRuntimeLease(ctx, store)
	if err != nil {
		return nil, err
	}
	prepared := false
	defer func() {
		if !prepared {
			release()
		}
	}()
	stopped, err := checkLegacyStopped(ctx)
	if err != nil || !stopped {
		return nil, errors.New("legacy OlcRTC Manager or engine ownership is unresolved")
	}
	if err := verifyNativeEngineArtifact(ctx, engine, record); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(root) || nativeAccountingInsideLegacy(root) || filepath.Clean(root) == filepath.Dir(store.path) {
		return nil, errors.New("native OlcRTC runtime requires a separate private directory")
	}
	if err := inspectNativeIsolationHost(root); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	resolved, resolveErr := filepath.EvalSymlinks(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 || resolveErr != nil || resolved != root {
		return nil, errors.New("native OlcRTC runtime directory is not private and canonical")
	}
	if err := recoverNativeIsolation(ctx, root); err != nil {
		return nil, err
	}
	unlock, err := store.lock(ctx)
	if err != nil {
		return nil, err
	}
	doc, err := store.read()
	if err == nil {
		var plans []nativeRoomPlan
		plans, err = planNativeInterfaceAdmission(doc, root, time.Now())
		if err == nil {
			for _, plan := range plans {
				if _, err = nativeIsolationDNS(plan.config); err != nil {
					break
				}
			}
		}
	}
	unlock()
	if err != nil {
		return nil, err
	}
	service := &nativeConfigurationService{store: store, supervisor: newNativeRoomSupervisor(nil), root: root, interfaceRoot: "/sys/class/net"}
	prepared = true
	return &nativePreparedService{service: service, release: release, interfaceDriver: nativeLinuxIsolatedDriver{engine: engine, root: root}, legacyStopped: checkLegacyStopped, engineRecord: record, enginePath: engine}, nil
}

// One owned lifecycle entry point for the concrete driver. After preparation,
// repeat the fresh legacy observation and engine verification before startup.
// The panel cutover decides ownership before calling the prepared runtime. It never
// releases the runtime lease while any failed stop remains tracked.
func (p *nativePreparedService) runInterfaceLifecycle(ctx context.Context, startupTimeout, interval, checkpointTimeout, shutdownTimeout time.Duration, report func(nativeAccountingCycle)) error {
	if p == nil || p.release == nil || p.service == nil || p.interfaceDriver == nil || p.legacyStopped == nil || startupTimeout <= 0 || interval < time.Second || checkpointTimeout <= 0 || checkpointTimeout > interval || shutdownTimeout <= checkpointTimeout {
		return errors.New("invalid prepared OlcRTC interface runtime")
	}
	startup, cancel := context.WithTimeout(ctx, startupTimeout)
	stopped, err := p.legacyStopped(startup)
	if err != nil || !stopped {
		cancel()
		return errors.Join(errors.New("OlcRTC legacy runtime is still active or unknown"), p.releaseIfStopped())
	}
	if err := verifyNativeEngineArtifact(startup, p.enginePath, p.engineRecord); err != nil {
		cancel()
		return errors.Join(err, p.releaseIfStopped())
	}
	s := p.service
	err = s.supervisor.startInterfaceRooms(startup, s.store, s.root, s.interfaceRoot, p.interfaceDriver, time.Now())
	cancel()
	if err != nil {
		return errors.Join(err, p.releaseIfStopped())
	}
	err = s.runLifecycle(ctx, interval, checkpointTimeout, shutdownTimeout, report)
	return errors.Join(err, p.releaseIfStopped())
}
