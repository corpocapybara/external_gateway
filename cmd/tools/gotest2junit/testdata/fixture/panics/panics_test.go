package panics

import "testing"

func TestFailsFirst(t *testing.T) { t.Error("plain failure") }

func TestPanics(t *testing.T) { panic("kaboom") }
