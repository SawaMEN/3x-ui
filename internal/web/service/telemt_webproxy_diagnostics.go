package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"
)

var errTelemtWebRuntimeUnsupported = errors.New("эта версия Telemt не поддерживает диагностику WEB runtime")

// TelemtWebRuntimeDiagnostics is a bounded, read-only view of Telemt's
// authenticated runtime endpoint. Session IDs, user secrets and request bodies
// are deliberately excluded from this panel API response.
type TelemtWebRuntimeDiagnostics struct {
	Available          bool            `json:"available"`
	Lifecycle          string          `json:"lifecycle"`
	Reason             string          `json:"reason,omitempty"`
	AcceptingSessions  bool            `json:"acceptingSessions"`
	Listeners          []string        `json:"listeners"`
	Capacity           json.RawMessage `json:"capacity,omitempty"`
	CarrierNegotiation json.RawMessage `json:"carrierNegotiation,omitempty"`
	ActiveSessions     *int            `json:"activeSessions,omitempty"`
	CheckedAt          time.Time       `json:"checkedAt"`
}

func (TelemtService) WebProxyRuntimeDiagnostics(ctx context.Context) (TelemtWebRuntimeDiagnostics, error) {
	state, err := readTelemtWebState()
	if err != nil {
		return TelemtWebRuntimeDiagnostics{}, err
	}
	if !state.Enabled {
		return TelemtWebRuntimeDiagnostics{}, errors.New("WEB Proxy не включён")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := telemtAPIRequest(http.MethodGet, "/v1/runtime/web/status")
	if err != nil {
		return TelemtWebRuntimeDiagnostics{}, err
	}
	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return readTelemtWebRuntimeDiagnostics(client, request.WithContext(ctx))
}

func readTelemtWebRuntimeDiagnostics(client *http.Client, request *http.Request) (TelemtWebRuntimeDiagnostics, error) {
	response, err := client.Do(request)
	if err != nil {
		return TelemtWebRuntimeDiagnostics{}, fmt.Errorf("Telemt WEB runtime API: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
		return TelemtWebRuntimeDiagnostics{}, errTelemtWebRuntimeUnsupported
	}
	if response.StatusCode != http.StatusOK {
		return TelemtWebRuntimeDiagnostics{}, fmt.Errorf("Telemt WEB runtime API вернул HTTP %d", response.StatusCode)
	}
	var payload struct {
		OK   bool `json:"ok"`
		Data struct {
			Available          bool            `json:"available"`
			Lifecycle          string          `json:"lifecycle"`
			Reason             string          `json:"reason"`
			Listeners          []string        `json:"listeners"`
			Capacity           json.RawMessage `json:"capacity"`
			CarrierNegotiation json.RawMessage `json:"carrier_negotiation"`
			ConfigEnabled      *bool           `json:"effective_config_enabled"`
			Ingress            struct {
				AcceptingConnections *bool  `json:"accepting_connections"`
				Reason               string `json:"reason"`
			} `json:"ingress"`
			OperatorLifecycle struct {
				AdmittingNewWork *bool  `json:"effective_new_work_admission"`
				State            string `json:"state"`
			} `json:"operator_lifecycle"`
			Runtime *struct {
				Manager *struct {
					Sessions        int   `json:"sessions"`
					IssuanceEnabled *bool `json:"issuance_enabled"`
				} `json:"manager"`
			} `json:"runtime"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 256<<10)).Decode(&payload); err != nil {
		return TelemtWebRuntimeDiagnostics{}, fmt.Errorf("ошибка чтения WEB runtime: %w", err)
	}
	if !payload.OK {
		return TelemtWebRuntimeDiagnostics{}, errors.New("Telemt отклонил запрос диагностики WEB")
	}
	data := payload.Data
	diagnostics := TelemtWebRuntimeDiagnostics{
		Available:          data.Available,
		Lifecycle:          data.Lifecycle,
		Reason:             data.Reason,
		AcceptingSessions:  data.Available && data.Lifecycle == "running",
		Listeners:          data.Listeners,
		Capacity:           data.Capacity,
		CarrierNegotiation: data.CarrierNegotiation,
		CheckedAt:          time.Now().UTC(),
	}
	if !diagnostics.AcceptingSessions && diagnostics.Reason == "" {
		diagnostics.Reason = data.Lifecycle
	}
	diagnostics.applyAdmissionGate(data.ConfigEnabled, "web_disabled")
	diagnostics.applyAdmissionGate(data.Ingress.AcceptingConnections, data.Ingress.Reason)
	diagnostics.applyAdmissionGate(data.OperatorLifecycle.AdmittingNewWork, data.OperatorLifecycle.State)
	if data.Runtime != nil && data.Runtime.Manager != nil {
		diagnostics.ActiveSessions = &data.Runtime.Manager.Sessions
		diagnostics.applyAdmissionGate(data.Runtime.Manager.IssuanceEnabled, "issuance_disabled")
	}
	return diagnostics, nil
}

func (d *TelemtWebRuntimeDiagnostics) applyAdmissionGate(open *bool, reason string) {
	if open == nil || *open {
		return
	}
	d.AcceptingSessions = false
	if d.Reason == "" {
		d.Reason = reason
	}
}

func verifyTelemtWebRuntime(status TelemtWebRuntimeDiagnostics, addr string) error {
	if !status.AcceptingSessions {
		reason := status.Reason
		if reason == "" {
			reason = status.Lifecycle
		}
		return fmt.Errorf("Telemt WEB runtime is not accepting new sessions (%q)", reason)
	}
	if !slices.Contains(status.Listeners, addr) {
		return fmt.Errorf("Telemt WEB runtime has no listener on %s", addr)
	}
	return nil
}
