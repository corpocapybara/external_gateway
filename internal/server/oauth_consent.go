package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/secrets"
)

// consentTTL is how long a pending owner consent (and its loopback listener) lives (EG0097 D5).
const consentTTL = 10 * time.Minute

const consentDetail = "Google sign-in needed: ask the owner to open consent_url in a browser on the gateway machine within 10 minutes"

// oauthConsentError is returned by a connector when the op needs the owner's
// browser consent; executeOp turns it into 403 rule oauth_consent (EG0097 D6).
// URL is empty when no listener could be opened.
type oauthConsentError struct {
	URL    string
	Detail string
}

func (e *oauthConsentError) Error() string { return "oauth consent required: " + e.Detail }

// pendingConsent is one owner consent waiting for its callback. It keeps the env
// refs and creds it started with: an exchange running when a reload lands still
// writes to those refs (accepted, D5).
type pendingConsent struct {
	key         string
	workspace   string
	site        string // site and env whose call started it (EG0100)
	env         string
	secretRef   string
	refreshRef  string
	creds       oauthClientCreds
	url         string
	state       string
	verifier    string
	redirectURI string
	created     time.Time
	used        bool // guarded by consentStore.mu
	srv         *http.Server
	closeOnce   sync.Once
}

func (p *pendingConsent) close() {
	p.closeOnce.Do(func() { p.srv.Close() })
}

// shutdown closes p's listener at once but lets a running handler (the
// callback that ends p) finish writing its page first; Close after 5 s.
func (p *pendingConsent) shutdown() {
	p.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if p.srv.Shutdown(ctx) != nil {
			p.srv.Close()
		}
	})
}

// consentStore holds the pending consents, one per cooldownKey (workspace +
// access secret ref), in memory only. Nil-safe like oauthCooldown.
type consentStore struct {
	mu      sync.Mutex
	now     func() time.Time
	listen  func() (net.Listener, error)
	pending map[string]*pendingConsent
	// rejected holds the cooldownKeys whose stored refresh token Google refused
	// (invalid_grant): the owner must sign in again even when no agent call is
	// waiting. Cleared by a successful refresh or consent, or a secret write.
	rejected map[string]bool
}

func newConsentStore() *consentStore {
	return &consentStore{
		now:      time.Now,
		listen:   func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") },
		pending:  map[string]*pendingConsent{},
		rejected: map[string]bool{},
	}
}

// markRejected records that key's refresh token was refused (invalid_grant).
func (c *consentStore) markRejected(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.rejected == nil {
		c.rejected = map[string]bool{}
	}
	c.rejected[key] = true
	c.mu.Unlock()
}

// forgetRejected clears key's mark after a working token was stored.
func (c *consentStore) forgetRejected(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.rejected, key)
	c.mu.Unlock()
}

// clearRejected drops every mark (a secret write: the owner may have stored a
// new refresh token by hand).
func (c *consentStore) clearRejected() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.rejected = map[string]bool{}
	c.mu.Unlock()
}

// livePending reports whether key has a live consent whose link is unused.
func (c *consentStore) livePending(key string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	p, ok := c.pending[key]
	return ok && !p.used
}

func (c *consentStore) isRejected(key string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rejected[key]
}

// sweepLocked closes and drops every entry older than consentTTL; c.mu is held.
func (c *consentStore) sweepLocked() {
	now := c.now()
	for k, p := range c.pending {
		if now.Sub(p.created) >= consentTTL {
			delete(c.pending, k)
			p.close()
		}
	}
}

// pendingErr returns the live consent's error for key, or nil when none is pending.
func (c *consentStore) pendingErr(key string) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	if p, ok := c.pending[key]; ok {
		return &oauthConsentError{URL: p.url, Detail: consentDetail}
	}
	return nil
}

// cancel drops p if it is still the entry for its key (pointer identity, so a
// late callback never removes a newer consent) and shuts its server down; it is
// called from p's own callback, so the shutdown waits for that handler to return.
func (c *consentStore) cancel(p *pendingConsent) {
	c.mu.Lock()
	if c.pending[p.key] == p {
		delete(c.pending, p.key)
	}
	c.mu.Unlock()
	go p.shutdown()
}

// consentInfo is one pending consent as GET /admin/oauth/consents lists it (EG0100 D1).
type consentInfo struct {
	Workspace  string `json:"workspace"`
	Site       string `json:"site"`
	Env        string `json:"env"`
	ConsentURL string `json:"consent_url"`
	ExpiresAt  string `json:"expires_at"`
}

// list returns workspace's live consents whose state is unused, sorted by site
// then env; never nil (EG0100 D2). A used one is mid-exchange: its link is spent.
func (c *consentStore) list(workspace string) []consentInfo {
	out := make([]consentInfo, 0)
	if c == nil {
		return out
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	for _, p := range c.pending {
		if p.workspace != workspace || p.used {
			continue
		}
		out = append(out, consentInfo{Workspace: p.workspace, Site: p.site, Env: p.env, ConsentURL: p.url,
			ExpiresAt: p.created.Add(consentTTL).UTC().Format(time.RFC3339)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Site != out[j].Site {
			return out[i].Site < out[j].Site
		}
		return out[i].Env < out[j].Env
	})
	return out
}

// info returns key's live, unused consent as the listing shows it.
func (c *consentStore) info(key string) (consentInfo, bool) {
	if c == nil {
		return consentInfo{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	p, ok := c.pending[key]
	if !ok || p.used {
		return consentInfo{}, false
	}
	return consentInfo{Workspace: p.workspace, Site: p.site, Env: p.env, ConsentURL: p.url,
		ExpiresAt: p.created.Add(consentTTL).UTC().Format(time.RFC3339)}, true
}

// clear drops every pending consent (admin reload, D7).
func (c *consentStore) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	old := c.pending
	c.pending = map[string]*pendingConsent{}
	c.mu.Unlock()
	for _, p := range old {
		p.close()
	}
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// startConsent returns the pending consent for env (opening one when none is
// live) as an *oauthConsentError. It never takes s.oauthRefreshMu: callers run it
// after refreshOAuthToken has returned.
func (s *Server) startConsent(env *config.Environment, workspace, site, envName string) error {
	c := s.consents
	if c == nil {
		return &oauthConsentError{Detail: "oauth consent is not available"}
	}
	creds, err := s.oauthClientCreds(env, workspace)
	if err != nil {
		return &oauthConsentError{Detail: "Google sign-in needed but the client JSON is unusable: " + err.Error()}
	}
	if creds.AuthURL == "" {
		return &oauthConsentError{Detail: "Google sign-in needed but the client JSON has no auth_uri"}
	}
	// The callback could never store the tokens: refuse before opening a listener.
	if !sameWorkspaceRef(env.SecretRef, workspace) || !sameWorkspaceRef(env.OAuth.RefreshSecretRef, workspace) {
		return &oauthConsentError{Detail: "Google sign-in needed but the token secret refs are outside workspace " + workspace}
	}
	key := cooldownKey(workspace, env)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
	if p, ok := c.pending[key]; ok {
		return &oauthConsentError{URL: p.url, Detail: consentDetail}
	}
	state, err1 := randomToken()
	verifier, err2 := randomToken()
	if err1 != nil || err2 != nil {
		return &oauthConsentError{Detail: "Google sign-in needed but no random state could be made"}
	}
	ln, err := c.listen()
	if err != nil {
		return &oauthConsentError{Detail: "Google sign-in needed but the loopback listener could not open: " + err.Error()}
	}
	port := ln.Addr().(*net.TCPAddr).Port
	redirect := "http://127.0.0.1:" + strconv.Itoa(port) + "/oauth/callback"
	q := url.Values{}
	q.Set("client_id", creds.ClientID)
	q.Set("redirect_uri", redirect)
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(nonEmpty(env.OAuth.Scopes), " "))
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	q.Set("state", state)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(creds.AuthURL, "?") {
		sep = "&"
	}
	p := &pendingConsent{
		key: key, workspace: workspace, site: site, env: envName, secretRef: env.SecretRef, refreshRef: env.OAuth.RefreshSecretRef,
		creds: creds, url: creds.AuthURL + sep + q.Encode(), state: state, verifier: verifier,
		redirectURI: redirect, created: c.now(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/callback", func(w http.ResponseWriter, r *http.Request) { s.consentCallback(w, r, p) })
	p.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	c.pending[key] = p
	go p.srv.Serve(ln)
	s.logger.Info().Str("workspace", workspace).Str("site", site).Str("env", envName).Int("port", port).
		Msg("OAuth consent started; waiting for the owner")
	return &oauthConsentError{URL: p.url, Detail: consentDetail}
}

func nonEmpty(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func consentPage(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<!doctype html><title>external_gateway</title><p>%s</p>", msg)
}

// consentCallback handles the redirect for p (D5): state first, so a stray local
// request cannot cancel the consent; then error=, then the PKCE code exchange.
func (s *Server) consentCallback(w http.ResponseWriter, r *http.Request, p *pendingConsent) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	c := s.consents
	q := r.URL.Query()
	c.mu.Lock()
	// Expire p itself without closing its server synchronously: this request runs on it.
	if c.pending[p.key] == p && c.now().Sub(p.created) >= consentTTL {
		delete(c.pending, p.key)
		go p.shutdown()
	}
	live := c.pending[p.key] == p
	stateOK := subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(p.state)) == 1
	replay := p.used
	if live && stateOK && !replay {
		p.used = true
	}
	c.mu.Unlock()
	switch {
	case !live:
		consentPage(w, http.StatusBadRequest, "This sign-in link has expired. Run the operation again, or use Sign in to Google in the External Gateway app, for a new one.")
		return
	case !stateOK || replay:
		consentPage(w, http.StatusBadRequest, "This sign-in request is not valid.")
		return
	}
	if q.Get("error") != "" {
		c.cancel(p)
		s.logger.Info().Str("workspace", p.workspace).Str("error", q.Get("error")).Msg("OAuth consent refused at Google")
		consentPage(w, http.StatusBadRequest, "Sign-in was not completed. Run the operation again to retry.")
		return
	}
	if err := s.exchangeConsentCode(p, q.Get("code")); err != nil {
		c.cancel(p)
		s.logger.Error().Err(err).Str("workspace", p.workspace).Msg("OAuth consent code exchange failed")
		consentPage(w, http.StatusBadGateway, "Sign-in failed at the token exchange. Run the operation again to retry.")
		return
	}
	consentPage(w, http.StatusOK, "Signed in to Google. You can close this tab.")
	c.cancel(p)
}

// exchangeConsentCode swaps code for tokens under s.oauthRefreshMu and stores
// them: refresh token first, so a failed second write still leaves one to
// refresh from. Nothing is stored unless both tokens arrived.
func (s *Server) exchangeConsentCode(p *pendingConsent, code string) error {
	if code == "" {
		return fmt.Errorf("callback has no code")
	}
	if !sameWorkspaceRef(p.secretRef, p.workspace) || !sameWorkspaceRef(p.refreshRef, p.workspace) {
		return fmt.Errorf("token secret refs are outside workspace %s", p.workspace)
	}
	if hook := s.oauthLockHook.Load(); hook != nil {
		(*hook)()
	}
	s.oauthRefreshMu.Lock()
	defer s.oauthRefreshMu.Unlock()
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("code_verifier", p.verifier)
	form.Set("redirect_uri", p.redirectURI)
	form.Set("client_id", p.creds.ClientID)
	if p.creds.ClientSecret != "" {
		form.Set("client_secret", p.creds.ClientSecret)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.creds.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Error        string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tok)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("token endpoint answered %d %s", resp.StatusCode, tok.Error)
	}
	at, rt := strings.TrimSpace(tok.AccessToken), strings.TrimSpace(tok.RefreshToken)
	if at == "" || rt == "" {
		return fmt.Errorf("token response lacks access_token or refresh_token")
	}
	resolver := secrets.GetResolver()
	rws, rname := parseSecretRef(p.refreshRef)
	if err := resolver.Set(rws, rname, []byte(rt)); err != nil {
		return fmt.Errorf("storing refresh token: %w", err)
	}
	aws, aname := parseSecretRef(p.secretRef)
	if err := resolver.Set(aws, aname, []byte(at)); err != nil {
		return fmt.Errorf("storing access token: %w", err)
	}
	resolver.FlushCache()
	s.oauthCooldown.forget(p.key)
	s.consents.forgetRejected(p.key)
	s.logger.Info().Str("workspace", p.workspace).Str("secret_ref", p.secretRef).Msg("OAuth consent completed; tokens stored")
	return nil
}
