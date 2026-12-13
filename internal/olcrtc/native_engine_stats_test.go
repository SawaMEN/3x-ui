package olcrtc

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeEngineStatsValidatesSingleRoom(t *testing.T) {
	key := strings.Repeat("ab", 32)
	id, err := nativeStatsKeyID(key)
	if err != nil || len(id) != 16 {
		t.Fatal("invalid key identity")
	}
	body := []byte(fmt.Sprintf(`{"link":"up","keys":{"%s":{"up":12,"down":34}},"total":{"up":12,"down":34}}`, id))
	got, err := decodeNativeEngineStats(body, id)
	if err != nil || got.link != "up" || got.up != 12 || got.down != 34 || got.bytes != 46 {
		t.Fatalf("unexpected statistics: %+v, %v", got, err)
	}
	for _, raw := range []string{
		`{"link":"up","keys":{},"total":{"up":1,"down":0}}`,
		`{"link":"up","keys":{"other":{"up":1,"down":0}},"total":{"up":1,"down":0}}`,
		`{"link":"unknown","keys":{},"total":{"up":0,"down":0}}`,
		`{"link":"up","keys":{},"total":{"up":0}}`,
		`{"link":"up","keys":null,"total":{"up":0,"down":0}}`,
		`{"link":"up","link":"down","keys":{},"total":{"up":0,"down":0}}`,
		fmt.Sprintf(`{"link":"up","keys":{"%s":{"up":18446744073709551615,"down":1}},"total":{"up":18446744073709551615,"down":1}}`, id),
	} {
		if _, err := decodeNativeEngineStats([]byte(raw), id); err == nil {
			t.Fatal("invalid statistics accepted")
		}
	}
	zero, err := decodeNativeEngineStats([]byte(`{"link":"connecting","keys":{},"total":{"up":0,"down":0}}`), id)
	if err != nil || zero.bytes != 0 || zero.link != "connecting" {
		t.Fatal("valid initial empty statistics rejected")
	}
}

func TestPollNativeEngineStatsOnlyReadsLocalEndpoint(t *testing.T) {
	key := strings.Repeat("cd", 32)
	id, err := nativeStatsKeyID(key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/stats" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `{"link":"up","keys":{"%s":{"up":10,"down":20}},"total":{"up":10,"down":20}}`, id)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	got, err := pollNativeEngineStats(context.Background(), port, key)
	if err != nil || got.bytes != 30 || got.link != "up" {
		t.Fatalf("local engine statistics failed: %+v, %v", got, err)
	}
}

func TestPollNativeEngineStatsRejectsRedirectAndOversize(t *testing.T) {
	key := strings.Repeat("ab", 32)
	for _, handler := range []http.HandlerFunc{
		func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/other", http.StatusFound)
		},
		func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, strings.Repeat("x", maxNativeStatsBytes+1))
		},
	} {
		server := httptest.NewServer(handler)
		port := server.Listener.Addr().(*net.TCPAddr).Port
		_, err := pollNativeEngineStats(context.Background(), port, key)
		server.Close()
		if err == nil {
			t.Fatal("unsafe or malformed local statistics response accepted")
		}
	}
}
