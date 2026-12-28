package olcrtc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxNativeEngineArtifactBytes = 256 << 20
	maxNativeEngineRecordBytes   = 256
)

// Check the opened file and its current path after reading. This detects
// replacements and ordinary concurrent edits during inspection; it is not
// a guarantee against changes after the preflight has returned.
func nativeArtifactUnchanged(path string, initial os.FileInfo, file *os.File) bool {
	opened, err := file.Stat()
	if err != nil {
		return false
	}
	current, err := os.Lstat(path)
	return err == nil && os.SameFile(initial, opened) && os.SameFile(initial, current) &&
		initial.Mode() == opened.Mode() && initial.Mode() == current.Mode() &&
		initial.Size() == opened.Size() && initial.Size() == current.Size() &&
		initial.ModTime().Equal(opened.ModTime()) && initial.ModTime().Equal(current.ModTime())
}

// verifyNativeEngineArtifact checks the installer record against the reviewed
// engine revision and the actual executable without launching it. An old
// installation without a checksum must be verified by the installer first.
func verifyNativeEngineArtifact(ctx context.Context, engine, record string) error {
	if !filepath.IsAbs(engine) || !filepath.IsAbs(record) {
		return errors.New("native OlcRTC artifact paths must be absolute")
	}
	info, err := os.Lstat(record)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() <= 0 || info.Size() > maxNativeEngineRecordBytes {
		return errors.New("native OlcRTC engine record is unavailable or invalid")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	recordFile, err := os.Open(record)
	if err != nil {
		return errors.New("native OlcRTC engine record is unavailable")
	}
	defer recordFile.Close()
	if !nativeArtifactUnchanged(record, info, recordFile) {
		return errors.New("native OlcRTC engine record changed during verification")
	}
	data, err := io.ReadAll(io.LimitReader(recordFile, maxNativeEngineRecordBytes+1))
	if err != nil || int64(len(data)) != info.Size() || !nativeArtifactUnchanged(record, info, recordFile) {
		return errors.New("native OlcRTC engine record could not be verified")
	}
	revision, digest, ok := strings.Cut(strings.TrimSpace(string(data)), "|")
	if !ok || revision != serverRevision || len(digest) != sha256.Size*2 {
		return errors.New("native OlcRTC engine revision is not supported")
	}
	expected, err := hex.DecodeString(digest)
	if err != nil {
		return errors.New("native OlcRTC engine checksum is invalid")
	}
	info, err = os.Lstat(engine)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 ||
		info.Mode().Perm()&0o022 != 0 || info.Size() <= 0 || info.Size() > maxNativeEngineArtifactBytes {
		return errors.New("native OlcRTC engine executable is unavailable or invalid")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.Open(engine)
	if err != nil {
		return errors.New("native OlcRTC engine executable is unavailable")
	}
	defer file.Close()
	if !nativeArtifactUnchanged(engine, info, file) {
		return errors.New("native OlcRTC engine executable changed during verification")
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, maxNativeEngineArtifactBytes+1))
	if err != nil || n != info.Size() || !nativeArtifactUnchanged(engine, info, file) {
		return errors.New("native OlcRTC engine executable could not be verified")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != hex.EncodeToString(expected) {
		return errors.New("native OlcRTC engine checksum does not match")
	}
	return nil
}

// inspectNativeStartup checks prerequisites without starting a process,
// switching a service or editing configuration. legacyStopped must come
// from an explicit successful service-state check, not a failed query.
// Even a successful inspection does not establish exclusive runtime
// ownership: the eventual lifecycle owner must revalidate under its lease.
func inspectNativeStartup(ctx context.Context, store *nativeAccountingStore, root, engine, record string, legacyStopped bool) error {
	if !legacyStopped {
		return errors.New("legacy OlcRTC Manager is active or its state is unknown")
	}
	if store == nil {
		return errors.New("native OlcRTC accounting is unavailable")
	}
	if err := verifyNativeEngineArtifact(ctx, engine, record); err != nil {
		return err
	}
	unlock, err := store.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	doc, err := store.read()
	if err != nil {
		return err
	}
	now := time.Now()
	report, err := inspectNativeMigration(doc, now)
	if err != nil || !report.ready() {
		return errors.New("native OlcRTC startup configuration is incompatible")
	}
	quotas, err := summarizeNativeQuotas(doc, now)
	if err != nil {
		return err
	}
	// The current lifecycle consumes engine payload checkpoints only.
	// An interface ledger requires a separate verified accounting path.
	if quotas.Source != "" && quotas.Source != nativeUsageEngine {
		return errors.New("native OlcRTC startup accounting source is incompatible")
	}
	plans, err := planNativeRooms(doc, root)
	if err != nil {
		return err
	}
	if _, err := nativeDesiredRooms(plans); err != nil {
		return err
	}
	// Each newly started room requires a fresh measurement generation.
	// Do not count unarchived history as free capacity or mutate the
	// ledger during this read-only check.
	if len(plans) > quotas.Capacity.Remaining {
		return errors.New("native OlcRTC startup has insufficient accounting checkpoint capacity")
	}
	return ctx.Err()
}
