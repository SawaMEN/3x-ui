package olcrtc

import (
	"context"
	"errors"
	"time"
)

// An assignment must come from the trusted owner of a dedicated interface,
// never from a client-supplied interface name. The owner must serialize
// removal/reassignment with collection and retain the final counter reading.
type nativeInterfaceAssignment struct {
	clientID   string
	location   int
	generation string
	name       string
	index      uint64
	owns       func() bool
	observe    func(nativeInterfaceCounters, time.Time)
}

// This read-only collector does not create interfaces or apply network
// settings. The isolation driver must provide the ownership guarantee
// before this method is used outside tests.
func (s *nativeAccountingStore) collectInterfaceUsage(ctx context.Context, root string, assignments []nativeInterfaceAssignment, now time.Time) (map[string]nativeQuotaState, error) {
	if len(assignments) == 0 || len(assignments) > maxNativeUsageCheckpoints {
		return nil, errors.New("invalid OlcRTC interface accounting batch")
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := s.read()
	if err != nil {
		return nil, err
	}
	return s.collectInterfaceUsageLocked(ctx, current, root, assignments, now)
}

// Caller holds the store lock across ownership validation and publication.
// An empty registry returns stored quota state without creating a ledger.
func (s *nativeAccountingStore) collectInterfaceUsageLocked(ctx context.Context, current *roomDocument, root string, assignments []nativeInterfaceAssignment, now time.Time) (map[string]nativeQuotaState, error) {
	if len(assignments) > maxNativeUsageCheckpoints {
		return nil, errors.New("invalid OlcRTC interface accounting batch")
	}
	source, err := current.nativeAccountingSource()
	if err != nil || (source != "" && source != nativeUsageInterface) {
		return nil, errors.New("OlcRTC interface accounting source is incompatible")
	}
	samples := make([]nativeUsageSample, 0, len(assignments))
	type wireObservation struct {
		counts nativeInterfaceCounters
		at     time.Time
	}
	observations := make([]wireObservation, 0, len(assignments))
	interfaces := make(map[string]bool)
	rooms := make(map[nativeRoomKey]bool)
	for _, a := range assignments {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := nativeRoomKey{clientID: a.clientID, location: a.location}
		if interfaces[a.name] || rooms[key] || a.owns == nil || !a.owns() {
			return nil, errors.New("duplicate or unowned OlcRTC interface assignment")
		}
		interfaces[a.name] = true
		rooms[key] = true
		counts, err := readNativeInterfaceCounters(root, a.name, a.index)
		if err != nil {
			return nil, err
		}
		total, err := counts.total()
		if err != nil {
			return nil, err
		}
		observations = append(observations, wireObservation{counts: counts, at: time.Now()})
		samples = append(samples, nativeUsageSample{
			ClientID: a.clientID, Location: a.location,
			Generation: a.generation, Bytes: total,
		})
	}
	next := current
	if len(samples) != 0 || source != "" {
		next, err = current.accountNativeUsageFrom(nativeUsageInterface, samples)
		if err != nil {
			return nil, err
		}
	}
	states := make(map[string]nativeQuotaState, len(next.config.Clients))
	for _, client := range next.config.Clients {
		state, err := evaluateNativeQuota(client.Quota, now)
		if err != nil {
			return nil, err
		}
		state.disabled = client.Disabled
		states[client.ID] = state
	}
	for _, a := range assignments {
		if !a.owns() {
			return nil, errors.New("OlcRTC interface assignment changed during collection")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(samples) != 0 {
		if err := s.publish(next); err != nil {
			return nil, err
		}
	}
	// Publish transient speed measurements only after the same sample was
	// verified and committed. Callers hold the supervisor lock.
	for i, assignment := range assignments {
		if assignment.observe != nil {
			assignment.observe(observations[i].counts, observations[i].at)
		}
	}
	// The returned states describe stored quota usage only. No process
	// is stopped and no hard quota or bandwidth enforcement is implied.
	return states, nil
}
