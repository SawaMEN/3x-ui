package runtime

import (
	"context"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestOfficialSidecarClientChangesDoNotRequestSpeedBrokerApply(t *testing.T) {
	for _, protocol := range []model.Protocol{model.Mieru, model.Sudoku} {
		t.Run(string(protocol), func(t *testing.T) {
			applies := 0
			local := NewLocal(LocalDeps{RequestConfigApply: func(context.Context) error { applies++; return nil }})
			ib := &model.Inbound{Protocol: protocol, Enable: true}
			c := model.Client{Enable: true, SpeedLimit: &model.ClientSpeedLimit{Enabled: true, UploadMbps: 1}}
			if err := local.AddClient(context.Background(), ib, c); err != nil {
				t.Fatal(err)
			}
			if err := local.UpdateUser(context.Background(), ib, "alice", c); err != nil {
				t.Fatal(err)
			}
			if err := local.RemoveUser(context.Background(), ib, "alice"); err != nil {
				t.Fatal(err)
			}
			if applies != 0 {
				t.Fatalf("official sidecar triggered a speed broker apply: %d", applies)
			}
		})
	}
}
