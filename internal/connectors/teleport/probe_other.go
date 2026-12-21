//go:build !windows

package teleport

import "context"

func probeApp(context.Context, int, int) error { return errNeedsWindows }
