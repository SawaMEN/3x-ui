package olcrtc

import (
	"context"
	"errors"
	"time"
)

// runLifecycle owns the maintenance lifetime of an already initialized
// native service. It must not be used to authorize migration or start rooms.
// A service is single-use: a new supervisor is required after shutdown.
// The caller owns initialization, exclusive process ownership and admission
// of configuration operations. No production startup calls this method yet.
func (s *nativeConfigurationService) runLifecycle(ctx context.Context, interval, checkpointTimeout, shutdownTimeout time.Duration, report func(nativeAccountingCycle)) error {
	if s == nil || s.store == nil || s.supervisor == nil {
		return errors.New("native OlcRTC lifecycle is unavailable")
	}
	if interval < time.Second || checkpointTimeout <= 0 || checkpointTimeout > interval ||
		shutdownTimeout <= checkpointTimeout {
		return errors.New("invalid native OlcRTC lifecycle timeouts")
	}
	s.lifecycleMu.Lock()
	if s.lifecycleStarted {
		s.lifecycleMu.Unlock()
		return errors.New("native OlcRTC lifecycle already started")
	}
	s.lifecycleStarted = true
	s.lifecycleMu.Unlock()

	// runAccountingLoop is synchronous: shutdown cannot overlap an
	// outstanding periodic measurement from this lifecycle.
	runErr := s.runAccountingLoop(ctx, interval, checkpointTimeout, report)
	if ctx.Err() != nil && errors.Is(runErr, ctx.Err()) {
		runErr = nil
	}
	// The panel's lifetime context is normally cancelled during shutdown.
	// Use a fresh bounded context so that owned processes can still exit.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	stopErr := s.shutdownWithCheckpoint(stopCtx, checkpointTimeout)
	return errors.Join(runErr, stopErr)
}
