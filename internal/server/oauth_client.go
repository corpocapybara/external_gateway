package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/secrets"
)

// oauthClientCreds is what a token-endpoint call (refresh or code exchange) and a
// consent URL need from an env's oauth block (EG0097 D2).
type oauthClientCreds struct {
	ClientID     string
	ClientSecret string
	TokenURL     string
	AuthURL      string
}

// parseClientJSON reads a Google client-secret JSON. Only an `installed`
// (Desktop-app) client is accepted: a `web` client needs registered redirect URIs,
// which a random loopback port cannot match. Errors never quote the value.
func parseClientJSON(raw []byte) (oauthClientCreds, error) {
	var doc struct {
		Installed *struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
			AuthURI      string `json:"auth_uri"`
			TokenURI     string `json:"token_uri"`
		} `json:"installed"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return oauthClientCreds{}, errors.New("client JSON is not valid JSON")
	}
	in := doc.Installed
	if in == nil {
		return oauthClientCreds{}, errors.New("client JSON has no installed object (only Desktop-app clients are supported)")
	}
	switch {
	case strings.TrimSpace(in.ClientID) == "":
		return oauthClientCreds{}, errors.New("client JSON has no installed.client_id")
	case strings.TrimSpace(in.ClientSecret) == "":
		return oauthClientCreds{}, errors.New("client JSON has no installed.client_secret")
	}
	return oauthClientCreds{
		ClientID:     strings.TrimSpace(in.ClientID),
		ClientSecret: strings.TrimSpace(in.ClientSecret),
		TokenURL:     strings.TrimSpace(in.TokenURI),
		AuthURL:      strings.TrimSpace(in.AuthURI),
	}, nil
}

// oauthClientCreds resolves env's client credentials for workspace. Without
// client_json_ref they are the config values (a client secret that does not
// resolve stays empty, as before EG0097); with it the JSON supplies them and
// non-empty config client_id, token_url and client_secret_ref override.
func (s *Server) oauthClientCreds(env *config.Environment, workspace string) (oauthClientCreds, error) {
	o := env.OAuth
	var c oauthClientCreds
	if o.ClientJSONRef != "" {
		ws, name := parseSecretRef(o.ClientJSONRef)
		raw, err := secrets.ResolveWithWorkspaceCheck(ws, name, workspace)
		if err != nil {
			return oauthClientCreds{}, fmt.Errorf("oauth client_json_ref: %w", err)
		}
		if c, err = parseClientJSON(raw); err != nil {
			return oauthClientCreds{}, err
		}
	}
	if o.ClientID != "" {
		c.ClientID = o.ClientID
	}
	if o.TokenURL != "" {
		c.TokenURL = o.TokenURL
	}
	if o.ClientSecretRef != "" {
		ws, name := parseSecretRef(o.ClientSecretRef)
		if cs, err := secrets.ResolveWithWorkspaceCheck(ws, name, workspace); err == nil {
			c.ClientSecret = strings.TrimSpace(string(cs))
		}
	}
	if c.TokenURL == "" {
		return oauthClientCreds{}, errors.New("oauth: no token URL (set token_url or a client JSON with token_uri)")
	}
	return c, nil
}

// sameWorkspaceRef reports whether ref names a secret of workspace: a token write
// never lands in another workspace's secret (EG0097 D9).
func sameWorkspaceRef(ref, workspace string) bool {
	ws, _ := parseSecretRef(ref)
	return ws == workspace
}

// isCrossTenant reports whether err is ResolveWithWorkspaceCheck's cross-workspace refusal.
func isCrossTenant(err error) bool {
	return err != nil && strings.Contains(err.Error(), "cross-tenant secret access denied")
}
