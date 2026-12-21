package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/teleport"
	"github.com/external_gateway/internal/policy"
)

const (
	teleportDefaultTimeout = 180 * time.Second
	teleportMinTimeout     = 30 * time.Second
	teleportMaxTimeout     = 600 * time.Second
)

func teleportTimeout(params map[string]interface{}) time.Duration {
	v, ok := params["timeout_seconds"].(float64)
	if !ok {
		return teleportDefaultTimeout
	}
	// Clamp the float before converting: a huge value would overflow Duration.
	if !(v >= teleportMinTimeout.Seconds()) {
		return teleportMinTimeout
	}
	if v > teleportMaxTimeout.Seconds() {
		return teleportMaxTimeout
	}
	return time.Duration(v) * time.Second
}

// teleportWriteLimit is the response write deadline a teleport login needs, 0
// for any other op.
func teleportWriteLimit(ws *config.Workspace, op *policy.Operation, params map[string]interface{}) time.Duration {
	if op.Connector != "teleport" || op.Method != "LOGIN" {
		return 0
	}
	n := len(ws.Sites[op.Site].Environments)
	if n == 0 {
		n = 1
	}
	// Per cluster: its timeout plus the runner's 5 s WaitDelay (10 s kept);
	// once: the status reads before and after (StatusTimeout each) and 30 s.
	per := teleportTimeout(params) + 10*time.Second
	return per*time.Duration(n) + 2*teleport.StatusTimeout + 30*time.Second
}

func teleportClusters(ws *config.Workspace, op *policy.Operation) ([]teleport.Cluster, error) {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return nil, fmt.Errorf("site %s not found in workspace", op.Site)
	}
	var out []teleport.Cluster
	for name, env := range site.Environments {
		c, err := teleportCluster(name, env)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("site %s has no teleport environments", op.Site)
	}
	teleport.SortClusters(out)
	return out, nil
}

func teleportCluster(name string, env config.Environment) (teleport.Cluster, error) {
	if env.Host == "" {
		return teleport.Cluster{}, fmt.Errorf("teleport env %s: host is required", name)
	}
	if env.TshPath == "" || !filepath.IsAbs(env.TshPath) {
		return teleport.Cluster{}, fmt.Errorf("teleport env %s: tsh_path must be an absolute path", name)
	}
	if st, err := os.Stat(env.TshPath); err != nil || st.IsDir() {
		return teleport.Cluster{}, fmt.Errorf("teleport env %s: tsh not found at %s", name, env.TshPath)
	}
	return teleport.Cluster{Env: name, Host: env.Host, Port: env.Port, Tsh: env.TshPath}, nil
}

func (s *Server) executeTeleport(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, _ string) (int, []byte, error) {
	clusters, err := teleportClusters(ws, op)
	if err != nil {
		return 0, nil, err
	}
	env, _ := params["env"].(string)
	if env != "" {
		found := false
		for _, c := range clusters {
			found = found || c.Env == env
		}
		if !found {
			return 0, nil, fmt.Errorf("unknown teleport env %q", env)
		}
	}
	ctx := context.Background()
	switch op.Method {
	case "STATUS":
		st, err := s.teleport.Status(ctx, clusters)
		if err != nil {
			return 0, nil, err
		}
		if env != "" {
			for _, c := range st {
				if c.Env == env {
					st = []teleport.ClusterStatus{c}
					break
				}
			}
		}
		body, err := json.Marshal(map[string]interface{}{"clusters": st})
		return 200, body, err
	case "LOGIN":
		reply, err := s.teleport.Login(ctx, clusters, env, teleportTimeout(params))
		if err != nil {
			return 0, nil, err
		}
		body, err := json.Marshal(reply)
		return 200, body, err
	default:
		return 0, nil, fmt.Errorf("unknown teleport method: %s", op.Method)
	}
}
