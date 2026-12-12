package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/mtproto"
	"github.com/SawaMEN/3x-ui/v3/internal/web/runtime"
)

func mtprotoTelemtConfigPath(t *testing.T, inboundId int) string {
	t.Helper()
	return filepath.Join(os.Getenv("XUI_BIN_FOLDER"), "mtproto", fmt.Sprintf("telemt-%d.toml", inboundId))
}

func readTelemtConfig(t *testing.T, inboundId int) string {
	t.Helper()
	data, err := os.ReadFile(mtprotoTelemtConfigPath(t, inboundId))
	if err != nil {
		t.Fatalf("read Telemt config: %v", err)
	}
	return string(data)
}

func TestResetMtprotoQuotaRestartsDepletedInbound(t *testing.T) {
	setupConflictDB(t)
	pidFile := installFakeMtg(t)
	manager := mtproto.GetManager()
	manager.StopAll()
	t.Cleanup(manager.StopAll)
	runtime.SetManager(runtime.NewManager(runtime.LocalDeps{APIPort: func() int { return 0 }}))
	t.Cleanup(func() { runtime.SetManager(nil) })
	seedInboundConflict(t, "mt-reset-depleted", "", 46109, model.MTProto, "", `{"clients":[{"email":"depleted","enable":true,"secret":"`+mtprotoTestSecretA+`"}]}`)
	ib := loadInboundByTag(t, "mt-reset-depleted")
	seedClientTraffic(t, ib.Id, "depleted", false)
	if err := (&InboundService{}).ResetClientTrafficByEmail("depleted"); err != nil {
		t.Fatal(err)
	}
	waitForSpawns(t, pidFile, 1)
	if !strings.Contains(readTelemtConfig(t, ib.Id), "00112233445566778899aabbccddeeff") {
		t.Fatal("reset did not restore the client's Telemt credential")
	}
}

// Direct sponsored profiles remain outside the automatically managed core route.
func TestUpdateInboundMtprotoDirectUnchangedDoesNotRestart(t *testing.T) {
	setupConflictDB(t)
	pidFile := installFakeMtg(t)
	runtime.SetManager(runtime.NewManager(runtime.LocalDeps{APIPort: func() int { return 0 }}))
	t.Cleanup(func() { runtime.SetManager(nil) })

	seedInboundConflict(t, "mt-apply", "", 46101, model.MTProto,
		"",
		`{"clients":[`+
			`{"email":"mtga","secret":"`+mtprotoTestSecretA+`","enable":true,"adTag":"0123456789abcdef0123456789abcdef"},`+
			`{"email":"mtgb","secret":"`+mtprotoTestSecretB+`","enable":true}]}`)
	seeded := loadInboundByTag(t, "mt-apply")
	if mtprotoRoutesThroughXray(seeded) {
		t.Fatal("fixture must use the direct sponsored profile")
	}
	seedClientTraffic(t, seeded.Id, "mtga", true)
	seedClientTraffic(t, seeded.Id, "mtgb", true)

	svc := &InboundService{}
	primed, ok := mtproto.InstanceFromInbound(seeded)
	if !ok {
		t.Fatal("seed inbound must produce a Telemt instance")
	}
	if err := mtproto.GetManager().Ensure(primed); err != nil {
		t.Fatalf("prime Telemt: %v", err)
	}
	t.Cleanup(func() { mtproto.GetManager().Remove(seeded.Id) })
	waitForSpawns(t, pidFile, 1)
	primedConfig := readTelemtConfig(t, seeded.Id)

	saveAndAssertKept := func(t *testing.T, mutate func(*model.Inbound)) {
		t.Helper()
		update := *loadInboundByTag(t, "mt-apply")
		mutate(&update)
		_, needRestart, err := svc.UpdateInbound(&update)
		if err != nil {
			t.Fatalf("UpdateInbound: %v", err)
		}
		if needRestart || mtprotoRoutesThroughXray(loadInboundByTag(t, "mt-apply")) {
			t.Fatal("a direct MTProto-only edit must not change routing or request an xray restart")
		}
		assertNoNewSpawns(t, pidFile, 1)
		if got := readTelemtConfig(t, seeded.Id); got != primedConfig {
			t.Fatalf("config rewritten on a no-op edit:\nbefore:\n%s\nafter:\n%s", primedConfig, got)
		}
	}

	t.Run("unchangedSaveKeepsProcess", func(t *testing.T) {
		saveAndAssertKept(t, func(*model.Inbound) {})
	})

	t.Run("remarkOnlyEditKeepsProcess", func(t *testing.T) {
		saveAndAssertKept(t, func(ib *model.Inbound) { ib.Remark = "renamed while users stay connected" })
	})

	t.Run("rekeyedSecretRestartsProcess", func(t *testing.T) {
		update := *loadInboundByTag(t, "mt-apply")
		update.Settings = strings.Replace(update.Settings, mtprotoTestSecretA, mtprotoTestSecretD, 1)
		if !strings.Contains(update.Settings, mtprotoTestSecretD) {
			t.Fatal("fixture must contain the re-keyed secret")
		}
		_, needRestart, err := svc.UpdateInbound(&update)
		if err != nil {
			t.Fatalf("UpdateInbound: %v", err)
		}
		if needRestart || mtprotoRoutesThroughXray(loadInboundByTag(t, "mt-apply")) {
			t.Fatal("a direct MTProto secret change must not change routing or request an xray restart")
		}
		waitForSpawns(t, pidFile, 2)
		if got := readTelemtConfig(t, seeded.Id); !strings.Contains(got, "303132333435363738393a3b3c3d3e3f") {
			t.Fatalf("restarted Telemt config must carry the normalized base secret:\n%s", got)
		}
	})
}

func TestMtprotoWebApplyQueueCoalescesConcurrentEdits(t *testing.T) {
	var queue mtprotoWebApplyQueue
	started := make(chan struct{})
	release := make(chan struct{})
	second := make(chan struct{}, 1)
	calls := 0
	apply := func() {
		calls++
		if calls == 1 {
			close(started)
			<-release
			return
		}
		second <- struct{}{}
	}
	queue.schedule(apply)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("reconciliation did not start")
	}
	for i := 0; i < 100; i++ {
		queue.schedule(apply)
	}
	close(release)
	select {
	case <-second:
	case <-time.After(time.Second):
		t.Fatal("pending reconciliation was lost")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		queue.mu.Lock()
		running := queue.running
		queue.mu.Unlock()
		if !running {
			if calls != 2 {
				t.Fatalf("reconciliation ran %d times, want 2", calls)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("reconciliation did not finish")
}
