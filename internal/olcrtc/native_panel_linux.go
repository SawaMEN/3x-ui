//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	nativeShutdownTimeout = 45 * time.Second
	nativeLegacyMarker    = nativePanelRoot + "/legacy-cutover"
	nativeLegacyRetired   = nativePanelRoot + "/legacy-retired"
	nativePanelFault      = nativePanelRoot + "/accounting-review-required"
)

func nativeAccountingFault(err error) error {
	if !errors.Is(err, errNativeFinalAccounting) {
		return err
	}
	// Preserve the first failure: later restart/cleanup attempts must not
	// replace the original diagnostic. The marker is root-only.
	if _, statErr := os.Lstat(nativePanelFault); !errors.Is(statErr, os.ErrNotExist) {
		return errors.Join(err, statErr)
	}
	detail := err.Error()
	if len(detail) > 4096 {
		detail = detail[:4096]
	}
	message := fmt.Sprintf("Final OlcRTC accounting could not be verified. Review retained counters and journals before clearing this marker.\nUTC: %s\nCause: %s\n", time.Now().UTC().Format(time.RFC3339), detail)
	return errors.Join(err, publishNativePanelFile(nativePanelFault, strings.NewReader(message), 0o600))
}

type panelNativeRuntime struct {
	prepared *nativePreparedService
	cancel   context.CancelFunc
	done     chan struct{}
	err      error // published by closing done
}

// Mutations are serialized by operationMu. The mutex only protects the
// runtime pointer from status readers, never surrounds kernel operations.
var nativePanelRuntime struct {
	sync.Mutex
	current *panelNativeRuntime
}

func currentPanelNative() *panelNativeRuntime {
	nativePanelRuntime.Lock()
	defer nativePanelRuntime.Unlock()
	return nativePanelRuntime.current
}

func setPanelNative(p *panelNativeRuntime) {
	nativePanelRuntime.Lock()
	defer nativePanelRuntime.Unlock()
	nativePanelRuntime.current = p
}

func nativePanelRunning() bool {
	p := currentPanelNative()
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
	}
	s := p.prepared.service.supervisor
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && !s.publicationUncertain
}

func privateNativePanelRoot() error {
	if err := os.MkdirAll(nativePanelRoot, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(nativePanelRoot)
	path, resolveErr := filepath.EvalSymlinks(nativePanelRoot)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o77 != 0 || resolveErr != nil || path != nativePanelRoot {
		return errors.New("OlcRTC native root is not private and canonical")
	}
	return nil
}

// Atomic replacement with file and directory synchronization. A partially
// installed binary/record pair is never accepted by the runtime preflight.
func publishNativePanelFile(path string, src io.Reader, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".olcrtc-native-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if _, err = io.Copy(f, src); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncNativeAccountingDir(filepath.Dir(path))
}

func writeNativePanelMode(mode string) error {
	if err := privateNativePanelRoot(); err != nil {
		return err
	}
	return publishNativePanelFile(nativePanelModePath, strings.NewReader(mode+"\n"), 0o600)
}

// Never infer stopped from a failed is-active. Also reject orphaned engines
// (including a deleted/replaced executable) before admitting any rooms.
func nativeLegacyStopped(ctx context.Context) (bool, error) {
	out, err := run(ctx, "systemctl", "show", "olcrtc-manager.service", "--property=LoadState,ActiveState,MainPID")
	values := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			values[k] = v
		}
	}
	if values["LoadState"] == "not-found" {
		if _, e := os.Lstat(servicePath); !errors.Is(e, os.ErrNotExist) {
			return false, errors.New("OlcRTC legacy unit is unresolved")
		}
	} else if err != nil || (values["LoadState"] != "loaded" && values["LoadState"] != "masked") || values["ActiveState"] != "inactive" || values["MainPID"] != "0" {
		return false, errors.New("OlcRTC legacy service is not confirmed stopped")
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		root := filepath.Join("/proc", entry.Name())
		exe, err := os.Readlink(filepath.Join(root, "exe"))
		if err == nil {
			name := filepath.Base(strings.TrimSuffix(exe, " (deleted)"))
			if name == "olcrtc" || name == "olcrtc-manager" {
				return false, errors.New("an OlcRTC engine or Manager process still exists")
			}
		} else {
			comm, _ := os.ReadFile(filepath.Join(root, "comm"))
			if name := strings.TrimSpace(string(comm)); name == "olcrtc" || name == "olcrtc-manager" {
				return false, errors.New("an OlcRTC process could not be excluded")
			}
		}
	}
	return true, nil
}

func startPanelNative(ctx context.Context) error {
	setOperationStage("service")
	if nativePanelMode() != "active" {
		return errors.New("OlcRTC native installation is incomplete")
	}
	if _, err := os.Lstat(nativePanelFault); !errors.Is(err, os.ErrNotExist) {
		return errors.New("OlcRTC final accounting needs administrative review before restart; see accounting-review-required")
	}
	if currentPanelNative() != nil {
		if nativePanelRunning() {
			return nil
		}
		if err := stopPanelNative(ctx); err != nil {
			return err
		}
	}
	store, err := openNativeAccountingStore(nativePanelStore, nil)
	if err != nil {
		return err
	}
	p, err := prepareNativeInterfaceService(ctx, store, nativePanelRooms, nativePanelEngine(), nativePanelRecord, nativeLegacyStopped)
	if err != nil {
		return err
	}
	s := p.service
	setOperationStage("health")
	if err = p.startInterfaceRooms(ctx); err != nil {
		releaseErr := p.releaseIfStopped()
		if releaseErr != nil {
			failed := &panelNativeRuntime{prepared: p, done: make(chan struct{}), cancel: func() {}, err: err}
			close(failed.done)
			setPanelNative(failed)
		}
		if errors.Is(err, errNativeFinalAccounting) {
			err = nativeAccountingFault(err)
		}
		return errors.Join(err, releaseErr)
	}
	retryAt := map[nativeRoomKey]time.Time{}
	s.interfaceRepair = func(ctx context.Context) error { return p.repairMissingNativeRoom(ctx, retryAt) }
	life, cancel := context.WithCancel(panelRuntimeContext)
	r := &panelNativeRuntime{prepared: p, cancel: cancel, done: make(chan struct{})}
	setPanelNative(r)
	go func() {
		runErr := s.runAccountingLoop(life, 15*time.Second, 14*time.Second, nil)
		if life.Err() != nil && errors.Is(runErr, life.Err()) {
			runErr = nil
		}
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 40*time.Second)
		stopErr := s.shutdownWithCheckpoint(stopCtx, 10*time.Second)
		stopCancel()
		r.err = errors.Join(runErr, nativeAccountingFault(stopErr), p.releaseIfStopped())
		if r.err != nil {
			state.Lock()
			state.lastError = "OlcRTC native runtime stopped: " + r.err.Error()
			state.Unlock()
		}
		close(r.done)
	}()
	// A crash after publishing active mode may leave a disabled legacy
	// unit. Finish only the retirement we durably recorded.
	if _, err := os.Stat(nativeLegacyMarker); err == nil {
		if _, err = os.Stat(nativeLegacyRetired); errors.Is(err, os.ErrNotExist) {
			if err := retireManagedLegacy(ctx); err != nil {
				return fmt.Errorf("native runtime active, legacy cleanup pending: %w", err)
			}
			if err := publishNativePanelFile(nativeLegacyRetired, strings.NewReader("retired\n"), 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func stopPanelNative(ctx context.Context) error {
	r := currentPanelNative()
	if r == nil {
		return nil
	}
	r.cancel()
	select {
	case <-r.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	p := r.prepared
	// A failed cleanup remains tracked and the lease remains held.
	s := p.service
	s.supervisor.mu.Lock()
	remaining := len(s.supervisor.rooms)
	s.supervisor.mu.Unlock()
	if remaining != 0 {
		if err := s.shutdownWithCheckpoint(ctx, 10*time.Second); err != nil {
			return nativeAccountingFault(err)
		}
	}
	if err := p.releaseIfStopped(); err != nil {
		return err
	}
	setPanelNative(nil)
	// Never silently restart after a failed final accounting cycle.
	if _, err := os.Lstat(nativePanelFault); !errors.Is(err, os.ErrNotExist) || errors.Is(r.err, errNativeFinalAccounting) {
		return errors.Join(r.err, errors.New("OlcRTC final accounting needs administrative review"))
	}
	// The runtime may have failed earlier but final retirement succeeded.
	return nil
}

func recordNativePanelEngine() (*ComponentRevisions, string) {
	data, err := os.ReadFile(nativePanelRecord)
	if err != nil {
		return nil, ""
	}
	rev, digest, ok := strings.Cut(strings.TrimSpace(string(data)), "|")
	if !ok || !revisionSHA.MatchString(rev) || len(digest) != 64 {
		return nil, ""
	}
	label := rev[:8]
	if rev == serverRevision {
		label = serverVersion
	}
	return &ComponentRevisions{EngineRevision: rev, EngineRecordedVersion: label, EngineUpdateAvailable: rev != serverRevision}, "olcRTC " + label
}

func nativePanelLive(ctx context.Context) (LiveStatus, error) {
	result := LiveStatus{Clients: []LiveClient{}}
	peerCountAvailable := false
	doc, err := nativePanelDocument()
	if err != nil {
		return result, err
	}
	r := currentPanelNative()
	if r != nil {
		s := r.prepared.service.supervisor
		s.mu.Lock()
		defer s.mu.Unlock()
		// Read configuration while holding the same supervisor lock as
		// edits and accounting; omit peer counts rather than invent peers.
		doc, err = r.prepared.service.store.read()
		if err != nil {
			return result, err
		}
		now := time.Now()
		for _, c := range doc.config.Clients {
			q := c.Quota
			quotaState, quotaErr := evaluateNativeQuota(q, now)
			row := LiveClient{ID: c.ID, LocationCount: len(c.Locations), Quota: &q, PeerCountAvailable: &peerCountAvailable}
			completeRate := true
			for i := range c.Locations {
				entry := s.rooms[nativeRoomKey{clientID: c.ID, location: i}]
				if entry != nil && entry.ready && !entry.quiesced && entry.process.Running() && !s.closed {
					row.Running = true
					result.RunningCount++
					if entry.wire.fresh(now) {
						row.SpeedUp += entry.wire.up
						row.SpeedDown += entry.wire.down
					} else {
						completeRate = false
					}
				} else if quotaErr == nil && quotaState.active() && !c.Disabled {
					row.FailedCount++
				}
			}
			row.SpeedAvailable = row.Running && completeRate
			if !row.SpeedAvailable {
				row.SpeedUp, row.SpeedDown = 0, 0
			}
			result.Clients = append(result.Clients, row)
		}
		return result, ctx.Err()
	}
	for _, c := range doc.config.Clients {
		q := c.Quota
		result.Clients = append(result.Clients, LiveClient{ID: c.ID, LocationCount: len(c.Locations), Quota: &q, PeerCountAvailable: &peerCountAvailable})
	}
	return result, ctx.Err()
}

func validateNativePanelEdit(current *roomDocument, root string, edit func(*roomDocument) (*roomDocument, error)) (*roomDocument, []nativeRoomPlan, error) {
	next, err := edit(current)
	if err != nil {
		return nil, nil, err
	}
	if err = validatePreparedAccounting(current, next); err != nil {
		return nil, nil, err
	}
	plans, err := planNativeInterfaceAdmission(next, root, time.Now())
	if err != nil {
		return nil, nil, err
	}
	for _, plan := range plans {
		if _, err = nativeIsolationDNS(plan.config); err != nil {
			return nil, nil, err
		}
	}
	return next, plans, nil
}

// A stopped installation can save desired configuration without admitting
// any rooms or accepting an unresolved accounting checkpoint.
func editStoppedNativePanel(ctx context.Context, root string, verifyStopped func(context.Context, string) error, edit func(*roomDocument) (*roomDocument, error)) error {
	store, err := openNativeAccountingStore(filepath.Join(root, "store"), nil)
	if err != nil {
		return err
	}
	release, err := acquireNativeRuntimeLease(ctx, store)
	if err != nil {
		return err
	}
	defer release()
	rooms := filepath.Join(root, "rooms")
	if err := verifyStopped(ctx, rooms); err != nil {
		return err
	}
	_, err = store.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		next, _, err := validateNativePanelEdit(current, rooms, edit)
		return next, err
	})
	return err
}

// An edit freezes only the affected client's rooms, takes a final stable
// checkpoint, and commits the new configuration before admitting its new
// generation. Other clients keep their existing processes and counters.
func nativePanelEdit(ctx context.Context, id string, edit func(*roomDocument) (*roomDocument, error)) error {
	r := currentPanelNative()
	if r == nil || !nativePanelRunning() {
		if r != nil {
			select {
			case <-r.done:
				if err := r.prepared.releaseIfStopped(); err != nil {
					return err
				}
			default:
				return errors.New("OlcRTC runtime is still shutting down; retry after cleanup")
			}
		}
		if err := privateNativePanelRoot(); err != nil {
			return err
		}
		return editStoppedNativePanel(ctx, nativePanelRoot, verifyNativeReviewStopped, edit)
	}
	p := r.prepared
	s := p.service.supervisor
	store := p.service.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.publicationUncertain {
		return errNativeInterfaceQuotaUnsafe
	}
	validate := func(current *roomDocument) (*roomDocument, []nativeRoomPlan, error) {
		return validateNativePanelEdit(current, p.service.root, edit)
	}
	current, err := store.read()
	if err != nil {
		return err
	}
	if _, _, err = validate(current); err != nil {
		return err
	}
	// Once we quiesce a room, cancellation of the HTTP request must not
	// interrupt its final accounting or leave it half-retired.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	failClosed := func(cause error) error {
		s.closed = true
		cleanup, cancel := context.WithTimeout(context.Background(), nativeShutdownTimeout)
		defer cancel()
		return errors.Join(cause, nativeAccountingFault(s.shutdownInterfacesLocked(cleanup, store, p.service.interfaceRoot, 10*time.Second)))
	}
	selected := map[nativeRoomKey]bool{}
	for key := range s.rooms {
		if key.clientID == id {
			selected[key] = true
		}
	}
	if len(selected) > 0 {
		if err = s.quiesceInterfaceRoomsLocked(ctx, selected); err != nil {
			return failClosed(err)
		}
		if _, err = s.checkpointInterfacesLocked(ctx, store, p.service.interfaceRoot, time.Now()); err != nil {
			return failClosed(err)
		}
		for _, key := range orderedNativeKeys(selected) {
			if err = s.stop(ctx, key); err != nil {
				return failClosed(err)
			}
		}
	}
	unlock, err := store.lock(ctx)
	if err != nil {
		return failClosed(err)
	}
	current, err = store.read()
	var next *roomDocument
	var plans []nativeRoomPlan
	if err == nil {
		next, plans, err = validate(current)
	}
	if err == nil {
		err = store.publish(next)
	}
	unlock()
	if err != nil {
		if errors.Is(err, errNativePublicationUncertain) {
			s.publicationUncertain = true
		}
		return failClosed(err)
	}
	for _, plan := range plans {
		if plan.clientID != id {
			continue
		}
		key := nativeRoomKey{clientID: id, location: plan.location}
		process, startErr := p.interfaceDriver.StartIsolated(ctx, plan)
		ready := startErr == nil && process != nil && process.Running() && process.ownsQuotaInterface() && process.enforcedRoomSpeedMbps() == plan.wireSpeedMbps
		if process != nil {
			s.rooms[key] = &nativeRoomEntry{plan: plan, process: process, ready: ready}
		}
		if !ready {
			// Keep unrelated clients running if we can account and retire
			// the affected generation. Desired config remains committed.
			affected := map[nativeRoomKey]bool{}
			for key := range s.rooms {
				if key.clientID == id {
					affected[key] = true
				}
			}
			if err := retireNativeSelection(ctx, s, store, p.service.interfaceRoot, affected); err != nil {
				return failClosed(err)
			}
			// The requested configuration is durable. Report the failed room
			// through live status; the lifecycle retries it independently.
			return nil
		}
	}
	if _, err = s.checkpointInterfacesLocked(ctx, store, p.service.interfaceRoot, time.Now()); err != nil {
		return failClosed(err)
	}
	return nil
}

// Admit at most one missing eligible room per cycle, with per-room backoff.
// Quota enforcement and retirement always run first. A failed readiness
// attempt is accounted and removed without restarting other clients.
func (p *nativePreparedService) repairMissingNativeRoom(ctx context.Context, retryAt map[nativeRoomKey]time.Time) error {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 9*time.Second {
		return nil
	}
	s := p.service.supervisor
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed || s.publicationUncertain {
		return errNativeInterfaceQuotaUnsafe
	}
	store := p.service.store
	doc, err := store.read()
	if err != nil {
		return err
	}
	plans, err := planNativeInterfaceAdmission(doc, p.service.root, time.Now())
	if err != nil {
		return err
	}
	desired := map[nativeRoomKey]bool{}
	for _, plan := range plans {
		desired[nativeRoomKey{clientID: plan.clientID, location: plan.location}] = true
	}
	for key := range retryAt {
		if !desired[key] {
			delete(retryAt, key)
		}
	}
	for _, plan := range plans {
		key := nativeRoomKey{clientID: plan.clientID, location: plan.location}
		if s.rooms[key] != nil || time.Now().Before(retryAt[key]) {
			continue
		}
		retryAt[key] = time.Now().Add(time.Minute)
		proc, startErr := p.interfaceDriver.StartIsolated(ctx, plan)
		ready := startErr == nil && proc != nil && proc.Running() && proc.ownsQuotaInterface() && proc.enforcedRoomSpeedMbps() == plan.wireSpeedMbps
		if proc != nil {
			s.rooms[key] = &nativeRoomEntry{plan: plan, process: proc, ready: ready}
		}
		// Use a fresh bounded context once a child may have sent packets,
		// even if the startup or accounting-cycle deadline elapsed.
		final, cancel := context.WithTimeout(context.WithoutCancel(ctx), nativeShutdownTimeout)
		defer cancel()
		fail := func(cause error) error {
			s.closed = true
			return errors.Join(errNativeInterfaceQuotaUnsafe, cause, nativeAccountingFault(s.shutdownInterfacesLocked(final, store, p.service.interfaceRoot, 10*time.Second)))
		}
		if !ready {
			if proc != nil {
				if err := retireNativeSelection(final, s, store, p.service.interfaceRoot, map[nativeRoomKey]bool{key: true}); err != nil {
					return fail(err)
				}
			}
			return nil
		}
		states, err := s.checkpointInterfacesLocked(final, store, p.service.interfaceRoot, time.Now())
		if err != nil {
			return fail(err)
		}
		if state, ok := states[key.clientID]; !ok || !state.active() {
			selected := map[nativeRoomKey]bool{}
			for room := range s.rooms {
				if room.clientID == key.clientID {
					selected[room] = true
				}
			}
			if err := retireNativeSelection(final, s, store, p.service.interfaceRoot, selected); err != nil {
				return fail(err)
			}
		}
		return nil
	}
	return nil
}

// The engine build uses the existing reviewed source/toolchain path; the
// native install path never fetches or starts the Manager.
func stageNativePanelEngine(ctx context.Context) (string, func(), error) {
	if err := privateNativePanelRoot(); err != nil {
		return "", func() {}, err
	}
	work, err := os.MkdirTemp(nativePanelRoot, "engine-build-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(work) }
	state.Lock()
	state.progressPath = filepath.Join(work, "stage")
	state.Unlock()
	defer func() { state.Lock(); state.progressPath = ""; state.Unlock() }()
	cmd := installerCommand(ctx, "native_build")
	configureInstallerProcess(cmd)
	cmd.Env = append(cmd.Env, "NATIVE_BUILD_DIR="+work, "OLCRTC_STAGE_FILE="+filepath.Join(work, "stage"))
	logPath := filepath.Join(work, "install.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	cmd.Stdout = f
	cmd.Stderr = f
	err = cmd.Run()
	_ = f.Close()
	state.Lock()
	state.progressPath = ""
	state.Unlock()
	if err != nil {
		failure := installerFailure(err, logPath)
		// Keep diagnostics outside the temporary build workspace.
		if log, openErr := os.Open(logPath); openErr == nil {
			saveErr := publishNativePanelFile(filepath.Join(nativePanelRoot, "install.log"), log, 0o600)
			_ = log.Close()
			if saveErr == nil {
				failure = fmt.Errorf("%w; root-only log: %s", failure, filepath.Join(nativePanelRoot, "install.log"))
			}
		}
		cleanup()
		return "", func() {}, failure
	}
	if err = verifyNativeEngineArtifact(ctx, filepath.Join(work, "olcrtc"), filepath.Join(work, "engine-revision")); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return work, cleanup, nil
}

func deployNativePanelEngine(ctx context.Context, work string) error {
	setOperationStage("deploy")
	f, err := os.Open(filepath.Join(work, "olcrtc"))
	if err != nil {
		return err
	}
	defer f.Close()
	if err = publishNativePanelFile(nativePanelEngine(), f, 0o755); err != nil {
		return err
	}
	record, err := os.ReadFile(filepath.Join(work, "engine-revision"))
	if err != nil {
		return err
	}
	setOperationStage("config")
	if err = publishNativePanelFile(nativePanelRecord, bytes.NewReader(record), 0o600); err != nil {
		return err
	}
	return verifyNativeEngineArtifact(ctx, nativePanelEngine(), nativePanelRecord)
}

// Only the managed, reviewed legacy installation is eligible. Keep the
// original config and revision records as an offline migration backup.
func reviewedLegacyManager() bool {
	parts := strings.Split(readRevisions(), "|")
	return len(parts) == 3 && validRevisions(readRevisions()) && parts[0] == managerRevision && parts[2] == managerPatchVersion
}

func managedLegacyForCutover() bool {
	data, err := os.ReadFile(servicePath)
	return err == nil && bytes.Contains(data, []byte("ExecStart=/usr/local/bin/olcrtc-manager ")) && reviewedLegacyManager()
}

func retireManagedLegacy(ctx context.Context) error {
	if _, err := os.Lstat(servicePath); errors.Is(err, os.ErrNotExist) {
		// A previous attempt may already have removed the unit. Do not
		// delete an unrecognized standalone installation.
		if reviewedLegacyManager() {
			if err := os.Remove(filepath.Join(binDir, "olcrtc-manager")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			_, err = run(ctx, "systemctl", "daemon-reload")
			return err
		}
		return nil
	}
	if !managedLegacyForCutover() {
		return errors.New("legacy OlcRTC service ownership could not be verified")
	}
	if _, err := run(ctx, "systemctl", "disable", "olcrtc-manager.service"); err != nil {
		return err
	}
	if err := os.Remove(servicePath); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(binDir, "olcrtc-manager")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err := run(ctx, "systemctl", "daemon-reload")
	return err
}

func verifyNativePanelPlan(doc *roomDocument) error {
	plans, err := planNativeInterfaceAdmission(doc, nativePanelRooms, time.Now())
	if err != nil {
		return err
	}
	for _, plan := range plans {
		if _, err = nativeIsolationDNS(plan.config); err != nil {
			return err
		}
	}
	return nil
}

func nativePanelOperation(ctx context.Context, operation string) error {
	mode := nativePanelMode()
	if mode == "invalid" {
		return errors.New("invalid OlcRTC native mode: inspect the migration journal")
	}
	switch operation {
	case "restart":
		if mode != "active" {
			return errors.New("OlcRTC native installation is incomplete; run update")
		}
		if err := stopPanelNative(ctx); err != nil {
			return err
		}
		return startPanelNative(ctx)
	case "remove":
		if mode == "" {
			return errors.New("OlcRTC native installation is absent; migrate any legacy installation before removal")
		}
		if mode == "pending" {
			return errors.New("OlcRTC migration pending; complete or recover it before removal")
		}
		if err := stopPanelNative(ctx); err != nil {
			return err
		}
		if _, err := os.Stat(nativeLegacyMarker); err == nil {
			if _, err = os.Stat(nativeLegacyRetired); errors.Is(err, os.ErrNotExist) {
				if err := retireManagedLegacy(ctx); err != nil {
					return err
				}
				if err := publishNativePanelFile(nativeLegacyRetired, strings.NewReader("retired\n"), 0o600); err != nil {
					return err
				}
			}
		}
		if err := writeNativePanelMode("removed"); err != nil {
			return err
		}
		for _, name := range []string{nativePanelEngine(), nativePanelRecord} {
			if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	case "install", "update", "migrate":
	default:
		return errors.New("invalid native OlcRTC operation")
	}
	legacy := false
	if mode == "" || mode == "pending" {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(configPath), ".3x-ui-transaction")); !errors.Is(err, os.ErrNotExist) {
			return errors.New("OlcRTC has an unfinished legacy deployment; review its saved transaction before migration")
		}
		if _, err := os.Lstat(servicePath); err == nil {
			if !managedLegacyForCutover() {
				return errors.New("OlcRTC migration requires the reviewed managed legacy installation")
			}
			legacy = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		} else if mode == "" {
			if err := checkManagedDeployment(); err != nil {
				return err
			}
			if _, err = os.Stat(nativePanelEngine()); err == nil {
				return errors.New("unrecognized existing OlcRTC engine; cannot replace it")
			}
		}
	}
	sourceFromLegacy := legacy
	if mode == "" || mode == "pending" {
		if _, err := os.Lstat(configPath); err == nil {
			sourceFromLegacy = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if sourceFromLegacy {
		doc, err := loadRoomDocument(configPath)
		if err != nil {
			return err
		}
		if _, err = inspectLegacyMigration(doc, time.Now()); err != nil {
			return err
		}
		if err = verifyNativePanelPlan(doc); err != nil {
			return err
		}
	}
	// Build before stopping existing rooms. For a first cutover, dependencies
	// are installed before checking the kernel prerequisites.
	work, cleanup, err := stageNativePanelEngine(ctx)
	if err != nil {
		return err
	}
	defer cleanup()
	if err = inspectNativeIsolationHost(nativePanelRooms); err != nil {
		return err
	}
	if mode == "active" || mode == "removed" {
		if err = stopPanelNative(ctx); err != nil {
			return err
		}
		if err = deployNativePanelEngine(ctx, work); err != nil {
			return err
		}
		if err = writeNativePanelMode("active"); err != nil {
			return err
		}
		return startPanelNative(ctx)
	}
	// Pending is durable before excluding the old writer. After interruption
	// only an explicit retry can proceed; APIs never resume the old backend.
	if mode != "pending" {
		if err = writeNativePanelMode("pending"); err != nil {
			return err
		}
	}
	if legacy {
		if _, err = os.Stat(nativeLegacyMarker); errors.Is(err, os.ErrNotExist) {
			if err = publishNativePanelFile(nativeLegacyMarker, strings.NewReader(strconv.FormatInt(time.Now().Unix(), 10)+"\n"), 0o600); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if _, err = run(ctx, "systemctl", "disable", "--now", "olcrtc-manager.service"); err != nil {
			return err
		}
		if result, err := run(ctx, "systemctl", "show", "olcrtc-manager.service", "--property=Result", "--value"); err != nil || result != "success" {
			return errors.New("legacy Manager did not stop cleanly; migration remains pending")
		}
		stamp, err := os.ReadFile(nativeLegacyMarker)
		since, err2 := strconv.ParseInt(strings.TrimSpace(string(stamp)), 10, 64)
		if err != nil || err2 != nil || since <= 0 {
			return errors.New("legacy cutover journal is invalid")
		}
		logs, err := run(ctx, "journalctl", "-u", "olcrtc-manager.service", "--since", "@"+strconv.FormatInt(since, 10), "--no-pager", "-o", "cat")
		if err != nil || strings.Contains(logs, "final quota collection failed") {
			return errors.New("legacy final accounting could not be confirmed; migration remains pending")
		}
	}
	stopped, err := nativeLegacyStopped(ctx)
	if err != nil || !stopped {
		return errors.New("legacy OlcRTC process ownership is unresolved")
	}
	var doc *roomDocument
	if sourceFromLegacy {
		doc, err = loadRoomDocument(configPath)
		if err != nil {
			return err
		}
		if _, err = inspectLegacyMigration(doc, time.Now()); err != nil {
			return err
		}
	} else {
		doc, err = parseRoomDocument([]byte(`{"version":1,"name":"OlcRTC","clients":[]}`))
		if err != nil {
			return err
		}
	}
	if err = verifyNativePanelPlan(doc); err != nil {
		return err
	}
	store, err := openNativeAccountingStore(nativePanelStore, doc)
	if err != nil {
		return err
	}
	if err = doc.confirmSnapshot(store.path); err != nil {
		return errors.New("native migration copy differs from the frozen source; manual review required")
	}
	if sourceFromLegacy {
		if err = doc.checkLiveMigrationSource(configPath); err != nil {
			return err
		}
	}
	if err = deployNativePanelEngine(ctx, work); err != nil {
		return err
	}
	// Publish the backend decision before any native traffic. No automatic
	// rollback to a stale legacy ledger is permitted after this point.
	if err = writeNativePanelMode("active"); err != nil {
		return err
	}
	return startPanelNative(ctx)
}

func nativeMigrationCanActivate(doc *roomDocument) bool {
	return managedLegacyForCutover() && verifyNativePanelPlan(doc) == nil
}
