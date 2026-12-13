package olcrtc

import (
	"context"
	"errors"
	"time"
)

// Only a driver that owns an engine process and its local statistics
// listener can provide a measurement identity. The basic exec driver
// intentionally does not implement this capability yet.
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
		if !ok {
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
		stats, err := store.collectEngineUsageChecked(ctx, target, owned)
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
