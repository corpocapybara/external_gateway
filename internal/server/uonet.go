package server

import (
	"context"
	"fmt"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/uonet"
	"github.com/external_gateway/internal/policy"
	"github.com/external_gateway/internal/secrets"
)

// executeUonetConnector runs a uonet op (EG0077): the action is op.Path, a
// fixed table in the connector. It picks the env, takes the session from the
// cache (logging in on a miss with the env's user and its secret_ref password,
// resolved with the cross-tenant check) and returns the op's result JSON; an
// expired session is logged in again once inside uonet.Run.
func (s *Server) executeUonetConnector(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (int, []byte, error) {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return 0, nil, fmt.Errorf("site %s not found", op.Site)
	}
	envName, env, err := resolveEnv(site, op.Site, params)
	if err != nil {
		return 0, nil, err
	}
	if env.BaseURL == "" || env.User == "" || env.SecretRef == "" {
		return 0, nil, fmt.Errorf("uonet environment %s needs base_url, user and secret_ref", envName)
	}
	opts := s.uonetOpts
	if opts.Logf == nil {
		opts.Logf = func(format string, args ...any) { s.logger.Debug().Msgf(format, args...) }
	}
	login := func() (*uonet.Session, error) {
		wsName, secretName := parseSecretRef(env.SecretRef)
		password, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace)
		if err != nil {
			return nil, err
		}
		secrets.GetTaintRegistry().Taint(password)
		return uonet.Login(context.Background(), env.BaseURL, env.User, string(password), opts)
	}
	key := uonet.Key(workspace, op.Site, envName)
	body, err := uonet.Run(context.Background(), s.uonetSessions, key, login, op.Path, params)
	if err != nil {
		return 0, nil, err
	}
	return 200, body, nil
}
