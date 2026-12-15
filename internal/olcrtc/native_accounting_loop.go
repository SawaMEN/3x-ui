package olcrtc

import (
	"context"
	"errors"
	"time"
)

// nativeAccountingCycle reports sanitized accounting and maintenance health.
// A successful cycle is not a guarantee of final usage or hard quota enforcement.
type nativeAccountingCycle struct {
	CheckedAt time.Time
	Available bool
}

// runAccountingLoop is owned by the native service lifecycle. The
// caller supplies its lifetime context and waits for return on shutdown.
// No goroutine is started here; the panel lifecycle owns the caller.
func (s *nativeConfigurationService) runAccountingLoop(ctx context.Context, interval, timeout time.Duration, report func(nativeAccountingCycle)) error {
	if s == nil || s.store == nil || s.supervisor == nil {
		return errors.New("native OlcRTC accounting is unavailable")
	}
	if interval < time.Second || timeout <= 0 || timeout > interval {
		return errors.New("invalid OlcRTC accounting interval or timeout")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	return runNativeAccountingCycles(ctx, ticker.C, timeout, func(cycleCtx context.Context) error {
		if s.interfaceRoot != "" {
			if err := s.supervisor.enforceInterfaceQuotas(cycleCtx, s.store, s.interfaceRoot, time.Now()); err != nil {
				return err
			}
		} else if _, err := s.supervisor.checkpointRunningRooms(cycleCtx, s.store); err != nil {
			return err
		}
		// Maintenance follows a successful checkpoint. It independently
		// validates the latest configuration and process registry. A failed
		// archive cannot undo a checkpoint that was already committed.
		_, err := s.archiveRetiredClientHistory(cycleCtx)
		if err != nil {
			return err
		}
		if s.interfaceRepair != nil {
			return s.interfaceRepair(cycleCtx)
		}
		return nil
	}, report)
}

// Run one cycle immediately and then one per tick. Ordinary failures are
// reported and retried on the next tick, without concurrent collection.
// An uncertain publication requires recovery instead of automatic retries.
// The report callback must return promptly and must not reenter the loop.
func runNativeAccountingCycles(ctx context.Context, ticks <-chan time.Time, timeout time.Duration, collect func(context.Context) error, report func(nativeAccountingCycle)) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		cycleCtx, cancel := context.WithTimeout(ctx, timeout)
		err := collect(cycleCtx)
		cycleErr := cycleCtx.Err()
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if report != nil {
			report(nativeAccountingCycle{
				CheckedAt: time.Now().UTC(),
				Available: err == nil && cycleErr == nil,
			})
		}
		if errors.Is(err, errNativePublicationUncertain) {
			return errNativePublicationUncertain
		}
		if errors.Is(err, errNativeInterfaceQuotaUnsafe) {
			return errNativeInterfaceQuotaUnsafe
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-ticks:
			if !ok {
				return nil
			}
		}
	}
}
