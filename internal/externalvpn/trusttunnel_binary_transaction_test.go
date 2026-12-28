package externalvpn

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/coremodel"
	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/dbtest"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestTrustTunnelBinaryBackupRefusesInterruptedTransaction(t *testing.T) {
	target := filepath.Join(t.TempDir(), "trusttunnel_endpoint")
	if err := os.WriteFile(target, []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	path, exists, err := backupTrustTunnelBinary(target)
	if err != nil || !exists {
		t.Fatal(path, exists, err)
	}
	if _, _, err := backupTrustTunnelBinary(target); err == nil {
		t.Fatal("overwrote interrupted transaction backup")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "old" {
		t.Fatal("backup changed", err)
	}
}

func TestTrustTunnelOfficialBinaryTransaction(t *testing.T) {
	endpoint := os.Getenv("TRUSTTUNNEL_TEST_BINARY")
	if endpoint == "" {
		t.Skip("set official endpoint fixture")
	}
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XUI_BIN_FOLDER", dir)
			t.Setenv("XUI_DB_FOLDER", dir)
			t.Setenv("XUI_TRUSTTUNNEL_REDIRECT_EXPERIMENTAL", "")
			dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
			target := filepath.Join(dir, "trusttunnel_endpoint")
			copyBinary := func(path string) {
				t.Helper()
				in, err := os.Open(endpoint)
				if err != nil {
					t.Fatal(err)
				}
				defer in.Close()
				out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.Copy(out, in)
				closeErr := out.Close()
				if err != nil || closeErr != nil {
					t.Fatal(err, closeErr)
				}
			}
			copyBinary(target)
			staged := filepath.Join(dir, "candidate")
			if fail {
				if err := os.WriteFile(staged, []byte("#!/bin/sh\nexit 3\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				copyBinary(staged)
			}
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := l.Addr().(*net.TCPAddr).Port
			l.Close()
			settings, _ := json.Marshal(Settings{Hostname: "example.test", Clients: []Client{{Email: "alice", Password: "secret", Enable: true}}})
			row := model.Inbound{Id: 42, Tag: "trusttunnel-transaction", Protocol: model.TrustTunnel, Enable: true, Listen: "127.0.0.1", Port: port, Settings: string(settings)}
			if err := database.GetDB().Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			if err := database.GetDB().Create(&coremodel.ClientTraffic{InboundId: row.Id, Email: "alice", Enable: true}).Error; err != nil {
				t.Fatal(err)
			}
			inst, err := FromInbound(&row)
			if err != nil {
				t.Fatal(err)
			}
			m := &Manager{procs: map[int]*running{}, lastErrors: map[int]string{}}
			t.Cleanup(m.StopAll)
			if err := m.restartTrustTunnelPrevious(trustTunnelPrevious{inst: inst}, false); err != nil {
				t.Fatal(err)
			}
			old := m.procs[inst.ID]
			before, _ := os.Stat(target)
			err = m.replaceTrustTunnelBinary(context.Background(), staged, target)
			if fail != (err != nil) {
				t.Fatalf("expected failure=%t: %v", fail, err)
			}
			after, statErr := os.Stat(target)
			if statErr != nil || os.SameFile(before, after) != fail {
				t.Fatal("wrong executable after transaction", statErr)
			}
			proc := m.procs[inst.ID]
			if proc == nil || proc == old {
				t.Fatal("new or restored runtime missing")
			}
			select {
			case <-proc.done:
				t.Fatal("runtime exited")
			default:
			}
			if _, err := os.Lstat(target + ".previous"); !os.IsNotExist(err) {
				t.Fatal("backup not cleaned", err)
			}
			var saved model.Inbound
			if err := database.GetDB().First(&saved, row.Id).Error; err != nil || saved.Settings != row.Settings || saved.Port != row.Port {
				t.Fatal("persistent settings changed", err)
			}
		})
	}
}
