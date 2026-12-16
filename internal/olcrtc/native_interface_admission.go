package olcrtc

import (
	"context"
	"errors"
	"time"
)

// Derive the isolated driver's startup plan from a single stored generation.
// Expired and exhausted clients remain stored but receive no processes. For
// a multi-room client with a bandwidth cap, partition the cap between rooms
// so their combined rate cannot exceed the client's allowance. Never assign
// zero to a limited room (zero means unlimited). Unsupported layouts or an
// incompatible accounting unit abort the entire startup before admission.
func planNativeInterfaceAdmission(doc *roomDocument, root string, now time.Time) ([]nativeRoomPlan, error) {
	report, err := inspectNativeMigration(doc, now)
	if err != nil || report.invalid != 0 || report.advanced != 0 {
		return nil, errors.New("native OlcRTC interface startup configuration is incompatible")
	}
	quotas, err := summarizeNativeQuotas(doc, now)
	if err != nil || (quotas.Source != "" && quotas.Source != nativeUsageInterface) {
		return nil, errors.New("native OlcRTC interface accounting source is incompatible")
	}
	all, err := planNativeRooms(doc, root)
	if err != nil {
		return nil, err
	}
	clients := make(map[string]Client, len(doc.config.Clients))
	eligible := make(map[string]bool, len(quotas.Clients))
	for _, client := range doc.config.Clients {
		clients[client.ID] = client
	}
	for _, quota := range quotas.Clients {
		eligible[quota.ClientID] = quota.Eligible
	}
	plans := make([]nativeRoomPlan, 0, len(all))
	for _, plan := range all {
		if !eligible[plan.clientID] {
			continue
		}
		client := clients[plan.clientID]
		rate := client.Quota.SpeedMbps
		if rate > 0 {
			count := len(client.Locations)
			if rate < count {
				return nil, errors.New("OlcRTC speed limit is too small for the client's room count")
			}
			plan.wireSpeedMbps = rate / count
			if plan.location < rate%count {
				plan.wireSpeedMbps++
			}
			if plan.wireSpeedMbps > 10000 {
				return nil, errors.New("OlcRTC speed limit exceeds the supported kernel shaper range")
			}
		}
		plans = append(plans, plan)
	}
	if len(plans) > quotas.Capacity.Remaining {
		return nil, errors.New("OlcRTC interface startup has insufficient accounting checkpoint capacity")
	}
	return plans, nil
}

// An interface driver must allocate a private network namespace, establish
// dedicated kernel interfaces and all requested rate limits BEFORE allowing
// the engine to send packets. It retains interfaces after engine exit until
// the supervisor's final counter checkpoint. Ordinary engine drivers cannot
// satisfy this contract and must never be used for quota-enabled admission.
type nativeIsolatedRoomDriver interface {
	StartIsolated(context.Context, nativeRoomPlan) (nativeIsolatedRoomProcess, error)
}

// An initial, one-shot admission transaction for an already exclusively
// prepared runtime. The caller must hold the runtime lease and establish
// that the Manager and orphaned engines are stopped. This is intentionally
// not an HTTP endpoint or a migration decision. On startup failure admission
// closes; the supervisor retains any resources that cannot be retired.
func (s *nativeRoomSupervisor) startInterfaceRooms(ctx context.Context, store *nativeAccountingStore, root, sysfs string, driver nativeIsolatedRoomDriver, now time.Time) error {
	if store == nil || driver == nil || sysfs == "" {
		return errNativeInterfaceQuotaUnsafe
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.publicationUncertain || len(s.rooms) != 0 {
		return errors.New("OlcRTC interface startup requires an empty supervisor")
	}
	unlock, err := store.lock(ctx)
	if err != nil {
		return err
	}
	doc, err := store.read()
	if err != nil {
		unlock()
		return err
	}
	plans, err := planNativeInterfaceAdmission(doc, root, now)
	if err != nil {
		unlock()
		return err
	}
	failedRooms := make(map[nativeRoomKey]bool)
	for _, plan := range plans {
		if err = ctx.Err(); err != nil {
			break
		}
		key := nativeRoomKey{clientID: plan.clientID, location: plan.location}
		process, startErr := driver.StartIsolated(ctx, plan)
		ready := startErr == nil && process != nil && process.Running() && process.ownsQuotaInterface() && process.enforcedRoomSpeedMbps() == plan.wireSpeedMbps
		if process != nil {
			s.rooms[key] = &nativeRoomEntry{plan: plan, process: process, ready: ready}
		}
		if ready || process == nil {
			// A fully cleaned-up failed provider/room is not a failure of
			// the entire runtime. Its desired plan is retried by maintenance.
			continue
		}
		failedRooms[key] = true
		// Freeze failed starts immediately; do not allow an unverified
		// room to forward while the remaining providers initialize.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		err = s.quiesceInterfaceRoomsLocked(cleanupCtx, map[nativeRoomKey]bool{key: true})
		cancel()
		if err != nil {
			break
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	unlock()
	if err == nil {
		// Include failed but frozen rooms in the initial durable checkpoint.
		var states map[string]nativeQuotaState
		states, err = s.checkpointInterfacesLocked(ctx, store, sysfs, now)
		if err == nil {
			for key := range s.rooms {
				state, ok := states[key.clientID]
				if !ok {
					err = errNativeInterfaceQuotaUnsafe
					break
				}
				if !state.active() {
					failedRooms[key] = true
				}
			}
		}
		if err == nil && len(failedRooms) != 0 {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
			err = retireNativeSelection(cleanupCtx, s, store, sysfs, failedRooms)
			cancel()
		}
	}
	if err == nil {
		return nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return errors.Join(errNativeInterfaceQuotaUnsafe, s.shutdownInterfacesLocked(cleanupCtx, store, sysfs, 10*time.Second))
}
