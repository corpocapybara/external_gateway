package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/teleport"
	"github.com/external_gateway/internal/policy"
)

// App tunnels and the _msearch body (EG0109).

func (s *Server) newAppTunnels() *teleport.AppTunnels {
	return teleport.NewAppTunnels(s.teleport.Runner, func(ctx context.Context, c teleport.Cluster) (teleport.ClusterStatus, error) {
		st, err := s.teleport.Status(ctx, []teleport.Cluster{c})
		if err != nil {
			return teleport.ClusterStatus{}, err
		}
		return st[0], nil
	})
}

// Close stops what the server keeps running (the app tunnels).
func (s *Server) Close() { s.appTunnels.Load().Close() }

// checkTeleportAppOps refuses a non-http-rest op on a site reached through a
// tunnel; config and ops load apart, so it runs after both.
func checkTeleportAppOps(cfg *config.Config, reg *policy.OperationRegistry) error {
	var bad []string
	for wsName, ws := range cfg.Workspaces {
		for siteName, site := range ws.Sites {
			for _, env := range site.Environments {
				if env.TeleportApp == nil {
					continue
				}
				for id, op := range reg.Operations {
					if op.Site == siteName && op.Connector != "http-rest" {
						bad = append(bad, fmt.Sprintf("operation %s: connector %s cannot use teleport_app (workspace %s site %s)", id, op.Connector, wsName, siteName))
					}
				}
				break
			}
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return errors.New(bad[0])
}

// teleportApp is one request's use of an app tunnel.
type teleportApp struct {
	app, env, proxyHost, base string
	tunnels                   *teleport.AppTunnels
	release                   func()
}

func (s *Server) acquireTeleportApp(ws *config.Workspace, ta *config.TeleportApp) (*teleportApp, error) {
	env, ok := ws.Sites[ta.Site].Environments[ta.Env]
	if !ok {
		return nil, fmt.Errorf("teleport_app: %s env %s is not configured", ta.Site, ta.Env)
	}
	cluster, err := teleportCluster(ta.Env, env)
	if err != nil {
		return nil, err
	}
	tunnels := s.appTunnels.Load()
	base, release, err := tunnels.Acquire(context.Background(), cluster, ta.App)
	if err != nil {
		return nil, err
	}
	return &teleportApp{app: ta.App, env: ta.Env, proxyHost: env.Host, base: base, tunnels: tunnels, release: release}, nil
}

// closed stops the tunnel after a transport error; the reply names no URL.
func (t *teleportApp) closed() error {
	t.tunnels.Stop(t.base)
	return fmt.Errorf("tunnel to %s closed; retry the op", t.app)
}

// checkSession stops the tunnel when the answer is Teleport's redirect to its
// web login.
func (t *teleportApp) checkSession(status int, location string) error {
	if status != 302 {
		return nil
	}
	u, err := url.Parse(location)
	if err != nil || (!strings.EqualFold(u.Hostname(), t.proxyHost) && !strings.HasPrefix(u.Path, "/web/launch")) {
		return nil
	}
	t.tunnels.Stop(t.base)
	return fmt.Errorf("Teleport app session for %s is not valid; call teleport.login with env %s", t.app, t.env)
}

// teleportAppWriteLimit is the response write deadline an op on a tunnel site
// needs, 0 for any other: a first call also starts the tunnel.
func teleportAppWriteLimit(ws *config.Workspace, op *policy.Operation) time.Duration {
	if op.Connector != "http-rest" {
		return 0
	}
	for _, env := range ws.Sites[op.Site].Environments {
		if env.TeleportApp != nil {
			return teleport.TunnelStartLimit + time.Minute
		}
	}
	return 0
}

// buildMsearch is the two-line NDJSON of one search: each line is marshalled,
// never concatenated from the agent's text.
func buildMsearch(spec *policy.MsearchSpec, params map[string]interface{}) ([]byte, error) {
	index, _ := params["index"].(string)
	if !spec.Matches(index) {
		return nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("index must be one index name matching %s", spec.IndexPattern)}
	}
	query, ok := params["query"].(map[string]interface{})
	if !ok || query == nil {
		return nil, errors.New("parameter query must be a JSON object")
	}
	var body []byte
	for _, line := range []interface{}{map[string]string{"index": index}, query} {
		b, err := json.Marshal(line)
		if err != nil {
			return nil, fmt.Errorf("building msearch body: %w", err)
		}
		body = append(append(body, b...), '\n')
	}
	return body, nil
}
