package mtproto

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"

	"github.com/SawaMEN/3x-ui/v3/internal/sidecartraffic"
)

var consistentTrafficCollectMu sync.Mutex

// mergeCounterSnapshots advances one successful Telemt /v1/stats/users
// snapshot while keeping baselines for users omitted from that particular
// response. Telemt exposes total_octets as one cumulative bidirectional counter,
// so 3x-ui records the aggregate delta in Down and keeps Up at zero. This keeps
// quota/inbound totals exact without inventing a direction Telemt does not
// report.
func mergeCounterSnapshots(previous map[string]clientCounters, users map[string]statsUser) (map[string]clientCounters, map[string]clientCounters, []string) {
	next := make(map[string]clientCounters, len(previous)+len(users))
	maps.Copy(next, previous)
	deltas := make(map[string]clientCounters, len(users))
	online := make([]string, 0, len(users))

	for email, user := range users {
		current := clientCounters{down: user.TotalOctets}
		next[email] = current
		if user.CurrentConnections > 0 {
			online = append(online, email)
		}

		prev, had := previous[email]
		if !had {
			continue
		}
		delta := clientCounters{
			down: monotonicCounterDelta(current.down, prev.down),
		}
		if delta.down > 0 {
			deltas[email] = delta
		}
	}
	return next, deltas, online
}

// CollectTrafficConsistent is the race-safe traffic collector used by the web
// job. It preserves cumulative baselines across temporarily incomplete Telemt
// stats responses and discards a scrape if the owning Telemt process was
// replaced while the HTTP request was in flight.
func (m *Manager) CollectTrafficConsistent() ([]Traffic, []string) {
	deltas, online, _ := m.CollectTrafficConsistentChecked()
	return deltas, online
}

func (m *Manager) CollectTrafficConsistentChecked() ([]Traffic, []string, error) {
	return m.collectTrafficChecked(context.Background(), false)
}

// CollectTrafficPersisted accepts the pinned-owner batch before committing baselines.
func (m *Manager) CollectTrafficPersisted() ([]Traffic, []string, error) {
	return m.CollectTrafficPersistedContext(context.Background())
}

// CollectTrafficPersistedContext stops outstanding local API reads when the
// panel scheduler is shutting down.
func (m *Manager) CollectTrafficPersistedContext(ctx context.Context) ([]Traffic, []string, error) {
	return m.collectTrafficChecked(ctx, true)
}

const trafficPollParallelism = 4

type trafficSnapshot struct {
	id         int
	apiPort    int
	apiToken   string
	owner      *managed
	epoch      uint64
	last       map[string]clientCounters
	userEmails map[string]string
}

type trafficPollResult struct {
	users map[string]statsUser
	err   error
}

// Read at most four sidecars at once. The WAL and baseline commits remain
// serialized by the collector and manager locks.
func pollTrafficBatch(ctx context.Context, snapshots []trafficSnapshot, scrape func(context.Context, int, string) (map[string]statsUser, error)) []trafficPollResult {
	results := make([]trafficPollResult, len(snapshots))
	var wg sync.WaitGroup
	for offset := 0; offset < len(snapshots); offset += trafficPollParallelism {
		end := min(offset+trafficPollParallelism, len(snapshots))
		for i := offset; i < end; i++ {
			wg.Go(func() {
				if err := ctx.Err(); err != nil {
					results[i].err = err
					return
				}
				s := snapshots[i]
				results[i].users, results[i].err = scrape(ctx, s.apiPort, s.apiToken)
			})
		}
		wg.Wait()
	}
	return results
}

func (m *Manager) collectTrafficChecked(ctx context.Context, persist bool) ([]Traffic, []string, error) {
	var collectErr error
	// The scheduler already serializes its own calls, but keeping this guard in
	// the manager makes the baseline contract safe for any other caller too.
	consistentTrafficCollectMu.Lock()
	defer consistentTrafficCollectMu.Unlock()

	m.mu.Lock()
	snaps := make([]trafficSnapshot, 0, len(m.procs))
	for id, cur := range m.procs {
		if cur.proc == nil || !cur.proc.IsRunning() {
			collectErr = errors.Join(collectErr, fmt.Errorf("mtproto inbound %d: process is not running", id))
			continue
		}
		lastCopy := make(map[string]clientCounters, len(cur.last))
		maps.Copy(lastCopy, cur.last)
		snaps = append(snaps, trafficSnapshot{
			id:         id,
			apiPort:    cur.apiPort,
			apiToken:   cur.apiToken,
			owner:      cur,
			epoch:      cur.trafficEpoch,
			last:       lastCopy,
			userEmails: maps.Clone(cur.userEmails),
		})
	}
	m.mu.Unlock()

	var out []Traffic
	var online []string
	results := pollTrafficBatch(ctx, snaps, scrapeStatsContext)
	for i, s := range snaps {
		users, err := results[i].users, results[i].err
		if err != nil {
			collectErr = errors.Join(collectErr, fmt.Errorf("mtproto inbound %d: %w", s.id, err))
			continue
		}
		// A runtime can briefly expose deleted users after a reload. Only the
		// pinned client set may contribute activity or counters to this owner.
		if s.userEmails != nil {
			for name := range users {
				if _, ok := s.userEmails[name]; !ok {
					delete(users, name)
				}
			}
		}
		next, deltas, instanceOnline := mergeCounterSnapshots(s.last, users)

		// Reconcile may replace the process while scrapeStats is in flight. Never
		// seed a newly started process with counters from the old process.
		m.mu.Lock()
		cur, stillSameProcess := m.procs[s.id]
		if !stillSameProcess || cur != s.owner || cur.trafficEpoch != s.epoch || cur.proc == nil || !cur.proc.IsRunning() {
			m.mu.Unlock()
			collectErr = errors.Join(collectErr, fmt.Errorf("mtproto inbound %d: process changed during metrics poll", s.id))
			continue
		}
		if persist {
			if cur.accounting == nil {
				m.mu.Unlock()
				collectErr = errors.Join(collectErr, fmt.Errorf("mtproto inbound %d: runtime traffic owner unavailable", s.id))
				continue
			}
			samples := make([]sidecartraffic.Sample, 0, len(deltas))
			panelOnline := make([]string, 0, len(instanceOnline))
			for name, d := range deltas {
				samples = append(samples, sidecartraffic.Sample{Email: panelUsername(name, s.userEmails), Up: d.up, Down: d.down})
			}
			for _, name := range instanceOnline {
				panelOnline = append(panelOnline, panelUsername(name, s.userEmails))
			}
			accepted, err := cur.accounting.Store(sidecartraffic.WithActivity(samples, panelOnline))
			if err != nil {
				collectErr = errors.Join(collectErr, fmt.Errorf("mtproto inbound %d: traffic journal: %w", s.id, err))
			}
			if !accepted {
				m.mu.Unlock()
				continue
			}
		}
		cur.last = next
		tag := cur.tag
		routed := cur.routed
		m.mu.Unlock()

		for _, name := range instanceOnline {
			online = append(online, panelUsername(name, s.userEmails))
		}
		for email, delta := range deltas {
			out = append(out, Traffic{
				Tag:    tag,
				Routed: routed,
				Email:  panelUsername(email, s.userEmails),
				Up:     delta.up,
				Down:   delta.down,
			})
		}
	}
	return out, online, collectErr
}
