package server

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/claudesessions"
	"github.com/external_gateway/internal/policy"
)

// claude-sessions (EG0142): per-transcript token and tool-call figures of the
// owner's Claude Code sessions, read by the gateway service.
const (
	claudeSessionsTimeout    = 60 * time.Second
	claudeSessionsWriteLimit = 90 * time.Second // beyond the server's 30 s WriteTimeout
	claudeSessionsMaxWindow  = 192 * time.Hour
)

// claudeWindow reads start and end (ValidateParams has checked they are
// RFC 3339) and refuses a reversed window or one over 192h.
func claudeWindow(params map[string]interface{}) (time.Time, time.Time, error) {
	var t [2]time.Time
	for i, name := range []string{"start", "end"} {
		s, _ := params[name].(string)
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return t[0], t[1], &policy.ConstraintDenied{Detail: fmt.Sprintf("parameter %s must be an RFC 3339 timestamp", name)}
		}
		t[i] = v
	}
	if !t[1].After(t[0]) {
		return t[0], t[1], &policy.ConstraintDenied{Detail: "end must be after start"}
	}
	if t[1].Sub(t[0]) > claudeSessionsMaxWindow {
		return t[0], t[1], &policy.ConstraintDenied{Detail: "the window from start to end may not exceed 192h"}
	}
	return t[0], t[1], nil
}

// checkClaudeWindow is the dry-run path's check: a claude-sessions op with a
// bad window is not answered "allow".
func checkClaudeWindow(op *policy.Operation, params map[string]interface{}) error {
	if op.Connector != "claude-sessions" {
		return nil
	}
	_, _, err := claudeWindow(params)
	return err
}

func claudeSessionsWriteDeadline(op *policy.Operation) time.Duration {
	if op.Connector != "claude-sessions" {
		return 0
	}
	return claudeSessionsWriteLimit
}

func (s *Server) executeClaudeSessions(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, _ string) (int, []byte, error) {
	start, end, err := claudeWindow(params)
	if err != nil {
		return 0, nil, err
	}
	site, ok := ws.Sites[op.Site]
	if !ok {
		return 0, nil, fmt.Errorf("site %s not found", op.Site)
	}
	_, env, err := resolveEnv(site, op.Site, params)
	if err != nil {
		return 0, nil, err
	}
	if env.TranscriptsRoot == "" {
		return 0, nil, fmt.Errorf("site %s has no transcripts_root", op.Site)
	}
	ctx, cancel := context.WithTimeout(context.Background(), claudeSessionsTimeout)
	defer cancel()
	reply, err := claudesessions.Usage(ctx, claudesessions.Query{Root: env.TranscriptsRoot, Include: env.Include,
		Exclude: env.Exclude, Start: start, End: end})
	if err != nil {
		return 0, nil, err
	}
	body, err := json.Marshal(reply)
	return 200, body, err
}
