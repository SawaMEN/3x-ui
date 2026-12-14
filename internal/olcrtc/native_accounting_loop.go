package olcrtc

import (
	"context"
	"errors"
	"time"
)

// nativeAccountingCycle reports sanitized collection health. A successful
// checkpoint is not a guarantee of final usage or hard quota enforcement.
type nativeAccountingCycle struct {
	CheckedAt time.Time
	Available bool
}

// runAccountingLoop is owned by the future native service lifecycle. The
// caller supplies its lifetime context and waits for return on shutdown.
// No goroutine is started here and no production startup calls it yet.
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
		_, err := s.supervisor.checkpointRunningRooms(cycleCtx, s.store)
		return err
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
