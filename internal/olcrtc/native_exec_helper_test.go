package olcrtc

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
)

func init() {
	if os.Getenv("OLCRTC_NATIVE_EXEC_HELPER") != "1" {
		return
	}
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	data, err := os.ReadFile(os.Args[len(os.Args)-1])
	if err != nil {
		os.Exit(3)
	}
	var config struct {
		Crypto struct {
			Key string `json:"key"`
		} `json:"crypto"`
		Stats struct {
			Listen string `json:"listen"`
		} `json:"stats"`
	}
	if json.Unmarshal(data, &config) != nil || config.Stats.Listen == "" {
		os.Exit(4)
	}
	id, err := nativeStatsKeyID(config.Crypto.Key)
	if err != nil {
		os.Exit(5)
	}
	listener, err := net.Listen("tcp4", config.Stats.Listen)
	if err != nil {
		os.Exit(6)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/stats" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w,
			`{"link":"connecting","keys":{"%s":{"up":0,"down":0}},"total":{"up":0,"down":0}}`, id)
	})
	if err := http.Serve(listener, handler); err != nil {
		os.Exit(7)
	}
	os.Exit(0)
}
