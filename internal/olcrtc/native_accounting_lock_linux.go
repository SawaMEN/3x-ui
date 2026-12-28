//go:build linux

package olcrtc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Lock a separate, permanent inode: the accounting JSON inode is replaced
// atomically on every commit and therefore cannot be the lock target.
func lockNativeAccounting(ctx context.Context, root string) (func(), error) {
	return lockNativeFile(ctx, root, ".accounting.lock")
}

// acquireNativeRuntimeLease serializes cooperative runtime owners using the
// same canonical store. Hold it before startup until every owned process has
// stopped. It is independent of accounting transactions and must not be
// unlinked on release. It does not exclude the legacy Manager or discover
// orphaned processes after a crash.
func acquireNativeRuntimeLease(ctx context.Context, store *nativeAccountingStore) (func(), error) {
	if store == nil || !filepath.IsAbs(store.path) || filepath.Base(store.path) != "native-accounting.json" {
		return nil, errors.New("native OlcRTC runtime requires a canonical accounting store")
	}
	root := filepath.Dir(store.path)
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root || nativeAccountingInsideLegacy(root) {
		return nil, errors.New("native OlcRTC runtime requires a separate private directory")
	}
	return lockNativeFile(ctx, root, ".runtime.lock")
}

func lockNativeFile(ctx context.Context, root, name string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("native OlcRTC lock directory must be private")
	}
	file, err := os.OpenFile(filepath.Join(root, name),
		os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, errors.New("cannot open native OlcRTC lock")
	}
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		_ = file.Close()
		return nil, errors.New("native OlcRTC lock must be private and regular")
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = file.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = file.Close()
			return nil, errors.New("cannot acquire native OlcRTC lock")
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
