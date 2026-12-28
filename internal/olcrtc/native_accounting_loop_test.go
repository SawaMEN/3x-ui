package olcrtc

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNativeAccountingCyclesRetryAndStopOnUncertainPublication(t *testing.T) {
	ticks := make(chan time.Time, 3)
	for i := 0; i < cap(ticks); i++ {
		ticks <- time.Now()
	}
	calls := 0
	var reports []nativeAccountingCycle
	err := runNativeAccountingCycles(context.Background(), ticks, time.Second, func(ctx context.Context) error {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("accounting cycle has no deadline")
		}
		switch calls {
		case 1:
			return errors.New("temporary measurement failure")
		case 2:
			return nil
		default:
			return errors.Join(errNativePublicationUncertain, errors.New("private storage path"))
		}
	}, func(cycle nativeAccountingCycle) {
		reports = append(reports, cycle)
	})
	if !errors.Is(err, errNativePublicationUncertain) || calls != 3 || len(reports) != 3 {
		t.Fatal("accounting loop did not stop on uncertain publication")
	}
	if reports[0].Available || !reports[1].Available || reports[2].Available {
		t.Fatal("accounting health does not reflect cycle results")
	}
}

func TestNativeAccountingCyclesRespectCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := runNativeAccountingCycles(ctx, make(chan time.Time), time.Second, func(context.Context) error {
		calls++
		cancel()
		return nil
	}, nil)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("accounting loop did not stop after cancellation")
	}
	err = runNativeAccountingCycles(ctx, make(chan time.Time), time.Second, func(context.Context) error {
		calls++
		return nil
	}, nil)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("cancelled service started accounting")
	}
}

func TestNativeAccountingCyclesReportTimeout(t *testing.T) {
	ticks := make(chan time.Time)
	close(ticks)
	var report nativeAccountingCycle
	err := runNativeAccountingCycles(context.Background(), ticks, time.Nanosecond, func(ctx context.Context) error {
		<-ctx.Done()
		return nil
	}, func(cycle nativeAccountingCycle) {
		report = cycle
	})
	if err != nil || report.Available || report.CheckedAt.IsZero() {
		t.Fatal("timed-out collection was reported as available")
	}
}

func TestNativeConfigurationServiceAccountingLoopValidatesLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service := &nativeConfigurationService{}
	if err := service.runAccountingLoop(ctx, time.Second, time.Second, nil); err == nil {
		t.Fatal("accounting started without dependencies")
	}
	service.store = &nativeAccountingStore{}
	service.supervisor = newNativeRoomSupervisor(nil)
	if err := service.runAccountingLoop(ctx, time.Second, 2*time.Second, nil); err == nil {
		t.Fatal("accounting accepted a timeout longer than the interval")
	}
	cancel()
	if err := service.runAccountingLoop(ctx, time.Second, time.Second, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled lifecycle started accounting")
	}
}
