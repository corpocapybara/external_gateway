package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
	"github.com/external_gateway/internal/secrets"
	"github.com/rs/zerolog"
)

// EG0077: uonet ops through dispatch and the real handler, against one
// httptest TLS server that stands in for every *.edu.test host.

const (
	uoAgentTok = "agent-EG77"
	uoPassword = "pw-EG77-secret"
)

// uonetFake answers the login without any login form (every LoginEndpoint is
// already signed in) and counts logins by the portal's Start.mvc.
type uonetFake struct {
	srv    *httptest.Server
	starts atomic.Int32
	fail   atomic.Bool // Oceny answers success:false
}

func newUonetFake(t *testing.T) *uonetFake {
	t.Helper()
	u := &uonetFake{}
	u.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		switch {
		case host == "uonetplus.edu.test" && strings.HasSuffix(r.URL.Path, "/Start.mvc"):
			u.starts.Add(1)
			fmt.Fprint(w, `<a href="https://uonetplus-uczen.edu.test/gdansk/inst1/LoginEndpoint.aspx">s</a>`)
		case strings.HasSuffix(r.URL.Path, "/LoginEndpoint.aspx"):
			fmt.Fprint(w, "<html>ok</html>")
		case host == "uonetplus-uczen.edu.test" && strings.HasSuffix(r.URL.Path, "/UczenDziennik.mvc/Get"):
			fmt.Fprint(w, `{"data":[{"IdUczen":1001,"UczenImie":"Ala","UczenNazwisko":"Testowa","Id":7,"IdDziennik":501,"IdPrzedszkoleDziennik":0,"IdWychowankowieDziennik":0,"DziennikRokSzkolny":2026,"Okresy":[{"Id":11,"NumerOkresu":1,"DataOd":"2026-09-01T00:00:00","DataDo":"2027-01-31T00:00:00","Extra":"x"}]}],"success":true}`)
		case host == "uonetplus-uczen.edu.test" && strings.HasSuffix(r.URL.Path, "/Oceny.mvc/Get"):
			if u.fail.Load() {
				fmt.Fprint(w, `{"data":null,"success":false,"feedback":{"Message":"Brak dostepu"}}`)
				return
			}
			fmt.Fprint(w, `{"data":{"Oceny":[]},"success":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func newUonetServer(t *testing.T, u *uonetFake) *Server {
	t.Helper()
	ms := &memSecretStore{m: map[string][]byte{"ws1/uonet": []byte(uoPassword)}}
	secrets.SetStore(ms)
	secrets.GetResolver().FlushCache()
	t.Cleanup(func() {
		secrets.SetStore(&secrets.WinCredStore{})
		secrets.GetResolver().FlushCache()
	})
	cfgYAML := "admin_token_sha256: " + sha(adminTok) + `
workspaces:
  ws1:
    sites:
      uonet:
        environments:
          prod: {base_url: "https://uonetplus.edu.test/gdansk", user: parent1, secret_ref: "secret://ws1/uonet"}
roles:
  r1:
    operations: [uonet.students, uonet.grades]
agents:
  - id: bot
    token_sha256: ` + sha(uoAgentTok) + `
    grants:
      - {workspace: ws1, role: r1}
`
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	opsPath := filepath.Join("..", "..", "config.example", "operations.yaml")
	reg, err := policy.NewRegistry(opsPath)
	if err != nil {
		t.Fatalf("ops: %v", err)
	}
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(audit.GetLogger().Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	s := New(cfg, reg, opsPath, zerolog.Nop())
	addr := u.srv.Listener.Addr().String()
	s.uonetOpts.Transport = &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	return s
}

func uoCall(t *testing.T, s *Server, op string, params map[string]interface{}) (int, map[string]interface{}, string) {
	t.Helper()
	body, _ := json.Marshal(params)
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/ws1/op/"+op, strings.NewReader(string(body)))
	r.Header.Set("Authorization", "Bearer "+uoAgentTok)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var out map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

// A uonet op runs through dispatchConnector (shape: true) and the result is
// the wrapped {"data": ...} object, shaped by the op's allow_fields.
func TestUonetDispatch(t *testing.T) {
	u := newUonetFake(t)
	s := newUonetServer(t, u)
	st := s.state.Load()
	op, ok := st.reg.Get("uonet.students")
	if !ok {
		t.Fatal("uonet.students not in the example ops")
	}
	ws := st.cfg.Workspaces["ws1"]
	status, body, err := s.dispatchConnector(&ws, op, map[string]interface{}{"env": "prod"}, "ws1")
	if err != nil || status != 200 {
		t.Fatalf("dispatch: %d %v", status, err)
	}
	want := `{"data":[{"DziennikRokSzkolny":2026,"IdDziennik":501,"IdPrzedszkoleDziennik":0,"IdUczen":1001,"IdWychowankowieDziennik":0,"Okresy":[{"DataDo":"2027-01-31T00:00:00","DataOd":"2026-09-01T00:00:00","Id":11,"NumerOkresu":1}],"UczenImie":"Ala","UczenNazwisko":"Testowa"}]}`
	if string(body) != want {
		t.Fatalf("body\n got %s\nwant %s", body, want)
	}
	if u.starts.Load() != 1 {
		t.Fatalf("logins %d, want 1", u.starts.Load())
	}

	// The same op through the handler: no "status":"error", the password is nowhere.
	code, out, raw := uoCall(t, s, "uonet.students", map[string]interface{}{"env": "prod"})
	if code != 200 || out["status"] == "error" || out["data"] == nil {
		t.Fatalf("handler: %d %s", code, raw)
	}
	if strings.Contains(raw, uoPassword) {
		t.Fatal("password in the response")
	}
	// A data op: the wrapped upstream data.
	if _, out, raw := uoCall(t, s, "uonet.grades", map[string]interface{}{"env": "prod"}); out["data"] == nil || out["status"] == "error" {
		t.Fatalf("grades: %s", raw)
	}
	if u.starts.Load() != 1 {
		t.Fatalf("logins %d after three calls, want 1 (cached session)", u.starts.Load())
	}
}

func TestUonetSessionsCleared(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"reload", http.MethodPost, "/admin/reload", ""},
		{"secret set", http.MethodPost, "/admin/secrets", `{"workspace":"ws1","name":"uonet","value":"pw-EG77-rotated"}`},
		{"secret delete", http.MethodDelete, "/admin/secrets?workspace=ws1&name=unrelated", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUonetFake(t)
			s := newUonetServer(t, u)
			call := func() {
				t.Helper()
				if _, out, raw := uoCall(t, s, "uonet.students", map[string]interface{}{"env": "prod"}); out["data"] == nil {
					t.Fatalf("call: %s", raw)
				}
			}
			call()
			call()
			if got := u.starts.Load(); got != 1 {
				t.Fatalf("logins %d before the admin call, want 1", got)
			}
			if w := adminDo(s, tc.method, tc.path, tc.body); w.Code != 200 {
				t.Fatalf("admin %s: %d %s", tc.path, w.Code, w.Body.String())
			}
			call()
			if got := u.starts.Load(); got != 2 {
				t.Fatalf("logins %d after the admin call, want 2", got)
			}
		})
	}
}

// An upstream success:false reaches the agent as status:error with the reason.
func TestUonetUpstreamError(t *testing.T) {
	u := newUonetFake(t)
	u.fail.Store(true)
	s := newUonetServer(t, u)
	_, out, raw := uoCall(t, s, "uonet.grades", map[string]interface{}{"env": "prod"})
	if out["status"] != "error" || !strings.Contains(raw, "uonet grades: Brak dostepu") || out["data"] != nil {
		t.Fatalf("want status:error with the feedback message: %s", raw)
	}
}
