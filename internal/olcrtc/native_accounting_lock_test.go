//go:build linux

package olcrtc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestNativeAccountingSerializesSeparateHandles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private")
	first, err := openNativeAccountingStore(root, testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	const count = 12
	start := make(chan struct{})
	failures := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		store := first
		if i%2 == 1 {
			store = second
		}
		wg.Add(1)
		go func(i int, store *nativeAccountingStore) {
			defer wg.Done()
			<-start
			_, err := store.account([]nativeUsageSample{{
				ClientID: "alice", Generation: fmt.Sprintf("run-%d", i), Bytes: 10,
			}})
			failures <- err
		}(i, store)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	doc, err := first.read()
	if err != nil {
		t.Fatal(err)
	}
	if doc.config.Clients[0].Quota.UsedBytes != 123+count*10 {
		t.Fatal("parallel accounting lost a committed counter")
	}
}

func TestNativeAccountingLockHonorsContextAndRejectsSymlink(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private")
	store, err := openNativeAccountingStore(root, testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := store.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	other, err := store.lock(ctx)
	unlock()
	if other != nil {
		other()
		t.Fatal("second handle acquired an already held lock")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected lock error: %v", err)
	}
	lockPath := filepath.Join(root, ".accounting.lock")
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store.path, lockPath); err != nil {
		t.Fatal(err)
	}
	if _, err := store.lock(context.Background()); err == nil {
		t.Fatal("symbolic link accepted as accounting lock")
	}
}

func TestNativeAccountingRejectsLegacyDirectoryAndDescendants(t *testing.T) {
	legacy := filepath.Dir(configPath)
	for _, path := range []string{legacy, filepath.Join(legacy, "native"), filepath.Join(legacy, "..", filepath.Base(legacy), "sub")} {
		if !nativeAccountingInsideLegacy(path) {
			t.Fatalf("legacy directory was accepted: %s", path)
		}
	}
	if nativeAccountingInsideLegacy(legacy + "-other") {
		t.Fatal("unrelated directory was rejected")
	}
}

func TestNativeRuntimeLeaseIsExclusiveAndIndependentOfAccounting(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private")
	first, err := openNativeAccountingStore(root, testNativeRoomDocument(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := openNativeAccountingStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	release, err := acquireNativeRuntimeLease(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if other, err := acquireNativeRuntimeLease(ctx, second); other != nil || !errors.Is(err, context.DeadlineExceeded) {
		if other != nil {
			other()
		}
		t.Fatalf("concurrent runtime lease was not rejected: %v", err)
	}
	if _, err := second.account([]nativeUsageSample{{ClientID: "alice", Generation: "run-1", Bytes: 20}}); err != nil {
		t.Fatalf("runtime lease blocked accounting: %v", err)
	}
	path := filepath.Join(root, ".runtime.lock")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	release()
	next, err := acquireNativeRuntimeLease(context.Background(), second)
	if err != nil {
		t.Fatal(err)
	}
	next()
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("runtime lease replaced its stable inode")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(first.path, path); err != nil {
		t.Fatal(err)
	}
	if other, err := acquireNativeRuntimeLease(context.Background(), first); err == nil {
		other()
		t.Fatal("symbolic link accepted as runtime lock")
	}
}
