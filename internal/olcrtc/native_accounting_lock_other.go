//go:build !linux

package olcrtc

import (
	"context"
	"errors"
)

func lockNativeAccounting(context.Context, string) (func(), error) {
	return nil, errors.New("native accounting requires Linux file locking")
}
