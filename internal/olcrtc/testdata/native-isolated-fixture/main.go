// A local-only fixture for privileged namespace CI. It is not an OlcRTC
// provider or a replacement for validation against the installed engine.
package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "serve" {
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if err := os.WriteFile(os.Args[2], []byte(r.RemoteAddr), 0600); err != nil {
				http.Error(w, "marker unavailable", 500)
				return
			}
			_, _ = io.WriteString(w, strings.Repeat("x", 32768))
		})
		log.Fatal(http.ListenAndServe("192.0.2.2:18090", mux))
	}
	if len(os.Args) != 2 || os.Geteuid() != 65534 || os.Getegid() != 65534 {
		log.Fatal("fixture is not unprivileged")
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil || !strings.Contains(string(status), "CapEff:\t0000000000000000") || !strings.Contains(string(status), "NoNewPrivs:\t1") {
		log.Fatal("fixture capabilities are not confined")
	}
	var room struct {
		Room  struct{ ID string }
		Stats struct{ Listen string }
	}
	data, err := os.ReadFile(os.Args[1])
	if err != nil || json.Unmarshal(data, &room) != nil || room.Stats.Listen != "127.0.0.1:17863" {
		log.Fatal("invalid fixture configuration")
	}
	go func() {
		client := &http.Client{Timeout: time.Second}
		url := strings.Replace(room.Room.ID, "https://", "http://", 1)
		for {
			if resp, err := client.Get(url); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	mux := http.NewServeMux()
	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"link":"connecting","keys":{},"total":{"up":0,"down":0}}`)
	})
	log.Fatal(http.ListenAndServe(room.Stats.Listen, mux))
}
