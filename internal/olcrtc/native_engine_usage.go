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

// nativeOwnedEngineSample binds a measurement to an owned local process.
// Ownership must be stable throughout collection and publication.
type nativeOwnedEngineSample struct {
	target nativeEngineTarget
	owns   func() bool
}

// checkpointEngineBatch saves a complete set of verified cumulative counters
// in one transaction. A missing or invalid measurement aborts the entire
// batch. These are checkpoints, not proof of final traffic after shutdown.
// The caller must hold process ownership stable; no processes are stopped.
func (s *nativeAccountingStore) checkpointEngineBatch(ctx context.Context, measurements []nativeOwnedEngineSample) (*roomDocument, error) {
	if len(measurements) == 0 || len(measurements) > maxNativeUsageCheckpoints {
		return nil, errors.New("invalid OlcRTC engine accounting batch")
	}
	return s.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		source, err := current.nativeAccountingSource()
		if err != nil {
			return nil, err
		}
		if source == nativeUsageInterface {
			return nil, errors.New("OlcRTC interface accounting cannot consume engine payload counters")
		}
		_, indices, err := current.clientRows()
		if err != nil {
			return nil, err
		}
		rooms := make(map[nativeRoomKey]bool, len(measurements))
		ports := make(map[int]bool, len(measurements))
		samples := make([]nativeUsageSample, 0, len(measurements))
		for _, measurement := range measurements {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			target := measurement.target
			key := nativeRoomKey{clientID: target.clientID, location: target.location}
			i, exists := indices[target.clientID]
			if !exists || target.location < 0 || target.location >= len(current.config.Clients[i].Locations) ||
				!idPattern.MatchString(target.generation) || target.port < 1 || target.port > 65535 ||
				rooms[key] || ports[target.port] || measurement.owns == nil || !measurement.owns() {
				return nil, errors.New("invalid or unowned OlcRTC engine measurement")
			}
			rooms[key] = true
			ports[target.port] = true
			loc := current.config.Clients[i].Locations[target.location]
			stats, err := pollNativeEngineStats(ctx, target.port, loc.Endpoint.Key)
			if err != nil {
				return nil, err
			}
			if !measurement.owns() {
				return nil, errors.New("OlcRTC measurement process changed during collection")
			}
			samples = append(samples, nativeUsageSample{
				ClientID: target.clientID, Location: target.location,
				Generation: target.generation, Bytes: stats.bytes,
			})
		}
		next, err := current.accountNativeUsage(samples)
		if err != nil {
			return nil, err
		}
		for _, measurement := range measurements {
			if !measurement.owns() {
				return nil, errors.New("OlcRTC measurement process changed during collection")
			}
		}
		return next, nil
	})
}
