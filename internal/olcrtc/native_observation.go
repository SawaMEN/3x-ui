package olcrtc

import (
	"context"
	"errors"
	"time"
)

// Only a driver that owns an engine process and its local statistics
// listener can provide a measurement identity.
type nativeMeasuredRoomProcess interface {
	nativeRoomProcess
	measurementIdentity() (generation string, port int)
	ownsStatsListener() bool
}

type nativeRoomObservation struct {
	ClientID       string    `json:"clientId"`
	Location       int       `json:"location"`
	Running        bool      `json:"running"`
	StatsAvailable bool      `json:"statsAvailable"`
	Link           string    `json:"link"`
	ObservedAt     time.Time `json:"observedAt"`
	UploadBytes    uint64    `json:"uploadBytes"`
	DownloadBytes  uint64    `json:"downloadBytes"`
}

// observe collects a bounded snapshot from the current local process
// generation. It deliberately exposes neither keys nor statistics ports.
// A running process is not proof of a joined room or an active peer.
//
// The upstream meter may publish bytes only when a flow finishes, so these
// observations are not suitable for hard traffic or speed enforcement.
func (s *nativeRoomSupervisor) observe(ctx context.Context, store *nativeAccountingStore) ([]nativeRoomObservation, error) {
	if store == nil {
		return nil, errors.New("native OlcRTC accounting is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("native OlcRTC supervisor is shutting down")
	}
	if s.publicationUncertain {
		return nil, errNativePublicationUncertain
	}
	rows := make([]nativeRoomObservation, 0, len(s.rooms))
	for _, key := range orderedNativeKeys(s.rooms) {
		if err := ctx.Err(); err != nil {
			return rows, err
		}
		room := s.rooms[key]
		row := nativeRoomObservation{
			ClientID: key.clientID, Location: key.location,
			Running: room.process.Running(), Link: "unknown", ObservedAt: time.Now().UTC(),
		}
		if !row.Running {
			row.Link = "stopped"
			rows = append(rows, row)
			continue
		}
		process, ok := room.process.(nativeMeasuredRoomProcess)
		if !room.ready || !ok {
			rows = append(rows, row)
			continue
		}
		generation, port := process.measurementIdentity()
		target := nativeEngineTarget{
			clientID: key.clientID, location: key.location, generation: generation, port: port,
		}
		owned := func() bool {
			currentGeneration, currentPort := process.measurementIdentity()
			return process.Running() && process.ownsStatsListener() && generation == currentGeneration && port == currentPort
		}
		stats, err := store.readEngineObservation(ctx, target, owned, true)
		if errors.Is(err, errNativePublicationUncertain) {
			s.publicationUncertain = true
			return rows, errNativePublicationUncertain
		}
		row.Running = process.Running()
		row.ObservedAt = time.Now().UTC()
		if !row.Running {
			row.Link = "stopped"
		} else if err == nil {
			row.StatsAvailable = true
			row.Link = stats.link
			row.UploadBytes = stats.up
			row.DownloadBytes = stats.down
		}
		// Failed or missing observations remain unknown, not zero usage
		// or a fabricated indication that the room is disconnected.
		rows = append(rows, row)
	}
	return rows, ctx.Err()
}

// checkpointRunningRooms collects the current cumulative counters from all
// owned, ready rooms. It serializes collection with process reconciliation.
// A missing measurement aborts the batch; stopped rooms are not considered
// successfully accounted. This is not a final drain or a shutdown operation.
func (s *nativeRoomSupervisor) checkpointRunningRooms(ctx context.Context, store *nativeAccountingStore) (*roomDocument, error) {
	if store == nil {
		return nil, errors.New("native OlcRTC accounting is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpointRunningRoomsLocked(ctx, store)
}

// Caller holds the supervisor lock for collection and subsequent shutdown.
func (s *nativeRoomSupervisor) checkpointRunningRoomsLocked(ctx context.Context, store *nativeAccountingStore) (*roomDocument, error) {
	if s.closed {
		return nil, errors.New("native OlcRTC supervisor is shutting down")
	}
	if s.publicationUncertain {
		return nil, errNativePublicationUncertain
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(s.rooms) == 0 {
		return store.read()
	}
	measurements := make([]nativeOwnedEngineSample, 0, len(s.rooms))
	for _, key := range orderedNativeKeys(s.rooms) {
		room := s.rooms[key]
		process, ok := room.process.(nativeMeasuredRoomProcess)
		if !room.ready || !ok || !process.Running() || !process.ownsStatsListener() {
			return nil, errors.New("OlcRTC room measurement is unavailable")
		}
		generation, port := process.measurementIdentity()
		measurements = append(measurements, nativeOwnedEngineSample{
			target: nativeEngineTarget{
				clientID: key.clientID, location: key.location, generation: generation, port: port,
			},
			owns: func() bool {
				currentGeneration, currentPort := process.measurementIdentity()
				return process.Running() && process.ownsStatsListener() &&
					generation == currentGeneration && port == currentPort
			},
		})
	}
	doc, err := store.checkpointEngineBatch(ctx, measurements)
	if errors.Is(err, errNativePublicationUncertain) {
		s.publicationUncertain = true
		return nil, errNativePublicationUncertain
	}
	return doc, err
}
