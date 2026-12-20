package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/external_gateway/internal/secrets"
)

// The owner sees and starts a Google sign-in without an agent call:
// GET /admin/oauth/consents lists signin_needed, POST starts a consent.

func decodeSigninNeeded(t *testing.T, h *credHarness) []signinNeed {
	t.Helper()
	w := adminDo(h.s, http.MethodGet, "/admin/oauth/consents?workspace=w", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var out struct {
		SigninNeeded []signinNeed `json:"signin_needed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.SigninNeeded == nil {
		t.Fatalf("body %s: %v", w.Body.String(), err)
	}
	return out.SigninNeeded
}

func TestAdminSigninNeededMissingRefresh(t *testing.T) {
	h := jsonHarness(t, newAPIUpstream(t, "new"), newGTokenEP(t), "")
	if got := decodeSigninNeeded(t, h); len(got) != 0 {
		t.Fatalf("refresh token stored: %+v", got)
	}
	h.store.Delete("w", "api-refresh")
	secrets.GetResolver().FlushCache()
	got := decodeSigninNeeded(t, h)
	if len(got) != 1 || got[0].Site != "api" || got[0].Env != "prod" || got[0].Workspace != "w" || got[0].Reason == "" {
		t.Fatalf("got %+v", got)
	}
}

func TestAdminSigninNeededInvalidGrant(t *testing.T) {
	te := newGTokenEP(t)
	te.answer = func(w http.ResponseWriter, _ url.Values) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant"}`))
	}
	h := jsonHarness(t, newAPIUpstream(t, "new"), te, "")
	h.consentURL(t)
	// A live consent is listed under consents, not signin_needed.
	if got := decodeSigninNeeded(t, h); len(got) != 0 {
		t.Fatalf("pending consent also listed as needed: %+v", got)
	}
	// The link expires unused: the rejected refresh token still needs a sign-in.
	h.s.consents.clear()
	got := decodeSigninNeeded(t, h)
	if len(got) != 1 || !strings.Contains(got[0].Reason, "refused") {
		t.Fatalf("got %+v", got)
	}
	// A secret write (owner stored a token by hand) clears the mark.
	if w := adminDo(h.s, http.MethodPost, "/admin/secrets", `{"workspace":"w","name":"api-refresh","value":"r2"}`); w.Code != 200 {
		t.Fatalf("secret write %d", w.Code)
	}
	if got := decodeSigninNeeded(t, h); len(got) != 0 {
		t.Fatalf("after secret write: %+v", got)
	}
}

func TestAdminConsentStart(t *testing.T) {
	te := newGTokenEP(t)
	h := jsonHarness(t, newAPIUpstream(t, "new"), te, "")
	h.store.Delete("w", "api-refresh")
	secrets.GetResolver().FlushCache()
	t.Cleanup(h.s.consents.clear)

	w := adminDo(h.s, http.MethodPost, "/admin/oauth/consents", `{"workspace":"w","site":"api","env":"prod"}`)
	if w.Code != 200 {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	var c consentInfo
	json.Unmarshal(w.Body.Bytes(), &c)
	if c.Site != "api" || c.Env != "prod" || !strings.HasPrefix(c.ConsentURL, "https://accounts.example/auth?") || c.ExpiresAt == "" {
		t.Fatalf("consent %+v", c)
	}
	if got := decodeSigninNeeded(t, h); len(got) != 0 {
		t.Fatalf("started consent still listed as needed: %+v", got)
	}
	// Again: the same live consent, and the agent's op gets the same link.
	w2 := adminDo(h.s, http.MethodPost, "/admin/oauth/consents", `{"workspace":"w","site":"api","env":"prod"}`)
	var c2 consentInfo
	json.Unmarshal(w2.Body.Bytes(), &c2)
	if c2.ConsentURL != c.ConsentURL {
		t.Fatal("second start opened another consent")
	}
	if u := h.consentURL(t); u.String() != c.ConsentURL {
		t.Fatal("op got a different link than the owner")
	}
	// The owner completes it: tokens stored, nothing needed any more.
	cu, _ := url.Parse(c.ConsentURL)
	if code, _ := cbGet(t, callbackURL(cu, url.Values{"state": {cu.Query().Get("state")}, "code": {"c"}})); code != 200 {
		t.Fatalf("callback %d", code)
	}
	if h.stored(t, "api-refresh") != "r9" {
		t.Fatal("refresh token not stored")
	}
	if got := decodeSigninNeeded(t, h); len(got) != 0 {
		t.Fatalf("after sign-in: %+v", got)
	}

	for body, want := range map[string]int{
		`{"workspace":"w","site":"api","env":"nope"}`:    404,
		`{"workspace":"w","site":"nope","env":"prod"}`:   404,
		`{"workspace":"nope","site":"api","env":"prod"}`: 404,
		`not json`: 400,
	} {
		if got := adminDo(h.s, http.MethodPost, "/admin/oauth/consents", body).Code; got != want {
			t.Errorf("POST %s = %d, want %d", body, got, want)
		}
	}
}
