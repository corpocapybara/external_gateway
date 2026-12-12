package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/secrets"
)

// consentEnv is a client-JSON env of workspace ws whose access secret is ws/<name>.
func consentEnv(ws, name string) *config.Environment {
	return &config.Environment{
		SecretRef: "secret://" + ws + "/" + name,
		OAuth: &config.OAuthRefreshConfig{
			ClientJSONRef:    "secret://" + ws + "/gjson",
			RefreshSecretRef: "secret://" + ws + "/" + name + "-refresh",
			Scopes:           []string{"https://www.googleapis.com/auth/documents"},
		},
	}
}

func decodeConsents(t *testing.T, w *httptest.ResponseRecorder) []consentInfo {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var out struct {
		Consents []consentInfo `json:"consents"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Consents
}

// TestAdminOAuthConsents covers GET /admin/oauth/consents (EG0100 D1, D2).
func TestAdminOAuthConsents(t *testing.T) {
	s, _ := adminServer(t)
	store := &credStore{m: map[string][]byte{}}
	secrets.SetStore(store)
	secrets.GetResolver().FlushCache()
	for _, ws := range []string{"w", "other"} {
		store.Set(ws, "gjson", []byte(clientJSON("http://127.0.0.1:1/token")))
	}
	s.consents = newConsentStore()
	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	now := t0
	s.consents.now = func() time.Time { return now }
	s.consents.listen = func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
	t.Cleanup(s.consents.clear)

	start := func(env *config.Environment, ws, site, envName string) {
		t.Helper()
		ce, ok := s.startConsent(env, ws, site, envName).(*oauthConsentError)
		if !ok || ce.URL == "" {
			t.Fatalf("startConsent %s %s/%s = %+v", ws, site, envName, ce)
		}
	}
	// One that expires: started 5 min before the others, so the listing at t0+6min is 11 min after its start.
	now = t0.Add(-5 * time.Minute)
	start(consentEnv("w", "old"), "w", "old", "prod")
	now = t0
	start(consentEnv("w", "sheets"), "w", "sheets", "prod")
	start(consentEnv("w", "docs"), "w", "docs", "prod")
	start(consentEnv("w", "docs-test"), "w", "docs", "test")
	start(consentEnv("w", "used"), "w", "used", "prod")
	start(consentEnv("other", "docs"), "other", "docs", "prod")
	s.consents.mu.Lock()
	for _, p := range s.consents.pending {
		if p.site == "used" {
			p.used = true
		}
	}
	s.consents.mu.Unlock()
	now = t0.Add(6 * time.Minute)

	got := decodeConsents(t, adminDo(s, http.MethodGet, "/admin/oauth/consents?workspace=w", ""))
	want := [][2]string{{"docs", "prod"}, {"docs", "test"}, {"sheets", "prod"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want sites %v", got, want)
	}
	expires := t0.Add(consentTTL).Format(time.RFC3339)
	for i, c := range got {
		if c.Site != want[i][0] || c.Env != want[i][1] || c.Workspace != "w" || c.ExpiresAt != expires ||
			!strings.HasPrefix(c.ConsentURL, "https://accounts.example/auth?") {
			t.Fatalf("entry %d = %+v, want %v expiring %s", i, c, want[i], expires)
		}
	}
	if g := decodeConsents(t, adminDo(s, http.MethodGet, "/admin/oauth/consents?workspace=other", "")); len(g) != 1 || g[0].Workspace != "other" {
		t.Fatalf("other = %+v", g)
	}
	w := adminDo(s, http.MethodGet, "/admin/oauth/consents?workspace=empty", "")
	if !strings.Contains(w.Body.String(), `"consents":[]`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("empty workspace body %q headers %v", w.Body.String(), w.Header())
	}

	t.Run("refusals", func(t *testing.T) {
		raw := func(method, path, token string) int {
			r := httptest.NewRequest(method, path, nil)
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, r)
			return rec.Code
		}
		cases := []struct {
			method, path, token string
			want                int
		}{
			{http.MethodGet, "/admin/oauth/consents?workspace=w", "", 401},
			{http.MethodGet, "/admin/oauth/consents?workspace=w", "wrong", 401},
			{http.MethodPost, "/admin/oauth/consents", "", 401}, // token before method
			{http.MethodPost, "/admin/oauth/consents?workspace=w", adminTok, 405},
			{http.MethodPost, "/admin/oauth/consents", adminTok, 405}, // method before workspace
			{http.MethodGet, "/admin/oauth/consents", adminTok, 400},
			{http.MethodGet, "/admin/oauth/consents?workspace=a/b", adminTok, 400},
			{http.MethodGet, "/admin/oauth/other", adminTok, 404},
		}
		for _, c := range cases {
			if got := raw(c.method, c.path, c.token); got != c.want {
				t.Errorf("%s %s token %q = %d, want %d", c.method, c.path, c.token, got, c.want)
			}
		}
	})

	t.Run("index", func(t *testing.T) {
		if b := adminDo(s, http.MethodGet, "/admin/", "").Body.String(); !strings.Contains(b, "GET /admin/oauth/consents?workspace=") {
			t.Fatalf("admin index %s", b)
		}
	})
}
