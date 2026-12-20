package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/secrets"
	"github.com/rs/zerolog"
	"gopkg.in/yaml.v3"
)

// EG0097: Google OAuth from a client-secret JSON: refresh with the JSON's
// client, a missing access token refreshed before the call, and the owner
// consent flow (loopback listener, PKCE code exchange).

const testClientSecret = "cs-SECRET-123"

// gTokenEP is a fake token endpoint recording every form it receives; answer
// writes the response (default: 200 access "new", refresh "r9").
type gTokenEP struct {
	srv    *httptest.Server
	calls  atomic.Int32
	mu     sync.Mutex
	forms  []url.Values
	answer func(w http.ResponseWriter, form url.Values)
}

func newGTokenEP(t *testing.T) *gTokenEP {
	te := &gTokenEP{}
	te.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		te.calls.Add(1)
		r.ParseForm()
		te.mu.Lock()
		te.forms = append(te.forms, r.PostForm)
		answer := te.answer
		te.mu.Unlock()
		if answer != nil {
			answer(w, r.PostForm)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"new","refresh_token":"r9","expires_in":3599}`))
	}))
	t.Cleanup(te.srv.Close)
	return te
}

func (te *gTokenEP) lastForm(t *testing.T) url.Values {
	t.Helper()
	te.mu.Lock()
	defer te.mu.Unlock()
	if len(te.forms) == 0 {
		t.Fatal("token endpoint got no call")
	}
	return te.forms[len(te.forms)-1]
}

func clientJSON(tokenURL string) string {
	return `{"installed":{"client_id":"gcid","project_id":"p","auth_uri":"https://accounts.example/auth",` +
		`"token_uri":"` + tokenURL + `","client_secret":"` + testClientSecret + `","redirect_uris":["http://localhost"]}}`
}

// jsonHarness is a credHarness whose api/prod env uses client_json_ref
// (secret w/gjson, pointing at te) with scopes; access w/api = "old", refresh
// w/api-refresh = "r1". extraOAuth adds lines to the oauth block.
func jsonHarness(t *testing.T, u *apiUpstream, te *gTokenEP, extraOAuth string) *credHarness {
	env := "            base_url: " + u.srv.URL + "\n" +
		"            auth:\n              type: bearer\n" +
		"            secret_ref: secret://w/api\n" +
		"            oauth:\n              client_json_ref: secret://w/gjson\n" +
		"              refresh_secret_ref: secret://w/api-refresh\n" +
		"              scopes:\n                - https://www.googleapis.com/auth/documents\n" +
		"                - https://www.googleapis.com/auth/spreadsheets\n" + extraOAuth
	h := newCredHarness(t, map[string]string{"w": "      api:\n        environments:\n          prod:\n" + env},
		[]string{"api.get"}, apiOps)
	h.store.Set("w", "gjson", []byte(clientJSON(te.srv.URL)))
	h.store.Set("w", "api", []byte("old"))
	h.store.Set("w", "api-refresh", []byte("r1"))
	return h
}

// opCall runs api.get and returns the status, decoded body and request id.
func (h *credHarness) opCall(t *testing.T) (int, map[string]interface{}, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/api.get", strings.NewReader(`{"env":"prod"}`))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	var body map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body, w.Header().Get("X-Request-ID")
}

// consentURL calls the op, expects 403 oauth_consent with a URL and returns it parsed.
func (h *credHarness) consentURL(t *testing.T) *url.URL {
	t.Helper()
	code, body, _ := h.opCall(t)
	if code != 403 || body["rule"] != "oauth_consent" {
		t.Fatalf("op = %d %v, want 403 oauth_consent", code, body)
	}
	raw, _ := body["consent_url"].(string)
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		t.Fatalf("consent_url %q: %v", raw, err)
	}
	return u
}

func callbackURL(cu *url.URL, q url.Values) string {
	return cu.Query().Get("redirect_uri") + "?" + q.Encode()
}

func cbGet(t *testing.T, u string) (int, string) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("GET callback: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func listenerAddr(cu *url.URL) string {
	ru, _ := url.Parse(cu.Query().Get("redirect_uri"))
	return ru.Host
}

func dialRefused(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		return true
	}
	c.Close()
	return false
}

// waitClosed polls briefly: a successful callback closes its listener after the response.
func waitClosed(t *testing.T, addr string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if dialRefused(addr) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("listener %s still open", addr)
}

func (h *credHarness) has(name string) bool {
	_, err := h.store.Resolve("w", name)
	return err == nil
}

func TestOAuthClientJSONParse(t *testing.T) {
	good := clientJSON("https://tok.example/token")
	c, err := parseClientJSON([]byte(good))
	if err != nil || c.ClientID != "gcid" || c.ClientSecret != testClientSecret ||
		c.TokenURL != "https://tok.example/token" || c.AuthURL != "https://accounts.example/auth" {
		t.Fatalf("installed: %+v, %v", c, err)
	}
	for name, tc := range map[string]struct{ raw, want string }{
		"web-only":     {`{"web":{"client_id":"a","client_secret":"b"}}`, "no installed object"},
		"malformed":    {`{"installed":`, "not valid JSON"},
		"no client_id": {`{"installed":{"client_secret":"b"}}`, "client_id"},
		"no secret":    {`{"installed":{"client_id":"a"}}`, "client_secret"},
	} {
		_, err := parseClientJSON([]byte(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), testClientSecret) {
			t.Errorf("%s: error quotes the secret", name)
		}
	}

	// Config values override the JSON.
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "              client_id: cfg-id\n              token_url: https://cfg.example/token\n"+
		"              client_secret_ref: secret://w/cfg-secret\n")
	h.store.Set("w", "cfg-secret", []byte("cfg-sec"))
	env := h.s.cfg().Workspaces["w"].Sites["api"].Environments["prod"]
	c, err = h.s.oauthClientCreds(&env, "w")
	if err != nil || c.ClientID != "cfg-id" || c.TokenURL != "https://cfg.example/token" || c.ClientSecret != "cfg-sec" ||
		c.AuthURL != "https://accounts.example/auth" {
		t.Fatalf("overrides: %+v, %v", c, err)
	}
}

func TestOAuthClientJSONCrossWorkspace(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	env := h.s.cfg().Workspaces["w"].Sites["api"].Environments["prod"]
	env.OAuth = &config.OAuthRefreshConfig{ClientJSONRef: "secret://other/gjson", RefreshSecretRef: "secret://w/api-refresh"}
	h.store.Set("other", "gjson", []byte(clientJSON(te.srv.URL)))
	if _, err := h.s.oauthClientCreds(&env, "w"); err == nil || !strings.Contains(err.Error(), "cross-tenant") {
		t.Fatalf("foreign client_json_ref: err = %v, want a cross-tenant refusal", err)
	}
	if res := h.s.refreshOAuthToken(&env, "w", "old"); res.outcome != refreshFailed || te.calls.Load() != 0 {
		t.Fatalf("refresh with foreign JSON: outcome %v, token calls %d", res.outcome, te.calls.Load())
	}
}

func TestOAuthCrossWorkspaceSecretNotWritten(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	env := h.s.cfg().Workspaces["w"].Sites["api"].Environments["prod"]
	env.SecretRef = "secret://other/api"
	h.store.Set("other", "api", []byte("theirs"))
	if res := h.s.refreshOAuthToken(&env, "w", "old"); res.outcome == refreshRetry {
		t.Fatal("refresh into a foreign secret_ref succeeded")
	}
	if v, _ := h.store.Resolve("other", "api"); string(v) != "theirs" {
		t.Fatalf("foreign access secret = %q, want it untouched", v)
	}
	creds, _ := parseClientJSON([]byte(clientJSON(te.srv.URL)))
	p := &pendingConsent{workspace: "w", secretRef: "secret://other/api", refreshRef: "secret://w/api-refresh", creds: creds,
		verifier: "v", redirectURI: "http://127.0.0.1:1/oauth/callback"}
	if err := h.s.exchangeConsentCode(p, "code"); err == nil {
		t.Fatal("callback exchange into a foreign secret_ref succeeded")
	}
	if v, _ := h.store.Resolve("other", "api"); string(v) != "theirs" || h.stored(t, "api-refresh") != "r1" || te.calls.Load() != 0 {
		t.Fatalf("callback wrote: other/api %q, refresh %q, token calls %d", v, h.stored(t, "api-refresh"), te.calls.Load())
	}

	// A foreign refresh_secret_ref: neither the refresh (rotation write) nor the callback writes it.
	t.Run("foreign refresh_secret_ref", func(t *testing.T) {
		env := h.s.cfg().Workspaces["w"].Sites["api"].Environments["prod"]
		oa := *env.OAuth
		oa.RefreshSecretRef = "secret://other/api-refresh"
		env.OAuth = &oa
		h.store.Set("other", "api-refresh", []byte("their-r"))
		if res := h.s.refreshOAuthToken(&env, "w", "old"); res.outcome == refreshRetry {
			t.Fatal("refresh with a foreign refresh_secret_ref succeeded")
		}
		p := &pendingConsent{workspace: "w", secretRef: "secret://w/api", refreshRef: "secret://other/api-refresh", creds: creds,
			verifier: "v", redirectURI: "http://127.0.0.1:1/oauth/callback"}
		if err := h.s.exchangeConsentCode(p, "code"); err == nil {
			t.Fatal("callback exchange into a foreign refresh_secret_ref succeeded")
		}
		if v, _ := h.store.Resolve("other", "api-refresh"); string(v) != "their-r" || h.stored(t, "api") != "old" || te.calls.Load() != 0 {
			t.Fatalf("wrote: other/api-refresh %q, access %q, token calls %d", v, h.stored(t, "api"), te.calls.Load())
		}
		// And no consent listener is opened for such an env.
		h.s.consents.listen = func() (net.Listener, error) { t.Fatal("listener opened"); return nil, nil }
		cerr, ok := h.s.startConsent(&env, "w", "api", "prod").(*oauthConsentError)
		if !ok || cerr.URL != "" || !strings.Contains(cerr.Detail, "outside workspace") {
			t.Fatalf("startConsent = %+v", cerr)
		}
	})
}

func TestOAuthClientJSONRefresh(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	if err := h.callAPI(); err != nil {
		t.Fatal(err)
	}
	f := te.lastForm(t)
	if f.Get("grant_type") != "refresh_token" || f.Get("refresh_token") != "r1" || f.Get("client_id") != "gcid" ||
		f.Get("client_secret") != testClientSecret {
		t.Fatalf("refresh form = %v", f)
	}
	if h.stored(t, "api") != "new" {
		t.Fatalf("access = %q, want new", h.stored(t, "api"))
	}

	t.Run("malformed JSON", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		te := newGTokenEP(t)
		h := jsonHarness(t, u, te, "")
		h.store.Set("w", "gjson", []byte(`{"installed":`))
		if err := h.callAPI(); err == nil {
			t.Fatal("op succeeded with a malformed client JSON")
		}
		if te.calls.Load() != 0 {
			t.Fatalf("token calls = %d, want 0", te.calls.Load())
		}
		if !h.s.oauthCooldown.cooling(cooldownKey("w", h.envPtr())) {
			t.Fatal("no cooldown after a malformed client JSON")
		}
	})
}

func (h *credHarness) envPtr() *config.Environment {
	env := h.s.cfg().Workspaces["w"].Sites["api"].Environments["prod"]
	return &env
}

func TestOAuthRefreshLogNoSecrets(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	te.answer = func(w http.ResponseWriter, _ url.Values) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid_client","error_description":"LEAKY-BODY ` + testClientSecret + `"}`))
	}
	h := jsonHarness(t, u, te, "")
	var buf bytes.Buffer
	h.s.logger = zerolog.New(&buf)
	h.opCall(t)
	log := buf.String()
	for _, bad := range []string{testClientSecret, "LEAKY-BODY", `"r1"`} {
		if strings.Contains(log, bad) {
			t.Errorf("log contains %q:\n%s", bad, log)
		}
	}
	if !strings.Contains(log, `"status":401`) || !strings.Contains(log, `"error":"invalid_client"`) {
		t.Errorf("log lacks the status or the error code:\n%s", log)
	}
}

func TestOAuthInvalidGrantStartsConsent(t *testing.T) {
	t.Run("invalid_grant", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		te := newGTokenEP(t)
		te.answer = func(w http.ResponseWriter, _ url.Values) {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid_grant"}`))
		}
		h := jsonHarness(t, u, te, "")
		h.consentURL(t)
		if h.s.oauthCooldown.cooling(cooldownKey("w", h.envPtr())) {
			t.Fatal("invalid_grant started the cooldown")
		}
	})
	t.Run("refresh token deleted, stale access", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		te := newGTokenEP(t)
		h := jsonHarness(t, u, te, "")
		h.store.Delete("w", "api-refresh")
		// A cooldown from an earlier failure must not hide the consent.
		h.s.oauthCooldown.start(cooldownKey("w", h.envPtr()), h.s.oauthCooldown.generation(), time.Hour)
		h.consentURL(t)
		if te.calls.Load() != 0 {
			t.Fatalf("token calls = %d, want 0", te.calls.Load())
		}
	})
}

func TestOAuthMissingAccessTokenRefreshesFirst(t *testing.T) {
	for _, mode := range []string{"missing", "empty"} {
		t.Run(mode, func(t *testing.T) {
			u := newAPIUpstream(t, "new")
			te := newTokenEndpoint(t, 0)
			h := apiHarness(t, u, te.srv.URL)
			if mode == "missing" {
				h.store.Delete("w", "api")
			} else {
				h.store.Set("w", "api", []byte(""))
			}
			if err := h.callAPI(); err != nil {
				t.Fatal(err)
			}
			if got := u.calls(); len(got) != 1 || got[0] != "Bearer new" {
				t.Fatalf("upstream saw %q, want only Bearer new", got)
			}
			if te.calls.Load() != 1 || h.stored(t, "api") != "new" {
				t.Fatalf("token calls %d, stored %q", te.calls.Load(), h.stored(t, "api"))
			}
		})
	}
	t.Run("stored became non-empty while waiting", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		te := newTokenEndpoint(t, 0)
		h := apiHarness(t, u, te.srv.URL)
		h.store.Delete("w", "api")
		waiting := make(chan struct{}, 1)
		hook := func() { waiting <- struct{}{} }
		h.s.oauthLockHook.Store(&hook)
		h.s.oauthRefreshMu.Lock()
		done := make(chan error, 1)
		go func() { done <- h.callAPI() }()
		<-waiting // the call is about to wait for the lock, its access token still missing
		if err := secrets.GetResolver().Set("w", "api", []byte("new")); err != nil {
			t.Fatal(err)
		}
		h.s.oauthRefreshMu.Unlock()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if te.calls.Load() != 0 {
			t.Fatalf("token calls = %d, want 0 (another call already refreshed)", te.calls.Load())
		}
		for _, a := range u.calls() {
			if a == "" || a == "Bearer " {
				t.Fatalf("upstream got an empty bearer: %q", u.calls())
			}
		}
	})
}

func TestOAuthConsentStart(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	h.store.Delete("w", "api")
	h.store.Delete("w", "api-refresh")
	var logBuf bytes.Buffer
	h.s.logger = zerolog.New(&logBuf)
	// An earlier test's t.TempDir may already be gone: recreate the shared audit dir.
	if err := os.MkdirAll(audit.GetLogger().Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	code, body, reqID := h.opCall(t)
	if code != 403 || body["rule"] != "oauth_consent" || body["error"] != "denied" {
		t.Fatalf("op = %d %v", code, body)
	}
	raw := body["consent_url"].(string)
	cu, _ := url.Parse(raw)
	q := cu.Query()
	if cu.Scheme+"://"+cu.Host+cu.Path != "https://accounts.example/auth" || q.Get("client_id") != "gcid" ||
		q.Get("response_type") != "code" || q.Get("access_type") != "offline" || q.Get("prompt") != "consent" ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("state")) < 22 || q.Get("code_challenge") == "" ||
		q.Get("scope") != "https://www.googleapis.com/auth/documents https://www.googleapis.com/auth/spreadsheets" {
		t.Fatalf("consent_url fields wrong: %s", raw)
	}
	ru, _ := url.Parse(q.Get("redirect_uri"))
	if ru.Scheme != "http" || ru.Hostname() != "127.0.0.1" || ru.Path != "/oauth/callback" || ru.Port() == "" {
		t.Fatalf("redirect_uri = %s", ru)
	}
	if dialRefused(ru.Host) {
		t.Fatal("no listener on the redirect port")
	}
	recs := auditRecords(t, reqID)
	if len(recs) != 1 || recs[0].Decision != "deny" || recs[0].Rule != "oauth_consent" {
		t.Fatalf("audit = %+v", recs)
	}
	files, _ := filepath.Glob(filepath.Join(audit.GetLogger().Dir(), "audit_*.log"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, s := range []string{q.Get("state"), q.Get("code_challenge"), "accounts.example"} {
			if bytes.Contains(b, []byte(s)) {
				t.Fatalf("audit file %s contains %q", f, s)
			}
		}
	}
	if !strings.Contains(logBuf.String(), "OAuth consent started") {
		t.Fatalf("log lacks the consent start line:\n%s", logBuf.String())
	}
	for _, s := range []string{q.Get("state"), q.Get("code_challenge"), "accounts.example"} {
		if strings.Contains(logBuf.String(), s) {
			t.Fatalf("log contains %q:\n%s", s, logBuf.String())
		}
	}

	// While pending: same URL, no token call, also on the 401 path.
	h.store.Set("w", "api", []byte("stale"))
	code, body, _ = h.opCall(t)
	if code != 403 || body["consent_url"] != raw || te.calls.Load() != 0 {
		t.Fatalf("401 path while pending: %d %v, token calls %d", code, body, te.calls.Load())
	}
	h.store.Delete("w", "api")
	if code, body, _ = h.opCall(t); body["consent_url"] != raw {
		t.Fatalf("second call: %d %v, want the same URL", code, body)
	}

	t.Run("bind failure", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		te := newGTokenEP(t)
		h := jsonHarness(t, u, te, "")
		h.store.Delete("w", "api")
		h.store.Delete("w", "api-refresh")
		h.s.consents.listen = func() (net.Listener, error) { return nil, errors.New("port busy") }
		code, body, _ := h.opCall(t)
		if code != 403 || body["rule"] != "oauth_consent" || !strings.Contains(body["detail"].(string), "port busy") {
			t.Fatalf("op = %d %v", code, body)
		}
		if _, ok := body["consent_url"]; ok {
			t.Fatalf("consent_url present on a bind failure: %v", body)
		}
	})
}

func TestOAuthConsentReusePending(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	h.store.Delete("w", "api")
	h.store.Delete("w", "api-refresh")
	var listens atomic.Int32
	h.s.consents.listen = func() (net.Listener, error) {
		listens.Add(1)
		return net.Listen("tcp", "127.0.0.1:0")
	}
	const n = 8
	urls := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, body, _ := h.opCall(t)
			urls[i], _ = body["consent_url"].(string)
		}(i)
	}
	wg.Wait()
	for _, s := range urls {
		if s == "" || s != urls[0] {
			t.Fatalf("urls differ: %q", urls)
		}
	}
	if listens.Load() != 1 {
		t.Fatalf("listen called %d times, want 1", listens.Load())
	}
}

func TestOAuthConsentExpiry(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	h.store.Delete("w", "api")
	h.store.Delete("w", "api-refresh")
	var at time.Time
	var mu sync.Mutex
	setAt := func(v time.Time) { mu.Lock(); at = v; mu.Unlock() }
	setAt(credNoon)
	h.s.consents.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	logs := &syncBuf{}
	h.s.logger = zerolog.New(logs)
	cu := h.consentURL(t)
	setAt(credNoon.Add(consentTTL))
	code, _ := cbGet(t, callbackURL(cu, url.Values{"state": {cu.Query().Get("state")}, "code": {"c"}}))
	if code != 400 || te.calls.Load() != 0 || h.has("api") {
		t.Fatalf("expired callback: %d, token calls %d", code, te.calls.Load())
	}
	// EG0106: the expired callback is logged once, by the callback, not again by the sweep.
	assertConsentLog(t, logs.String(), "OAuth consent callback rejected", "expired", 1, cu)
	waitClosed(t, listenerAddr(cu))
	cu2 := h.consentURL(t)
	if cu2.String() == cu.String() || dialRefused(listenerAddr(cu2)) {
		t.Fatal("no fresh consent after expiry")
	}
	if n := strings.Count(logs.String(), "dropped without a callback"); n != 0 {
		t.Fatalf("expired-by-callback consent also logged as dropped %d times:\n%s", n, logs.String())
	}
	// A consent nobody calls back is logged as dropped when the sweep expires it.
	setAt(credNoon.Add(3 * consentTTL))
	if err := h.s.consents.pendingErr(cooldownKey("w", h.envPtr())); err != nil {
		t.Fatalf("pending after expiry: %v", err)
	}
	assertConsentLog(t, logs.String(), "OAuth consent dropped without a callback", "expired", 1, cu2)
	waitClosed(t, listenerAddr(cu2))
}

// assertConsentLog checks that log has want lines with msg and reason, each
// naming workspace w, site api, env prod and cu's port, and never cu's state (EG0106).
func assertConsentLog(t *testing.T, log, msg, reason string, want int, cu *url.URL) {
	t.Helper()
	ru, _ := url.Parse(cu.Query().Get("redirect_uri"))
	n := 0
	for _, line := range strings.Split(log, "\n") {
		var m map[string]interface{}
		if json.Unmarshal([]byte(line), &m) != nil || m["message"] != msg || m["reason"] != reason {
			continue
		}
		n++
		if lvl := map[bool]string{true: "warn", false: "info"}[strings.Contains(msg, "rejected")]; m["level"] != lvl {
			t.Errorf("log line level %v, want %s: %s", m["level"], lvl, line)
		}
		if m["workspace"] != "w" || m["site"] != "api" || m["env"] != "prod" || fmt.Sprint(m["port"]) != ru.Port() {
			t.Errorf("log line lacks the consent fields: %s", line)
		}
	}
	if n != want {
		t.Errorf("%d %q lines with reason %q, want %d:\n%s", n, msg, reason, want, log)
	}
	if st := cu.Query().Get("state"); st != "" && strings.Contains(log, st) {
		t.Errorf("log holds the state value:\n%s", log)
	}
}

func TestOAuthConsentReloadDrops(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	h.store.Delete("w", "api")
	h.store.Delete("w", "api-refresh")
	logs := &syncBuf{}
	h.s.logger = zerolog.New(logs)
	cu := h.consentURL(t)
	h.s.consents.mu.Lock()
	p := h.s.consents.pending[cooldownKey("w", h.envPtr())]
	h.s.consents.mu.Unlock()
	if w := adminDo(h.s, http.MethodPost, "/admin/reload", ""); w.Code != 200 {
		t.Fatalf("reload: %d %s", w.Code, w.Body.String())
	}
	if !dialRefused(listenerAddr(cu)) {
		t.Fatal("listener survived the reload")
	}
	assertConsentLog(t, logs.String(), "OAuth consent dropped without a callback", "reload", 1, cu)
	// EG0106: a callback reaching a dropped consent (its handler still running) is
	// rejected as superseded, not as expired.
	rec := httptest.NewRecorder()
	h.s.consentCallback(rec, httptest.NewRequest(http.MethodGet, "/oauth/callback?"+
		url.Values{"state": {cu.Query().Get("state")}, "code": {"c"}}.Encode(), nil), p)
	if rec.Code != 400 || h.has("api") {
		t.Fatalf("callback on a dropped consent = %d", rec.Code)
	}
	assertConsentLog(t, logs.String(), "OAuth consent callback rejected", "superseded", 1, cu)
	if cu2 := h.consentURL(t); cu2.String() == cu.String() {
		t.Fatal("same URL after reload")
	}
}

func TestOAuthConsentCallback(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	h.store.Delete("w", "api")
	h.store.Delete("w", "api-refresh")
	cu := h.consentURL(t)
	key := cooldownKey("w", h.envPtr())
	h.s.oauthCooldown.start(key, h.s.oauthCooldown.generation(), time.Hour)
	if !h.s.oauthCooldown.cooling(key) {
		t.Fatal("setup: no cooldown")
	}
	state := cu.Query().Get("state")
	code, page := cbGet(t, callbackURL(cu, url.Values{"state": {state}, "code": {"auth-code-xyz"}}))
	if code != 200 || !strings.Contains(page, "Signed in") || strings.Contains(page, state) || strings.Contains(page, "auth-code-xyz") {
		t.Fatalf("callback = %d %q", code, page)
	}
	f := te.lastForm(t)
	if f.Get("grant_type") != "authorization_code" || f.Get("code") != "auth-code-xyz" || f.Get("client_id") != "gcid" ||
		f.Get("client_secret") != testClientSecret || f.Get("redirect_uri") != cu.Query().Get("redirect_uri") ||
		pkceChallenge(f.Get("code_verifier")) != cu.Query().Get("code_challenge") {
		t.Fatalf("exchange form = %v", f)
	}
	if h.stored(t, "api") != "new" || h.stored(t, "api-refresh") != "r9" {
		t.Fatalf("stored access %q refresh %q", h.stored(t, "api"), h.stored(t, "api-refresh"))
	}
	if h.s.oauthCooldown.cooling(key) {
		t.Fatal("cooldown not cleared by the consent")
	}
	waitClosed(t, listenerAddr(cu))
	if err := h.callAPI(); err != nil {
		t.Fatalf("op after consent: %v", err)
	}
}

func TestOAuthConsentCallbackLock(t *testing.T) {
	u := newAPIUpstream(t, "new")
	te := newGTokenEP(t)
	h := jsonHarness(t, u, te, "")
	h.store.Delete("w", "api")
	h.store.Delete("w", "api-refresh")
	cu := h.consentURL(t)
	waiting := make(chan struct{}, 1)
	hook := func() { waiting <- struct{}{} }
	h.s.oauthLockHook.Store(&hook)
	h.s.oauthRefreshMu.Lock()
	done := make(chan int, 1)
	go func() {
		c, _ := cbGet(t, callbackURL(cu, url.Values{"state": {cu.Query().Get("state")}, "code": {"c"}}))
		done <- c
	}()
	<-waiting // the exchange is about to take the lock the test holds
	if n := te.calls.Load(); n != 0 {
		h.s.oauthRefreshMu.Unlock()
		t.Fatalf("token calls = %d while oauthRefreshMu is held, want 0", n)
	}
	h.s.oauthRefreshMu.Unlock()
	if c := <-done; c != 200 || te.calls.Load() != 1 {
		t.Fatalf("callback %d, token calls %d", c, te.calls.Load())
	}
}

func TestOAuthConsentCallbackRejects(t *testing.T) {
	type tc struct {
		name      string
		q         func(state string) url.Values
		answer    func(w http.ResponseWriter, _ url.Values)
		keepsOpen bool
		want      int
		reason    string // EG0106: the logged rejection reason; "": no rejection line
	}
	noRefresh := func(w http.ResponseWriter, _ url.Values) { w.Write([]byte(`{"access_token":"a-only"}`)) }
	bad := func(w http.ResponseWriter, _ url.Values) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant"}`))
	}
	for _, c := range []tc{
		{"wrong state", func(string) url.Values { return url.Values{"state": {"nope"}, "code": {"c"}} }, nil, true, 400, "bad_state"},
		{"missing state", func(string) url.Values { return url.Values{"code": {"c"}} }, nil, true, 400, "bad_state"},
		{"error with wrong state", func(string) url.Values { return url.Values{"state": {"nope"}, "error": {"access_denied"}} }, nil, true, 400, "bad_state"},
		{"access_denied", func(s string) url.Values { return url.Values{"state": {s}, "error": {"access_denied"}} }, nil, false, 400, ""},
		{"exchange 400", func(s string) url.Values { return url.Values{"state": {s}, "code": {"c"}} }, bad, false, 502, ""},
		{"no refresh_token", func(s string) url.Values { return url.Values{"state": {s}, "code": {"c"}} }, noRefresh, false, 502, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newAPIUpstream(t, "new")
			te := newGTokenEP(t)
			te.answer = c.answer
			h := jsonHarness(t, u, te, "")
			h.store.Delete("w", "api")
			h.store.Delete("w", "api-refresh")
			logs := &syncBuf{}
			h.s.logger = zerolog.New(logs)
			cu := h.consentURL(t)
			state := cu.Query().Get("state")
			code, page := cbGet(t, callbackURL(cu, c.q(state)))
			if code != c.want || strings.Contains(page, state) {
				t.Fatalf("callback = %d %q", code, page)
			}
			if c.reason != "" {
				assertConsentLog(t, logs.String(), "OAuth consent callback rejected", c.reason, 1, cu)
			} else if strings.Contains(logs.String(), "callback rejected") {
				t.Fatalf("rejection logged for a valid-state callback:\n%s", logs.String())
			}
			if h.has("api") || h.has("api-refresh") {
				t.Fatal("tokens stored")
			}
			addr := listenerAddr(cu)
			if c.keepsOpen {
				if dialRefused(addr) {
					t.Fatal("listener closed by an invalid request")
				}
				if cu2 := h.consentURL(t); cu2.String() != cu.String() {
					t.Fatal("pending consent replaced by an invalid request")
				}
				return
			}
			waitClosed(t, addr)
			if cu2 := h.consentURL(t); cu2.String() == cu.String() {
				t.Fatal("same URL after a failed consent")
			}
		})
	}

	t.Run("replay and other paths", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		te := newGTokenEP(t)
		h := jsonHarness(t, u, te, "")
		h.store.Delete("w", "api")
		h.store.Delete("w", "api-refresh")
		logs := &syncBuf{}
		h.s.logger = zerolog.New(logs)
		cu := h.consentURL(t)
		ru, _ := url.Parse(cu.Query().Get("redirect_uri"))
		if code, _ := cbGet(t, "http://"+ru.Host+"/other"); code != 404 {
			t.Fatalf("other path = %d, want 404", code)
		}
		// Hold the lock so the first (valid) callback is mid-exchange (state already
		// marked used) while the replay arrives.
		waiting := make(chan struct{}, 1)
		hook := func() { waiting <- struct{}{} }
		h.s.oauthLockHook.Store(&hook)
		h.s.oauthRefreshMu.Lock()
		done := make(chan int, 1)
		q := url.Values{"state": {cu.Query().Get("state")}, "code": {"c"}}
		go func() { c, _ := cbGet(t, callbackURL(cu, q)); done <- c }()
		h.s.consents.mu.Lock()
		p := h.s.consents.pending[cooldownKey("w", h.envPtr())]
		h.s.consents.mu.Unlock()
		<-waiting
		code, _ := cbGet(t, callbackURL(cu, q))
		// EG0106: a wrong state on the used consent is bad_state (state is checked before replay).
		wrong, _ := cbGet(t, callbackURL(cu, url.Values{"state": {"nope"}, "code": {"c"}}))
		h.s.oauthRefreshMu.Unlock()
		if code != 400 || wrong != 400 {
			t.Fatalf("replay = %d, wrong state on a used consent = %d, want 400", code, wrong)
		}
		assertConsentLog(t, logs.String(), "OAuth consent callback rejected", "replay", 1, cu)
		assertConsentLog(t, logs.String(), "OAuth consent callback rejected", "bad_state", 1, cu)
		if c := <-done; c != 200 || te.calls.Load() != 1 {
			t.Fatalf("first callback %d, token calls %d", c, te.calls.Load())
		}
		// A callback on the consent its first callback completed is superseded, not replay.
		rec := httptest.NewRecorder()
		h.s.consentCallback(rec, httptest.NewRequest(http.MethodGet, "/oauth/callback?"+q.Encode(), nil), p)
		if rec.Code != 400 || te.calls.Load() != 1 {
			t.Fatalf("callback after completion = %d, token calls %d", rec.Code, te.calls.Load())
		}
		assertConsentLog(t, logs.String(), "OAuth consent callback rejected", "superseded", 1, cu)
	})
}

func TestOAuthNoClientJSONNoConsent(t *testing.T) {
	t.Run("oauth without client JSON, no tokens", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		te := newTokenEndpoint(t, 0)
		h := apiHarness(t, u, te.srv.URL)
		h.store.Delete("w", "api")
		h.store.Delete("w", "api-refresh")
		code, body, _ := h.opCall(t)
		if code == 403 || body["consent_url"] != nil {
			t.Fatalf("op = %d %v, want no consent", code, body)
		}
		if got := u.calls(); len(got) != 1 || got[0] != "" {
			t.Fatalf("upstream saw %q, want one call without Authorization", got)
		}
		if te.calls.Load() != 0 {
			t.Fatalf("token calls = %d", te.calls.Load())
		}
	})
	t.Run("site without oauth", func(t *testing.T) {
		u := newAPIUpstream(t, "new")
		env := "            base_url: " + u.srv.URL + "\n            auth:\n              type: bearer\n" +
			"            secret_ref: secret://w/api\n"
		h := newCredHarness(t, map[string]string{"w": "      api:\n        environments:\n          prod:\n" + env},
			[]string{"api.get"}, apiOps)
		code, body, _ := h.opCall(t)
		if code == 403 || body["consent_url"] != nil {
			t.Fatalf("op = %d %v, want no consent", code, body)
		}
		if got := u.calls(); len(got) != 1 || got[0] != "" {
			t.Fatalf("upstream saw %q", got)
		}
	})
}

func TestExampleConfigLoads(t *testing.T) {
	// config.Load would refuse the template's empty agent token_sha256 placeholders, so decode it.
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.example", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("config.example/config.yaml: %v", err)
	}
	o := cfg.Workspaces["initech"].Sites["gdocs"].Environments["prod"].OAuth
	if o == nil || o.ClientJSONRef == "" || strings.Join(o.Scopes, " ") !=
		"https://www.googleapis.com/auth/documents https://www.googleapis.com/auth/drive.metadata.readonly https://www.googleapis.com/auth/spreadsheets" {
		t.Fatalf("gdocs oauth = %+v", o)
	}
}
