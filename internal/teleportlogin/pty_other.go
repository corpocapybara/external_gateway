//go:build !windows

package teleportlogin

import (
	"context"
	"errors"
)

var errNeedsWindows = errors.New("teleport-login needs Windows")

func ptyRun(context.Context, string, []string, func(string) string) (int, string, error) {
	return -1, "", errNeedsWindows
}

func openWindow(string) (<-chan struct{}, func(), error) { return nil, nil, errNeedsWindows }
