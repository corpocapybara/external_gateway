package server

import (
	"strings"

	"github.com/external_gateway/internal/admintoken"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// TestAdminMachineToken: the machine token file opens /admin/* even with admin_token_sha256 unset; other tokens
// stay 401, and with no file and no sha everything is still refused (fail closed).
var machineTok = strings.Repeat("ab", 32)

func TestAdminMachineToken(t *testing.T) {
	s, _ := adminServer(t)
	s.cfg().AdminTokenSHA = ""
	tf := filepath.Join(t.TempDir(), "admin-token")
	defer admintoken.UseForTest(tf)()
	c := adminCalls[0]

	if code := adminCall(s, c.method, c.path, c.body, "Bearer "+machineTok, true); code != http.StatusUnauthorized {
		t.Fatalf("no file, no sha: %d, want 401", code)
	}
	if err := os.WriteFile(tf, []byte(machineTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := adminCall(s, c.method, c.path, c.body, "Bearer "+machineTok, true); code == http.StatusUnauthorized {
		t.Fatal("machine token refused")
	}
	for _, bad := range []string{"Bearer other", "Bearer ", "Basic " + machineTok} {
		if code := adminCall(s, c.method, c.path, c.body, bad, true); code != http.StatusUnauthorized {
			t.Errorf("%q: %d, want 401", bad, code)
		}
	}
	// Configured sha still works alongside the file.
	s.cfg().AdminTokenSHA = sha(adminTok)
	if code := adminCall(s, c.method, c.path, c.body, "Bearer "+adminTok, true); code == http.StatusUnauthorized {
		t.Fatal("configured admin token refused")
	}
}
