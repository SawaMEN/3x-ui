package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
)

const antiDPIPolicyKey = "antiDPIPolicyV1"

type AntiDPIPolicyState struct {
	Current   antidpi.Policy  `json:"current"`
	Previous  *antidpi.Policy `json:"previous,omitempty"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

func readAntiDPIPolicy() (AntiDPIPolicyState, error) {
	var state AntiDPIPolicyState
	raw, err := firewallSetting(antiDPIPolicyKey, `{"current":{}}`)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return state, err
	}
	state.Current, err = antidpi.NormalizePolicy(state.Current)
	if err != nil {
		return state, err
	}
	if state.Previous != nil {
		previous, err := antidpi.NormalizePolicy(*state.Previous)
		if err != nil {
			return state, err
		}
		state.Previous = &previous
	}
	return state, nil
}

// changeAntiDPIPolicy holds the same lock as runtime reconciliation. The
// previous validated policy is saved with the current one in a single DB
// value. No unrelated firewall state is captured or restored.
func changeAntiDPIPolicy(ctx context.Context, requested *antidpi.Policy) error {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	state, err := readAntiDPIPolicy()
	if err != nil {
		return err
	}
	if requested == nil {
		if state.Previous == nil {
			return fmt.Errorf("no previous Anti-DPI policy")
		}
		requested = state.Previous
	}
	next, err := antidpi.NormalizePolicy(*requested)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(next, state.Current) {
		return nil
	}
	settings, err := readAntiDPISourceSettings()
	if err != nil {
		return err
	}
	if settings.GeoNew && len(next.Ports) == 0 {
		return fmt.Errorf("disable GeoIP new connections before clearing explicit inbound ports")
	}
	mode, err := antiDPIMode()
	if err != nil {
		return err
	}
	if mode != "off" {
		if err := reconcileAntiDPIPolicyLocked(ctx, mode, true, next); err != nil {
			recordAntiDPIError(err)
			return err
		}
	}
	previous := state.Current
	state.Current, state.Previous, state.UpdatedAt = next, &previous, time.Now().UTC()
	raw, err := json.Marshal(state)
	if err == nil {
		err = (&SettingService{}).setString(antiDPIPolicyKey, string(raw))
	}
	if err != nil && mode != "off" {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		err = errors.Join(err, reconcileAntiDPIPolicyLocked(rollbackCtx, mode, false, previous))
	}
	recordAntiDPIError(err)
	return err
}

func SaveAntiDPIPolicy(ctx context.Context, policy antidpi.Policy) error {
	return changeAntiDPIPolicy(ctx, &policy)
}

func RollbackAntiDPIPolicy(ctx context.Context) error {
	return changeAntiDPIPolicy(ctx, nil)
}
