package olcrtc

import (
	"context"
	"errors"
)

// nativePreparedService owns a cooperative runtime lease and a validated,
// empty supervisor. Preparation is not activation: the eventual caller
// must establish a durable migration decision and exclude the legacy
// Manager and any orphaned children before starting rooms.
type nativePreparedService struct {
	service         *nativeConfigurationService
	release         func()
	interfaceDriver nativeIsolatedRoomDriver
	legacyStopped   func(context.Context) (bool, error)
	engineRecord    string
	enginePath      string
}

// prepareNativeService performs validation while holding the runtime lease.
// The legacy state callback must perform a fresh successful observation,
// not return cached status. A failed preparation always releases the lease.
// No production startup calls this function yet.
func prepareNativeService(ctx context.Context, store *nativeAccountingStore, root, engine, record string, checkLegacyStopped func(context.Context) (bool, error)) (*nativePreparedService, error) {
	if checkLegacyStopped == nil {
		return nil, errors.New("legacy OlcRTC Manager state is unavailable")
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
		return nil, errors.New("legacy OlcRTC Manager is active or its state is unknown")
	}
	if err := inspectNativeStartup(ctx, store, root, engine, record, stopped); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	service := &nativeConfigurationService{
		store:      store,
		supervisor: newNativeRoomSupervisor(nativeExecDriver{engine: engine, root: root}),
		root:       root,
	}
	prepared = true
	return &nativePreparedService{service: service, release: release}, nil
}

// releaseIfStopped closes admission and relinquishes ownership only when
// the supervisor has no remaining tracked rooms. A failed stop must retain
// the lease until cleanup succeeds. Repeated release is harmless.
func (p *nativePreparedService) releaseIfStopped() error {
	if p == nil || p.service == nil || p.service.supervisor == nil {
		return errors.New("native OlcRTC prepared service is unavailable")
	}
	supervisor := p.service.supervisor
	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()
	if len(supervisor.rooms) != 0 {
		return errors.New("native OlcRTC runtime still owns tracked rooms")
	}
	supervisor.closed = true
	if p.release != nil {
		p.release()
		p.release = nil
	}
	return nil
}
