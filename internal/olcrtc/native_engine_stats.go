package olcrtc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

const maxNativeStatsBytes = 64 << 10

type nativeEngineStats struct {
	link  string
	up    uint64
	down  uint64
	bytes uint64
}

type nativeStatsDirection struct {
	Up   *uint64 `json:"up"`
	Down *uint64 `json:"down"`
}

// The engine exposes a stable truncated SHA-256 identifier, not the room
// secret. Use it only to verify that a one-key room's counters belong to
// the expected room. Neither the key nor its identifier leaves this module.
func nativeStatsKeyID(key string) (string, error) {
	raw, err := hex.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return "", errors.New("invalid OlcRTC statistics key")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8]), nil
}

func decodeNativeEngineStats(body []byte, expectedID string) (nativeEngineStats, error) {
	var result nativeEngineStats
	if len(body) > maxNativeStatsBytes {
		return result, errors.New("OlcRTC statistics response is too large")
	}
	if err := validateRoomDocumentKeys(body); err != nil {
		return result, errors.New("invalid OlcRTC statistics response")
	}
	var data struct {
		Link  string                          `json:"link"`
		Keys  map[string]nativeStatsDirection `json:"keys"`
		Total *nativeStatsDirection           `json:"total"`
	}
	if err := json.Unmarshal(body, &data); err != nil || data.Keys == nil ||
		data.Total == nil || data.Total.Up == nil || data.Total.Down == nil {
		return result, errors.New("invalid OlcRTC statistics response")
	}
	switch data.Link {
	case "connecting", "up", "down":
	default:
		return result, errors.New("unknown OlcRTC room state")
	}
	// The panel plans a single room key per process. Reject a response
	// containing another key rather than attributing its bytes incorrectly.
	var up, down uint64
	for id, counts := range data.Keys {
		if id != expectedID || counts.Up == nil || counts.Down == nil {
			return result, errors.New("OlcRTC statistics do not match the expected room")
		}
		up, down = *counts.Up, *counts.Down
	}
	if up != *data.Total.Up || down != *data.Total.Down || down > ^uint64(0)-up {
		return result, errors.New("inconsistent OlcRTC statistics totals")
	}
	return nativeEngineStats{link: data.Link, up: up, down: down, bytes: up + down}, nil
}

// pollNativeEngineStats reads a known local engine endpoint. The address
// is constructed from a supervisor-owned port; remote hosts, proxies and
// redirects are deliberately unsupported. This is not a discovery scan.
// A zero counter before the first metered stream does not prove identity.
func pollNativeEngineStats(ctx context.Context, port int, roomKey string) (nativeEngineStats, error) {
	var result nativeEngineStats
	if port < 1 || port > 65535 {
		return result, errors.New("invalid OlcRTC statistics port")
	}
	id, err := nativeStatsKeyID(roomKey)
	if err != nil {
		return result, err
	}
	transport := &http.Transport{
		Proxy:             nil,
		DialContext:       (&net.Dialer{Timeout: time.Second}).DialContext,
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://127.0.0.1:"+strconv.Itoa(port)+"/stats", nil)
	if err != nil {
		return result, errors.New("cannot construct OlcRTC statistics request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return result, errors.New("OlcRTC local statistics unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return result, errors.New("OlcRTC local statistics returned an error")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxNativeStatsBytes+1))
	if err != nil {
		return result, errors.New("cannot read OlcRTC statistics")
	}
	return decodeNativeEngineStats(body, id)
}
