package green

import "testing"

func TestOne(t *testing.T) {}

func TestTable(t *testing.T) {
	for _, name := range []string{"a", "b", "c"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
		})
	}
}

func TestSlow(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
}
