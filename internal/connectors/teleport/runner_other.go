//go:build !windows

package teleport

import (
	"context"
	"errors"
)

var errNeedsWindows = errors.New("teleport connector needs Windows")

type desktopRunner struct{}

// DesktopRunner runs tsh as the interactive desktop user; Windows only.
func DesktopRunner() Runner { return desktopRunner{} }

func (desktopRunner) Run(context.Context, string, []string) ([]byte, []byte, error) {
	return nil, nil, errNeedsWindows
}

func (desktopRunner) Start(context.Context, string, []string) (Proc, error) {
	return nil, errNeedsWindows
}

func (desktopRunner) Helper(context.Context, []string) (func() (int, error), error) {
	return nil, errNeedsWindows
}
