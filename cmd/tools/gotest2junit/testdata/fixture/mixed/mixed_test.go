package mixed

import "testing"

func TestPass(t *testing.T) { t.Log("fine") }

func TestFail(t *testing.T) { t.Error("boom <&> \x01") }

func TestSkip(t *testing.T) { t.Skip("not today") }

func TestParallelMix(t *testing.T) {
	t.Run("ok", func(t *testing.T) { t.Parallel(); t.Log("ok out") })
	t.Run("bad", func(t *testing.T) { t.Parallel(); t.Error("bad out") })
}

func TestParentFailsAfter(t *testing.T) {
	t.Run("child", func(t *testing.T) {})
	t.Error("parent body failed")
}

func TestSkippedParent(t *testing.T) {
	t.Run("child", func(t *testing.T) {})
	t.Skip("skip after child")
}
