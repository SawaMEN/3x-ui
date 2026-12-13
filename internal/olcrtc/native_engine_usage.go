package olcrtc

import (
	"context"
	"errors"
)

// A target is assigned by the owner of the local engine process, not by an
// HTTP request or a remote host. The owner must use a new generation only
// when the engine's cumulative counters have genuinely reset.
type nativeEngineTarget struct {
	clientID   string
	location   int
	generation string
	port       int
}

// collectEngineUsage performs a single local statistics read and commits the
// resulting usage and checkpoint together. It is not scheduled or connected
// to the production runtime until process ownership and quota semantics are
// verified. The legacy Manager configuration is never touched.
func (s *nativeAccountingStore) collectEngineUsage(ctx context.Context, target nativeEngineTarget) (nativeEngineStats, error) {
	return s.collectEngineUsageChecked(ctx, target, nil)
}

// The owner check runs on both sides of the network read. A process that
// exited during collection must not have a later process's counters
// attributed to its old generation.
func (s *nativeAccountingStore) collectEngineUsageChecked(ctx context.Context, target nativeEngineTarget, owned func() bool) (nativeEngineStats, error) {
	return s.readEngineObservation(ctx, target, owned, false)
}

// Display observations remain available when interface counters are the
// authoritative accounting source. They must not be added to that ledger.
func (s *nativeAccountingStore) readEngineObservation(ctx context.Context, target nativeEngineTarget, owned func() bool, displayOnlyForInterface bool) (nativeEngineStats, error) {
	var stats nativeEngineStats
	if owned != nil && !owned() {
		return stats, errors.New("OlcRTC measurement process is no longer active")
	}
	if !idPattern.MatchString(target.clientID) || !idPattern.MatchString(target.generation) ||
		target.location < 0 || target.port < 1 || target.port > 65535 {
		return stats, errors.New("invalid OlcRTC measurement target")
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return stats, err
	}
	defer unlock()
	current, err := s.read()
	if err != nil {
		return stats, err
	}
	_, indices, err := current.clientRows()
	if err != nil {
		return stats, err
	}
	i, ok := indices[target.clientID]
	if !ok || target.location >= len(current.config.Clients[i].Locations) {
		return stats, errors.New("unknown OlcRTC measurement target")
	}
	source, err := current.nativeAccountingSource()
	if err != nil {
		return stats, err
	}
	if source == nativeUsageInterface && !displayOnlyForInterface {
		return stats, errors.New("OlcRTC interface accounting cannot consume engine payload counters")
	}
	loc := current.config.Clients[i].Locations[target.location]
	stats, err = pollNativeEngineStats(ctx, target.port, loc.Endpoint.Key)
	if err != nil {
		return nativeEngineStats{}, err
	}
	if err := ctx.Err(); err != nil {
		return nativeEngineStats{}, err
	}
	if owned != nil && !owned() {
		return nativeEngineStats{}, errors.New("OlcRTC measurement process changed during collection")
	}
	if source == nativeUsageInterface {
		return stats, nil
	}
	next, err := current.accountNativeUsage([]nativeUsageSample{{
		ClientID: target.clientID, Location: target.location,
		Generation: target.generation, Bytes: stats.bytes,
	}})
	if err != nil {
		return nativeEngineStats{}, err
	}
	if err := s.publish(next); err != nil {
		return nativeEngineStats{}, err
	}
	return stats, nil
}
