package controller

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestComponentAutoPreferencesPersistAndDefaultOff(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	m := newComponentUpdateManager()
	m.inspect = func(_ context.Context, key string, _ bool) (componentInspection, error) {
		return componentInspection{installed: key == "zapret2", eligible: true}, nil
	}
	ctx := context.Background()
	initial, err := m.snapshot()
	if err != nil || len(initial.Enabled) != 0 {
		t.Fatalf("unexpected default preferences: %+v, %v", initial, err)
	}
	if err := m.setAuto(ctx, "sudoku", true); err == nil {
		t.Fatal("enabled automatic updates for a missing component")
	}
	if err := m.setAuto(ctx, "not-a-component", true); err == nil {
		t.Fatal("accepted unknown component")
	}
	if err := m.setAuto(ctx, "zapret2", true); err != nil {
		t.Fatal(err)
	}
	reloaded := newComponentUpdateManager()
	snapshot, err := reloaded.snapshot()
	if err != nil || !snapshot.Enabled["zapret2"] || len(snapshot.Enabled) != 1 {
		t.Fatalf("preferences not persisted: %+v, %v", snapshot, err)
	}
	if err := reloaded.setAuto(ctx, "zapret2", false); err != nil {
		t.Fatal(err)
	}
	snapshot, err = newComponentUpdateManager().snapshot()
	if err != nil || len(snapshot.Enabled) != 0 {
		t.Fatalf("disabled preference remained on disk: %+v, %v", snapshot, err)
	}
}

func TestComponentAutoSchedulerOnlyUpdatesEnabledInstalledComponents(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	m := newComponentUpdateManager()
	m.ctx = context.Background()
	var mu sync.Mutex
	var applied []string
	m.inspect = func(_ context.Context, key string, local bool) (componentInspection, error) {
		// OpenFlux was installed when the preference was saved, but removed
		// before the scheduled check. It must not be reinstalled.
		return componentInspection{installed: key != "openflux" || local, eligible: true, update: true}, nil
	}
	m.apply = func(_ context.Context, key, operation string) error {
		mu.Lock()
		defer mu.Unlock()
		applied = append(applied, key+":"+operation)
		return nil
	}
	for _, key := range []string{"zapret2", "openflux"} {
		if err := m.setAuto(m.ctx, key, true); err != nil {
			t.Fatal(err)
		}
	}
	m.scheduleDue()
	m.wg.Wait()
	m.scheduleDue()
	m.wg.Wait()
	m.scheduleDue()
	m.wg.Wait()
	snapshot, err := m.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 1 || applied[0] != "zapret2:update" {
		t.Fatalf("unexpected automatic operations: %v", applied)
	}
	if snapshot.Jobs["zapret2"].State != "success" || snapshot.Jobs["openflux"].State != "skipped" {
		t.Fatalf("unexpected job results: %+v", snapshot.Jobs)
	}
	if snapshot.Enabled["openflux"] || !snapshot.Enabled["zapret2"] {
		t.Fatalf("removed component retained opt-in: %+v", snapshot.Enabled)
	}
	if time.Until(m.next["zapret2"]) < 23*time.Hour {
		t.Fatalf("next scheduled check is not daily: %v", m.next["zapret2"])
	}
}

func TestComponentJobReportsProgressAndRejectsConcurrentOperations(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	m := newComponentUpdateManager()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.ctx = ctx
	started := make(chan struct{})
	release := make(chan struct{})
	m.inspect = func(_ context.Context, _ string, local bool) (componentInspection, error) {
		return componentInspection{installed: local, eligible: true}, nil
	}
	m.apply = func(ctx context.Context, _, _ string) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() {
		cancel()
		m.wg.Wait()
	}()
	job, err := m.submit("sudoku", "install", false)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != "running" || job.Stage != "checking" {
		t.Fatalf("unexpected initial job: %+v", job)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("installer did not start")
	}
	snapshot, err := m.snapshot()
	if err != nil || snapshot.Active != "sudoku" || snapshot.Jobs["sudoku"].Stage != "applying" {
		t.Fatalf("running job not exposed: %+v, %v", snapshot, err)
	}
	if _, err := m.submit("zapret2", "install", false); err == nil {
		t.Fatal("allowed concurrent component operations")
	}
	close(release)
	m.wg.Wait()
	snapshot, err = m.snapshot()
	if err != nil || snapshot.Active != "" || snapshot.Jobs["sudoku"].State != "success" || snapshot.Jobs["sudoku"].Stage != "complete" {
		t.Fatalf("completed job not exposed: %+v, %v", snapshot, err)
	}
}

func TestVetroffScheduledUpdateRespectsOptIn(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	m := newComponentUpdateManager()
	m.ctx = t.Context()
	installed, available := true, true
	m.inspect = func(_ context.Context, key string, _ bool) (componentInspection, error) {
		return componentInspection{installed: installed, eligible: key == "vetroff", update: available}, nil
	}
	runs := 0
	m.apply = func(_ context.Context, key, op string) error {
		if key != "vetroff" || op != "update" {
			t.Errorf("unexpected operation %q on %q", op, key)
		}
		runs++
		return nil
	}
	tick := func() {
		m.next["vetroff"] = time.Time{}
		m.scheduleDue()
		m.wg.Wait()
	}
	tick()
	if runs != 0 {
		t.Fatal("auto-update enabled without user choice")
	}
	if err := m.setAuto(m.ctx, "vetroff", true); err != nil {
		t.Fatal(err)
	}
	tick()
	if runs != 1 {
		t.Fatal("scheduled update did not run")
	}
	available = false
	tick()
	installed, available = false, true
	tick()
	if runs != 1 || m.enabled["vetroff"] {
		t.Fatal("current or removed core was installed again")
	}
}
