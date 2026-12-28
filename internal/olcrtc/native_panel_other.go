//go:build !linux

package olcrtc

import (
	"context"
	"errors"
	"time"
)

const nativeShutdownTimeout = 45 * time.Second

func nativePanelRunning() bool              { return false }
func stopPanelNative(context.Context) error { return nil }
func nativePanelOperation(context.Context, string) error {
	return errors.New("native OlcRTC requires Linux")
}

func nativePanelLive(context.Context) (LiveStatus, error) {
	return LiveStatus{}, errors.New("native OlcRTC requires Linux")
}

func nativePanelEdit(context.Context, string, func(*roomDocument) (*roomDocument, error)) error {
	return errors.New("native OlcRTC requires Linux")
}
func recordNativePanelEngine() (*ComponentRevisions, string) { return nil, "" }

func nativeMigrationCanActivate(*roomDocument) bool { return false }

func AcknowledgeNativeAccounting(context.Context) (string, error) {
	return "", errors.New("native OlcRTC requires Linux")
}
