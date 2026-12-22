package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/teleport"
	"github.com/external_gateway/internal/policy"
)

// App tunnels and the _msearch body (EG0109).

func (s *Server) newAppTunnels() *teleport.AppTunnels {
	a := teleport.NewAppTunnels(s.teleport.Runner, func(ctx context.Context, c teleport.Cluster) (teleport.ClusterStatus, error) {
		st, err := s.teleport.Status(ctx, []teleport.Cluster{c})
		if err != nil {
			return teleport.ClusterStatus{}, err
		}
		return st[0], nil
	})
	a.Log = func(step string, err error) {
		s.logger.Warn().Err(err).Str("step", step).Msg("app tunnel start")
	}
	return a
}

// Close stops what the server keeps running (the app tunnels).
func (s *Server) Close() { s.appTunnels.Load().Close() }

// CheckConfigOps is the check of a config against its ops: a start, /admin/reload
// and `egw --check-config` (EG0114) all run it, so put a new cross-check here.
func CheckConfigOps(cfg *config.Config, reg *policy.OperationRegistry) error {
	return checkTeleportAppOps(cfg, reg)
}

// checkTeleportAppOps refuses every op that cannot use a tunnel on a site
// reached through one: another connector than http-rest, or an http-rest
// handler that reads base_url itself. Config and ops load apart, so it runs
// after both.
func checkTeleportAppOps(cfg *config.Config, reg *policy.OperationRegistry) error {
	var bad []string
	for wsName, ws := range cfg.Workspaces {
		for siteName, site := range ws.Sites {
			if !usesTeleportApp(site) {
				continue
			}
			for id, op := range reg.Operations {
				why := ""
				switch {
				case op.Site != siteName:
				case op.Connector != "http-rest":
					why = "connector " + op.Connector
				case op.JiraAttachmentContent:
					why = "jira_attachment_content"
				case op.SlackFileContent:
					why = "slack_file_content"
				}
				if why != "" {
					bad = append(bad, fmt.Sprintf("operation %s: %s cannot use teleport_app (workspace %s site %s)", id, why, wsName, siteName))
				}
			}
		}
	}
	sort.Strings(bad)
	errs := make([]error, len(bad))
	for i, msg := range bad {
		errs[i] = errors.New(msg)
	}
	return errors.Join(errs...)
}

func usesTeleportApp(site config.Site) bool {
	for _, env := range site.Environments {
		if env.TeleportApp != nil {
			return true
		}
	}
	return false
}

// teleportApp is one request's use of an app tunnel.
type teleportApp struct {
	app, env, proxyHost string
	*teleport.Lease
}

func (s *Server) acquireTeleportApp(ws *config.Workspace, ta *config.TeleportApp) (*teleportApp, error) {
	site := ws.Sites[ta.Site]
	if site.Disabled {
		return nil, fmt.Errorf("teleport_app: site %s is disabled", ta.Site)
	}
	env, ok := site.Environments[ta.Env]
	if !ok {
		return nil, fmt.Errorf("teleport_app: %s env %s is not configured", ta.Site, ta.Env)
	}
	cluster, err := teleportCluster(ta.Env, env)
	if err != nil {
		return nil, err
	}
	tunnels := s.appTunnels.Load()
	lease, err := tunnels.Acquire(context.Background(), cluster, ta.App)
	// A reload closed the supervisor under this request: use the new one, once.
	if current := s.appTunnels.Load(); errors.Is(err, teleport.ErrShuttingDown) && current != tunnels {
		lease, err = current.Acquire(context.Background(), cluster, ta.App)
	}
	if err != nil {
		return nil, err
	}
	return &teleportApp{app: ta.App, env: ta.Env, proxyHost: env.Host, Lease: lease}, nil
}

var loopbackAddr = regexp.MustCompile(`(https?://)?127[.]0[.]0[.]1:[0-9]+`)

// requestFailed is the reply for a request the tunnel did not answer. It stops
// the tunnel only when tsh has exited or the connection was lost (owner
// 2026-12-21); anything else, a timeout included, is the ordinary upstream
// error. No reply names the loopback address.
func (t *teleportApp) requestFailed(err error) error {
	if t.Exited() || teleport.ConnectionLost(err) {
		t.Stop()
		return fmt.Errorf("tunnel to %s closed; retry the op", t.app)
	}
	return fmt.Errorf("upstream request failed: %s", loopbackAddr.ReplaceAllString(err.Error(), t.app))
}

// checkSession stops the tunnel when the answer is Teleport's redirect to its
// web login.
func (t *teleportApp) checkSession(status int, location string) error {
	if !teleport.LauncherRedirect(status, location, t.proxyHost) {
		return nil
	}
	t.Stop()
	return teleport.SessionInvalid(t.app, t.env)
}

// teleportAppWriteLimit is the response write deadline an op on a tunnel site
// needs, 0 for any other: a first call also starts the tunnel.
func teleportAppWriteLimit(ws *config.Workspace, op *policy.Operation) time.Duration {
	if op.Connector != "http-rest" {
		return 0
	}
	if usesTeleportApp(ws.Sites[op.Site]) {
		return teleport.TunnelStartLimit + time.Minute
	}
	return 0
}

// buildMsearch is the two-line NDJSON of one search: each line is marshalled,
// never concatenated from the agent's text.
func buildMsearch(spec *policy.MsearchSpec, params map[string]interface{}) ([]byte, error) {
	index, _ := params["index"].(string)
	if !spec.Matches(index) {
		return nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("index must be an index name or wildcard inside %s", spec.IndexPattern)}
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
