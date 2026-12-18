package runtime

import (
	"context"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestUpdateTuicInboundResyncsBridgeOnTagRename(t *testing.T) {
	resyncs := 0
	local := NewLocal(LocalDeps{SetNeedRestart: func() { resyncs++ }})
	oldInbound := &model.Inbound{Id: 940001, Tag: "old-tuic-tag", Protocol: model.TUIC, Enable: true, Settings: `{"clients":[]}`}
	newInbound := *oldInbound
	newInbound.Tag = "new-tuic-tag"

	if err := local.updateTuicInbound(context.Background(), oldInbound, &newInbound); err != nil {
		t.Fatalf("updateTuicInbound: %v", err)
	}
	if resyncs != 1 {
		t.Fatalf("Xray bridge resync count = %d, want 1", resyncs)
	}
}

func TestUpdateTuicInboundDoesNotResyncForProfileOnlyChange(t *testing.T) {
	resyncs := 0
	local := NewLocal(LocalDeps{SetNeedRestart: func() { resyncs++ }})
	oldInbound := &model.Inbound{Id: 940002, Tag: "tuic-tag", Protocol: model.TUIC, Enable: true, Settings: `{"clients":[],"congestion_control":"bbr"}`}
	newInbound := *oldInbound
	newInbound.Settings = `{"clients":[],"congestion_control":"cubic","log_level":"debug"}`

	if err := local.updateTuicInbound(context.Background(), oldInbound, &newInbound); err != nil {
		t.Fatalf("updateTuicInbound: %v", err)
	}
	if resyncs != 0 {
		t.Fatalf("profile-only update triggered %d Xray restarts, want 0", resyncs)
	}
}

func TestNativeCoreOwnsTuic(t *testing.T) {
	for core, want := range map[string]bool{
		"xray":              false,
		"sing-box":          true,
		"hiddify-core":      true,
		"sing-box-upstream": true,
	} {
		local := NewLocal(LocalDeps{CoreType: func() string { return core }})
		if got := local.nativeCoreOwnsTuic(); got != want {
			t.Fatalf("core %q: nativeCoreOwnsTuic = %v, want %v", core, got, want)
		}
	}
	if NewLocal(LocalDeps{}).nativeCoreOwnsTuic() {
		t.Fatal("an unset CoreType must keep the embedded TUIC server")
	}
}
