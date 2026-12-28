package olcrtc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestNativeStartupPreflightDoesNotActivateOrModifyState(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	root := t.TempDir()
	engine := filepath.Join(root, "olcrtc")
	record := filepath.Join(root, "engine-revision")
	// The fixture is never executed by the preflight.
	binary := []byte("#!/bin/sh\nexit 99\n")
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	validRecord := []byte(fmt.Sprintf("%s|%x\n", serverRevision, sha256.Sum256(binary)))
	if err := os.WriteFile(record, validRecord, 0o600); err != nil {
		t.Fatal(err)
	}
	doc := testNativeRoomDocument(t)
	limited, err := openNativeAccountingStore(filepath.Join(root, "limited"), doc)
	if err != nil {
		t.Fatal(err)
	}
	unlimited, err := doc.updateNativeClient("alice", doc.config.Clients[0].Locations[0], &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := openNativeAccountingStore(filepath.Join(root, "private"), unlimited)
	if err != nil {
		t.Fatal(err)
	}
	runtimeRoot := filepath.Join(root, "runtime")
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, false); err == nil {
		t.Fatal("unknown legacy service state accepted")
	}
	if err := inspectNativeStartup(ctx, limited, runtimeRoot, engine, record, true); err == nil {
		t.Fatal("unsupported quota accepted")
	}
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(engine, []byte("changed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, true); err == nil {
		t.Fatal("changed engine accepted")
	}
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := inspectNativeStartup(ctx, store, runtimeRoot, engine, record, true); err == nil {
		t.Fatal("missing record accepted")
	}
	after, err := store.read()
	if err != nil || !bytes.Equal(after.source, unlimited.source) {
		t.Fatal("preflight modified configuration")
	}
	if _, err := os.Stat(runtimeRoot); !os.IsNotExist(err) {
		t.Fatal("preflight created runtime files")
	}
}

func TestNativeArtifactVerificationRejectsUnsafeRecords(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux artifact verification")
	}
	root := t.TempDir()
	engine := filepath.Join(root, "engine")
	record := filepath.Join(root, "record")
	binary := []byte("fixture")
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	valid := []byte(fmt.Sprintf("%s|%x\n", serverRevision, sha256.Sum256(binary)))
	for _, data := range [][]byte{nil, bytes.Repeat([]byte("x"), maxNativeEngineRecordBytes+1), valid} {
		if err := os.WriteFile(record, data, 0o600); err != nil {
			t.Fatal(err)
		}
		err := verifyNativeEngineArtifact(context.Background(), engine, record)
		if bytes.Equal(data, valid) != (err == nil) {
			t.Fatal("unexpected artifact verification result")
		}
	}
	info, err := os.Lstat(record)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := os.Open(record)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if !nativeArtifactUnchanged(record, info, opened) {
		t.Fatal("unchanged record rejected")
	}
	replacement := filepath.Join(root, "replacement")
	if err := os.WriteFile(replacement, valid, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, record); err != nil {
		t.Fatal(err)
	}
	if nativeArtifactUnchanged(record, info, opened) {
		t.Fatal("replaced record accepted")
	}
}

func TestNativeStartupRejectsIncompatibleAccountingAndFullLedger(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux directory durability")
	}
	ctx := context.Background()
	root := t.TempDir()
	engine := filepath.Join(root, "engine")
	record := filepath.Join(root, "record")
	runtimeRoot := filepath.Join(root, "runtime")
	binary := []byte("fixture")
	if err := os.WriteFile(engine, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte(fmt.Sprintf("%s|%x\n", serverRevision, sha256.Sum256(binary))), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := testNativeRoomDocument(t)
	doc, err := doc.updateNativeClient("alice", doc.config.Clients[0].Locations[0], &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	interfaceDoc, err := doc.accountNativeUsageFrom(nativeUsageInterface, []nativeUsageSample{
		{ClientID: "alice", Generation: "wire-1", Bytes: 75},
	})
	if err != nil {
		t.Fatal(err)
	}
	samples := make([]nativeUsageSample, maxNativeUsageCheckpoints)
	for i := range samples {
		samples[i] = nativeUsageSample{ClientID: "alice", Generation: "run-" + strconv.Itoa(i)}
	}
	full, err := doc.accountNativeUsage(samples)
	if err != nil {
		t.Fatal(err)
	}
	oneFree, err := doc.accountNativeUsage(samples[:len(samples)-1])
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		doc  *roomDocument
		want string
	}{
		{name: "interface", doc: interfaceDoc, want: "accounting source"},
		{name: "full", doc: full, want: "checkpoint capacity"},
		{name: "one-free", doc: oneFree},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := openNativeAccountingStore(filepath.Join(root, tc.name), tc.doc)
			if err != nil {
				t.Fatal(err)
			}
			err = inspectNativeStartup(ctx, store, runtimeRoot, engine, record, true)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("unexpected accounting preflight result: %v", err)
			}
			current, err := store.read()
			if err != nil || !bytes.Equal(current.source, tc.doc.source) {
				t.Fatal("accounting preflight modified saved data")
			}
			if _, err := os.Stat(runtimeRoot); !os.IsNotExist(err) {
				t.Fatal("accounting preflight created runtime files")
			}
		})
	}
}
