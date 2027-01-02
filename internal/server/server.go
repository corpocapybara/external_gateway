package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/external_gateway/internal/admintoken"
	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors"
	"github.com/external_gateway/internal/connectors/email"
	"github.com/external_gateway/internal/connectors/formsession"
	"github.com/external_gateway/internal/connectors/httprest"
	"github.com/external_gateway/internal/connectors/postgres"
	"github.com/external_gateway/internal/connectors/sessioncache"
	"github.com/external_gateway/internal/connectors/teleport"
	"github.com/external_gateway/internal/connectors/uonet"
	"github.com/external_gateway/internal/metrics"
	"github.com/external_gateway/internal/policy"
	"github.com/external_gateway/internal/redact"
	"github.com/external_gateway/internal/secrets"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

const (
	maxAdminSecretBody = 1 << 20  // 1 MiB: certificates/tokens fit, runaway bodies do not
	maxAdminDiagBody   = 64 << 10 // 64 KiB
)

// secretIDRe is the allowed shape of a workspace or secret name accepted by the
// admin API (all names in config.example and docs fit it).
var secretIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// runtimeState is the config and operation registry that must change together on
// hot-reload; handlers read it through one atomic pointer so a request never sees
// new config with an old registry.
type runtimeState struct {
	cfg *config.Config
	reg *policy.OperationRegistry
}

type Server struct {
	state         atomic.Pointer[runtimeState]
	logger        zerolog.Logger
	mux           *http.ServeMux
	auditLog      *audit.Logger
	httpClient    *httprest.Connector
	emailConn     *email.Connector
	configChecksum atomic.Value
	opsPath       string
	oauthRefreshMu sync.Mutex
	// oauthCooldown skips the token endpoint for an access token whose refresh
	// failed or whose retry was still rejected (EG0044); cleared wherever creds is.
	oauthCooldown  *oauthCooldown
	// consents are the pending owner OAuth consents (EG0097), dropped on reload.
	consents *consentStore
	// oauthLockHook, when set (tests only), runs just before a refresh or a
	// consent exchange takes oauthRefreshMu.
	oauthLockHook atomic.Pointer[func()]
	// emailRootCAs verifies IMAP/SMTP certificates; nil (system roots) in
	// production, set only by package-server tests.
	emailRootCAs *x509.CertPool
	tunnelCheckerFactory func(*config.Config) policy.TunnelChecker
	slackFilesBase string
	creds          *credCache
	// form-session ops (EG0042): the login client and the per workspace/site/env
	// session cookies, cleared wherever creds is.
	formLogin      *formsession.Connector
	formSessions   *formsession.Sessions
	// uonet ops (EG0077): the sessions per workspace/site/env, cleared with formSessions,
	// and the options every uonet login and data call gets (zero in production; tests
	// set Transport so the fake *.edu.test hosts reach an httptest server).
	uonetSessions *sessioncache.Cache[*uonet.Session]
	uonetOpts     uonet.Options
	// outlook-calendar ops (EG0094): event create and delete run under a per
	// workspace+calendar+key lock; calendarLockHook (tests only) runs when a
	// caller finds that lock held, just before it waits.
	calendarLocks    keyLocks
	calendarLockHook func(key string)
	// metrics counts op requests since start for GET /admin/metrics (EG0066);
	// a Server field, not runtimeState, so a reload keeps the counters.
	metrics *metrics.Collector
	// teleport ops (EG0107): tsh status and login as the desktop user; tests
	// replace its Runner.
	teleport *teleport.Service
	// appTunnels runs the tsh app tunnels (EG0109); a reload swaps it.
	appTunnels atomic.Pointer[teleport.AppTunnels]
}

func New(cfg *config.Config, reg *policy.OperationRegistry, opsPath string, logger zerolog.Logger) *Server {
	checksum := computeChecksum(cfg.ConfigPath)
	s := &Server{
		logger:   logger,
		mux:      http.NewServeMux(),
		auditLog: audit.GetLogger(),
		httpClient: httprest.NewConnector(),
		emailConn: email.NewConnector(),
		opsPath:  opsPath,
		creds:    newCredCache(),
		oauthCooldown: newOAuthCooldown(),
		consents:      newConsentStore(),
		formLogin:   formsession.NewConnector(),
		formSessions: formsession.NewSessions(),
		uonetSessions: uonet.NewSessions(),
		metrics:      metrics.New(),
		teleport:     &teleport.Service{Runner: teleport.DesktopRunner()},
	}
	if err := CheckConfigOps(cfg, reg); err != nil {
		logger.Fatal().Err(err).Msg("config and ops do not fit")
	}
	s.appTunnels.Store(s.newAppTunnels())
	s.state.Store(&runtimeState{cfg: cfg, reg: reg})
	s.configChecksum.Store(checksum)
	// s.logger is read at call time, so a logger swapped in later (tests) is used (EG0106).
	s.consents.onDrop = func(p *pendingConsent, why string) {
		consentLog(s.logger.Info(), p).Str("reason", why).Msg("OAuth consent dropped without a callback")
	}
	s.setupRoutes()
	return s
}

// SetTunnelCheckerFactory registers how to build a TunnelChecker from a config so
// a hot-reload can re-attach one to the rebuilt registry.
func (s *Server) SetTunnelCheckerFactory(f func(*config.Config) policy.TunnelChecker) {
	s.tunnelCheckerFactory = f
}

// writeRedactedJSON marshals obj and, as an outbound backstop, replaces any known
// secret value (tainted at resolution time) before writing it to the caller — so
// a credential never reaches the agent even if response shaping is disabled or an
// upstream echoes it back.
func (s *Server) writeRedactedJSON(w http.ResponseWriter, obj interface{}) {
	buf, err := json.Marshal(obj)
	if err != nil {
		http.Error(w, "failed to encode response", http.StatusInternalServerError)
		return
	}
	buf = secrets.GetTaintRegistry().Redact(buf)
	_, _ = w.Write(buf)
}

func (s *Server) registry() *policy.OperationRegistry {
	return s.state.Load().reg
}

func (s *Server) cfg() *config.Config {
	return s.state.Load().cfg
}

func computeChecksum(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return "unknown"
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (s *Server) setupRoutes() {
	s.mux.HandleFunc("/healthz", s.handleHealthz)
	s.mux.HandleFunc("/whoami", s.handleWhoami)
	s.mux.HandleFunc("/capabilities", s.handleCapabilities)
	s.mux.HandleFunc("/help", s.handleHelp)
	s.mux.HandleFunc("/feedback", s.handleFeedback)
	s.mux.HandleFunc("/v1/workspaces/", s.handleWorkspaceOp)
	s.mux.HandleFunc("/admin/", s.handleAdmin)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) handleWhoami(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	agentID := s.authenticate(r)
	if agentID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	agent := s.cfg().GetAgentByTokenSHA(agentID)
	if agent == nil {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}

	type GrantInfo struct {
		Workspace  string   `json:"workspace"`
		Operations []string `json:"operations"`
	}

	var grants []GrantInfo
	for _, grant := range agent.Grants {
		role := s.cfg().GetRole(grant.Role)
		if role != nil {
			grants = append(grants, GrantInfo{
				Workspace:  grant.Workspace,
				Operations: role.Operations,
			})
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"agent_id": agent.ID,
		"grants":   grants,
	})
}

func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	agentID := s.authenticate(r)
	if agentID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	agent := s.cfg().GetAgentByTokenSHA(agentID)
	if agent == nil {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}

	workspace := r.URL.Query().Get("workspace")
	if workspace == "" {
		http.Error(w, "workspace query param required", http.StatusBadRequest)
		return
	}

	hasAccess := false
	for _, grant := range agent.Grants {
		if grant.Workspace == workspace {
			hasAccess = true
			break
		}
	}
	if !hasAccess {
		http.Error(w, "workspace not accessible", http.StatusForbidden)
		return
	}

	ws := s.cfg().GetWorkspace(workspace)
	if ws == nil {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}

	type OpCapability struct {
		ID       string            `json:"id"`
		Params   map[string]any    `json:"params"`
		Site     string            `json:"site"`
		Method   string            `json:"method,omitempty"`
		Path     string            `json:"path,omitempty"`
		Example  string            `json:"example"`
	}

	// Only operations this agent is granted in this workspace are listed;
	// the workspace's other operations are not disclosed.
	ops := []OpCapability{}
	wsOps := s.grantedOperations(agent, workspace, ws)

	opIDs := make([]string, 0, len(wsOps))
	for id := range wsOps {
		opIDs = append(opIDs, id)
	}
	sort.Strings(opIDs)

	for _, id := range opIDs {
		op := wsOps[id]
		params := make(map[string]any)
		for name, def := range op.Params {
			params[name] = map[string]any{
				"type":     def.Type,
				"required": def.Required,
			}
			if def.Values != nil {
				params[name].(map[string]any)["values"] = def.Values
			}
			if def.MaxLen > 0 {
				params[name].(map[string]any)["maxlen"] = def.MaxLen
			}
			if def.Pattern != "" {
				params[name].(map[string]any)["pattern"] = def.Pattern
			}
			if def.Keys != nil {
				params[name].(map[string]any)["keys"] = def.Keys
			}
		}
		ops = append(ops, OpCapability{
			ID:     id,
			Params: params,
			Site:   op.Site,
			Method: op.Method,
			Path:   op.Path,
			Example: s.buildExample(workspace, id, op.Params),
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"workspace":      workspace,
		"operations":     ops,
		"config_checksum": s.configChecksum.Load().(string),
		"credentials":    s.credentialStatus(workspace, ws, wsOps),
		"features": map[string]string{
			"postgres_ast_parsing":    "semicolon-multi-statement-detect",
			"response_field_filter":   "enabled",
			"admin_auth":              map[bool]string{true: "enabled", false: "unconfigured"}[s.cfg().AdminTokenSHA != ""],
			"cross_tenant_isolation":  "enabled",
			"config_signing":          "sha256-checksum",
			"config_hot_reload":       "enabled",
			"secret_empty_detect":     "enabled",
		},
	})
}

// grantedOperations returns the registry operations the agent may run in the
// workspace (via its role grants there), skipping operations whose site is disabled.
func (s *Server) grantedOperations(agent *config.Agent, workspace string, ws *config.Workspace) map[string]*policy.Operation {
	ops := make(map[string]*policy.Operation)
	for _, grant := range agent.Grants {
		if grant.Workspace != workspace {
			continue
		}
		role := s.cfg().GetRole(grant.Role)
		if role == nil {
			continue
		}
		for _, opID := range role.Operations {
			if op, ok := s.registry().Get(opID); ok && !ws.Sites[op.Site].Disabled {
				ops[opID] = op
			}
		}
	}
	return ops
}

// agentHasWorkspace reports whether the agent holds any grant in the workspace.
func agentHasWorkspace(agent *config.Agent, workspace string) bool {
	for _, grant := range agent.Grants {
		if grant.Workspace == workspace {
			return true
		}
	}
	return false
}

func (s *Server) buildExample(workspace, opID string, params map[string]policy.ParamDef) string {
	port := s.cfg().Server.Port
	if port == 0 {
		port = 8443
	}
	var bodyParts []string
	for name, def := range params {
		if name == "env" {
			continue
		}
		val := `"` + name + `_value"`
		switch def.Type {
		case "bool":
			val = "$true"
		case "int":
			val = "42"
		case "object":
			val = "@{}"
		case "array":
			val = "@()"
		}
		bodyParts = append(bodyParts, fmt.Sprintf(`%s=%s`, name, val))
	}
	body := "@{env=`\"prod`\";" + strings.Join(bodyParts, ";") + "} | ConvertTo-Json"
	return fmt.Sprintf(
		`$h=@{Authorization="Bearer <token>"}; Invoke-RestMethod -Uri "http://127.0.0.1:%d/v1/workspaces/%s/op/%s" -Method Post -Body (%s) -ContentType "application/json" -Headers $h`,
		port, workspace, opID, body,
	)
}

func (s *Server) handleWorkspaceOp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tokenSHA := s.authenticate(r)
	if tokenSHA == "" {
		if r.URL.Query().Get("dry_run") != "true" {
			s.metrics.Unattributed()
		}
		s.writeDeny(w, r, "", "", "", "authentication", "missing or invalid token")
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/v1/workspaces/")
	parts := strings.SplitN(path, "/", 4)
	if len(parts) < 3 || parts[0] == "" || parts[1] != "op" {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	workspace := parts[0]
	opID := parts[2]
	r.Body = http.MaxBytesReader(w, r.Body, maxOpBodyBytes)

	if r.URL.Query().Get("dry_run") == "true" {
		s.handleDryRun(w, r, tokenSHA, workspace, opID)
		return
	}

	s.executeOp(w, r, tokenSHA, workspace, opID)
}

// maxOpBodyBytes caps an operation's JSON params, which for an upload carry the
// whole file base64-encoded (a 10 MB file is about 14 MB of base64).
const maxOpBodyBytes = 20 << 20

// auditParams is what the audit log records for an op's params: an uploaded
// file's base64 content is replaced by its length.
func auditParams(op *policy.Operation, params map[string]interface{}) map[string]interface{} {
	if op.Multipart == nil {
		return params
	}
	content, ok := params[op.Multipart.ContentParam].(string)
	if !ok {
		return params
	}
	out := make(map[string]interface{}, len(params))
	for k, v := range params {
		out[k] = v
	}
	out[op.Multipart.ContentParam] = fmt.Sprintf("<%d base64 chars>", len(content))
	return out
}

func (s *Server) handleDryRun(w http.ResponseWriter, r *http.Request, tokenSHA, workspace, opID string) {
	st := s.state.Load()
	agent := st.cfg.GetAgentByTokenSHA(tokenSHA)
	if agent == nil {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}
	// Audit records name the configured agent id, never the token hash: a
	// rotated token must not split an agent's history.
	agentID := agent.ID

	ws := st.cfg.GetWorkspace(workspace)
	if ws == nil {
		s.writeDeny(w, r, agentID, workspace, opID, "workspace", "workspace not found")
		return
	}

	op, ok := st.reg.Get(opID)
	if !ok {
		s.writeUnknownOp(w, agent, agentID, workspace, opID)
		return
	}

	if !agentHasOp(st.cfg, agent, workspace, opID) {
		s.writeDeny(w, r, agentID, workspace, opID, "grant", "operation not allowed for this agent")
		return
	}

	if site, ok := ws.Sites[op.Site]; ok && site.Disabled {
		s.writeDeny(w, r, agentID, workspace, opID, "disabled", "integration "+op.Site+" is disabled in this workspace")
		return
	}

	var params map[string]interface{}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
	}

	if err := st.reg.ValidateParams(op, params, ws); err != nil {
		s.writeDeny(w, r, agentID, workspace, opID, "validation", err.Error())
		return
	}

	if err := st.reg.CheckConstraints(op, params, ws); err != nil {
		s.writeDeny(w, r, agentID, workspace, opID, "constraint", err.Error())
		return
	}

	if params == nil {
		params = map[string]interface{}{}
	}
	st.reg.ApplyDefaults(op, params)
	if err := checkEnvSelection(ws, op, params); err != nil {
		s.writeDeny(w, r, agentID, workspace, opID, "validation", err.Error())
		return
	}
	// A refused index, datasource or query must not be answered "allow"
	// (EG0110, EG0113).
	if _, err := buildOpBody(op, params); err != nil {
		s.writeDeny(w, r, agentID, workspace, opID, "constraint", err.Error())
		return
	}
	if err := checkClaudeWindow(op, params); err != nil {
		s.writeDeny(w, r, agentID, workspace, opID, "constraint", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"decision": "allow",
		"message":  "dry run - no secret resolved, no upstream called",
	})
}

func (s *Server) executeOp(w http.ResponseWriter, r *http.Request, tokenSHA, workspace, opID string) {
	st := s.state.Load()
	requestID := uuid.New().String()
	start := time.Now()

	agent := st.cfg.GetAgentByTokenSHA(tokenSHA)
	if agent == nil {
		// Gone from config (reload) since authenticate: there is no agent id to
		// audit, and the token hash is never written in its place.
		s.metrics.Unattributed()
		s.writeDeny(w, r, "", workspace, opID, "agent", "agent not found")
		return
	}
	// Audit records name the configured agent id, never the token hash: a
	// rotated token must not split an agent's history.
	agentID := agent.ID

	ws := st.cfg.GetWorkspace(workspace)
	if ws == nil {
		s.metrics.Unattributed()
		s.writeDeny(w, r, agentID, workspace, opID, "workspace", "workspace not found")
		return
	}

	op, ok := st.reg.Get(opID)
	if !ok {
		s.metrics.Unattributed()
		s.writeUnknownOp(w, agent, agentID, workspace, opID)
		return
	}

	// Workspace and op resolved: from here every return is exactly one of a
	// deny, a reject or an executed call in the op's metrics entry (EG0066).
	deny := func(rule, detail string) {
		s.metrics.Denied(workspace, opID)
		s.writeDeny(w, r, agentID, workspace, opID, rule, detail)
	}

	if !agentHasOp(st.cfg, agent, workspace, opID) {
		deny("grant", "operation not allowed for this agent")
		return
	}

	if site, ok := ws.Sites[op.Site]; ok && site.Disabled {
		deny("disabled", "integration "+op.Site+" is disabled in this workspace")
		return
	}

	var params map[string]interface{}
	var body []byte
	if r.Body != nil {
		var readErr error
		body, readErr = io.ReadAll(r.Body)
		var tooLarge *http.MaxBytesError
		if errors.As(readErr, &tooLarge) {
			s.metrics.Rejected(workspace, opID)
			http.Error(w, fmt.Sprintf("request body exceeds %d bytes", tooLarge.Limit), http.StatusRequestEntityTooLarge)
			return
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &params); err != nil {
				s.metrics.Rejected(workspace, opID)
				http.Error(w, "invalid JSON body", http.StatusBadRequest)
				return
			}
		}
	}

	if err := st.reg.ValidateParams(op, params, ws); err != nil {
		deny("validation", err.Error())
		return
	}

	if err := st.reg.CheckConstraints(op, params, ws); err != nil {
		deny("constraint", err.Error())
		return
	}

	if err := s.checkParamScopes(ws, op, params); err != nil {
		deny("scope", err.Error())
		return
	}

	// Defaults first: an op-level `env` default selects the environment, and the
	// env and tunnel checks must see the environment the request will use.
	if params == nil {
		params = map[string]interface{}{}
	}
	st.reg.ApplyDefaults(op, params)

	if err := checkEnvSelection(ws, op, params); err != nil {
		deny("validation", err.Error())
		return
	}

	if err := checkTunnelAccess(st, ws, op, params); err != nil {
		deny("tunnel", err.Error())
		return
	}
	exactBodyNumbers(op, body, params)

	if op.Precheck == policy.PrecheckCommand {
		if err := runPrecheckCommand(r.Context(), ws, op, params, workspace); err != nil {
			var cd *policy.ConstraintDenied
			if errors.As(err, &cd) {
				deny("constraint", cd.Detail)
				return
			}
			deny("constraint", err.Error())
			return
		}
	}

	var upstreamStatus int
	var responseBody []byte
	var err error

	if op.Connector == "outlook-calendar" {
		// Calendar list, lock wait, key lookup and POST can outlast the 30 s
		// WriteTimeout (EG0094 D11).
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(outlookCalendarWriteLimit))
	}
	if op.Connector == "jira-move" {
		// The bulk-move wait (up to jiraMoveWaitLimit) outlasts the server's 30 s
		// WriteTimeout; extend this response's deadline so the answer still
		// reaches the agent (EG0080). A writer without deadlines ignores it.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(jiraMoveWaitLimit + 30*time.Second))
	}
	if limit := teleportAppWriteLimit(ws, op); limit > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(limit))
	}
	if limit := teleportWriteLimit(ws, op, params); limit > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(limit))
	}
	if limit := claudeSessionsWriteDeadline(op); limit > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(limit))
	}
	upstreamStatus, responseBody, err = s.dispatchConnector(ws, op, params, workspace)

	var cd *policy.ConstraintDenied
	if errors.As(err, &cd) {
		deny("constraint", cd.Detail)
		return
	}
	// EG0097 D6: the owner must consent; the URL goes to the agent, never to the audit.
	var ce *oauthConsentError
	if errors.As(err, &ce) {
		s.metrics.Denied(workspace, opID)
		var extra map[string]interface{}
		if ce.URL != "" {
			extra = map[string]interface{}{"consent_url": ce.URL}
		}
		s.writeDenyFields(w, r, agentID, workspace, opID, "oauth_consent", ce.Detail, extra)
		return
	}

	latency := time.Since(start).Milliseconds()
	if policy.IsPostgresExec(op) {
		affected, committed := execAuditOutcome(responseBody, err)
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		s.auditLog.LogAllowWrite(requestID, agentID, workspace, opID, auditParams(op, params), latency, upstreamStatus, affected, committed, errText)
	} else {
		s.auditLog.LogAllow(requestID, agentID, workspace, opID, auditParams(op, params), latency, upstreamStatus)
	}
	s.metrics.Executed(workspace, opID, latency, err != nil || upstreamStatus >= 400)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", requestID)

	if err != nil {
		s.writeRedactedJSON(w, map[string]interface{}{
			"request_id": requestID,
			"status":     "error",
			"operation":  opID,
			"workspace":  workspace,
			"error":      err.Error(),
		})
		return
	}

	// Numbers keep the digits the upstream sent: a float64 decode would round
	// an integer above 2^53 on its way to the agent (EG0111).
	result := decodeJSONObject(responseBody)
	if result == nil {
		s.writeRedactedJSON(w, map[string]interface{}{
			"request_id":      requestID,
			"operation":       opID,
			"workspace":       workspace,
			"upstream_status": upstreamStatus,
			"upstream_body":   string(responseBody),
		})
		return
	}

	result["request_id"] = requestID
	result["operation"] = opID
	result["workspace"] = workspace
	// Surface the upstream HTTP status so callers can confirm the real outcome —
	// essential for write ops whose success body is empty (e.g. a Jira transition
	// returns 204 No Content). Without this, success and failure look identical.
	result["upstream_status"] = upstreamStatus
	s.writeRedactedJSON(w, result)
}

// checkParamScopes enforces workspace allow-lists for free-form params that are
// not enum-validated in the policy layer. Today that is the Slack channel param:
// when slack_channels is configured, any op that takes a `channel` must name an
// allowed channel. Enforced only when the list is set (unset = no restriction).
func (s *Server) checkParamScopes(ws *config.Workspace, op *policy.Operation, params map[string]interface{}) error {
	if len(ws.Policy.SlackChannels) > 0 {
		if _, hasChannel := op.Params["channel"]; hasChannel {
			if ch, _ := params["channel"].(string); ch != "" {
				allowed := false
				for _, c := range ws.Policy.SlackChannels {
					if c == ch {
						allowed = true
						break
					}
				}
				if !allowed {
					return fmt.Errorf("channel %q is not in slack_channels", ch)
				}
			}
		}
	}
	return nil
}

// agentHasOp checks the grant against cfg, the same snapshot the caller took the
// agent from, so a reload mid-request cannot mix old grants with new roles.
func agentHasOp(cfg *config.Config, agent *config.Agent, workspace, opID string) bool {
	for _, grant := range agent.Grants {
		if grant.Workspace != workspace {
			continue
		}
		role := cfg.GetRole(grant.Role)
		if role == nil {
			continue
		}
		for _, allowed := range role.Operations {
			if allowed == opID {
				return true
			}
		}
	}
	return false
}

// resolveEnv picks the site environment a request targets: the one named by
// `env` (or `cluster`), else the site's default_env, else its only environment.
// A site with several environments and neither is refused, never guessed: Go
// randomises map order, so "the first one" sent calls to a random environment.
func resolveEnv(site config.Site, siteName string, params map[string]interface{}) (string, *config.Environment, error) {
	if len(site.Environments) == 0 {
		return "", nil, fmt.Errorf("no environment found for site %s", siteName)
	}
	names := make([]string, 0, len(site.Environments))
	for name := range site.Environments {
		names = append(names, name)
	}
	sort.Strings(names)

	envName, _ := params["env"].(string)
	if envName == "" {
		envName, _ = params["cluster"].(string)
	}
	if envName == "" {
		envName = site.DefaultEnv
	}
	if envName == "" {
		if len(names) > 1 {
			return "", nil, fmt.Errorf("missing required parameter: env (site %s has environments %s)", siteName, strings.Join(names, ", "))
		}
		envName = names[0]
	}
	env, ok := site.Environments[envName]
	if !ok {
		return "", nil, fmt.Errorf("parameter env=%q is not an environment of site %s (one of %s)", envName, siteName, strings.Join(names, ", "))
	}
	return envName, &env, nil
}

// checkEnvSelection refuses a request whose environment is missing-but-ambiguous
// or unknown, before anything is resolved or sent upstream. It covers the
// connectors that pick their environment with resolveEnv (pickEnv in
// connectorDispatches).
func checkEnvSelection(ws *config.Workspace, op *policy.Operation, params map[string]interface{}) error {
	if d, ok := connectorDispatches[op.Connector]; !ok || !d.pickEnv {
		return nil
	}
	site, ok := ws.Sites[op.Site]
	if !ok {
		return nil
	}
	_, _, err := resolveEnv(site, op.Site, params)
	return err
}

func checkTunnelAccess(st *runtimeState, ws *config.Workspace, op *policy.Operation, params map[string]interface{}) error {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return nil
	}

	_, env, err := resolveEnv(site, op.Site, params)
	if err != nil {
		return nil
	}

	if env.RequiresTunnel == "" {
		return nil
	}

	tunnel := st.cfg.GetTunnel(env.RequiresTunnel)
	if tunnel == nil {
		return fmt.Errorf("required tunnel %s not configured", env.RequiresTunnel)
	}

	if err := st.reg.CheckTunnel(env.RequiresTunnel); err != nil {
		return fmt.Errorf("required tunnel %s is down: bring it up manually", env.RequiresTunnel)
	}

	return nil
}

// buildOpBody is the request body an msearch or ds_query op sends, nil for any
// other op. The dry run and the real call both go through it, so they refuse
// the same requests (EG0113).
func buildOpBody(op *policy.Operation, params map[string]interface{}) ([]byte, error) {
	switch {
	case op.Msearch != nil:
		return buildMsearch(op.Msearch, params)
	case op.DsQuery != nil:
		return buildDsQuery(op.DsQuery, params)
	}
	return nil, nil
}

// exactBodyNumbers re-reads the param an msearch or ds_query body is built
// from with its numbers as sent: the float64 decode rounds an integer above
// 2^53, e.g. a search_after sort value (EG0111). Called after validation, which
// expects float64; a param the request does not carry is left alone.
func exactBodyNumbers(op *policy.Operation, raw []byte, params map[string]interface{}) {
	key := ""
	switch {
	case op.Msearch != nil:
		key = "query"
	case op.DsQuery != nil:
		key = "queries"
	default:
		return
	}
	if v, sent := decodeJSONObject(raw)[key]; sent {
		params[key] = v
	}
}

func (s *Server) executeHttpConnector(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (int, []byte, error) {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return 0, nil, fmt.Errorf("site %s not found in workspace", op.Site)
	}

	envName, env, err := resolveEnv(site, op.Site, params)
	if err != nil {
		return 0, nil, err
	}

	// Built first: a refused index starts no tunnel and sends nothing (EG0109),
	// as does a refused datasource or query (EG0110).
	builtBody, err := buildOpBody(op, params)
	if err != nil {
		return 0, nil, err
	}

	baseURL := env.BaseURL
	var tunnel *teleportApp
	if env.TeleportApp != nil {
		if tunnel, err = s.acquireTeleportApp(ws, env.TeleportApp); err != nil {
			return 0, nil, err
		}
		defer tunnel.Release()
		baseURL = tunnel.Base
	}
	if env.ProxyHost != "" {
		scheme := "http"
		if strings.HasPrefix(baseURL, "https://") {
			scheme = "https"
		}
		proxyPort := env.ProxyPort
		if proxyPort == 0 {
			if scheme == "https" { proxyPort = 443 } else { proxyPort = 80 }
		}
		baseURL = fmt.Sprintf("%s://%s:%d", scheme, env.ProxyHost, proxyPort)
	}
	if baseURL == "" {
		return 0, nil, fmt.Errorf("no base_url configured for environment %q — set it in config to enable this operation", envName)
	}
	if baseURL == "" || baseURL == "-" {
		return 0, nil, fmt.Errorf("base_url for environment %q is not configured (empty or placeholder); update config.<ws>.yaml and deploy", envName)
	}

	if op.Precheck == policy.PrecheckJiraIssueLink {
		if st, body, err := s.precheckJiraLink(ws, op, params, workspace, envName); err != nil || st != 0 {
			return st, body, err
		}
	}
	if op.Precheck == policy.PrecheckGitLabOwnNote {
		if st, body, err := s.precheckGitLabOwnNote(ws, op, params, workspace, envName); err != nil || st != 0 {
			return st, body, err
		}
	}

	path, err := expandPathTemplate(op.Path, map[string]string{
		"site.workspace_id": env.WorkspaceID,
		"site.user_id":      env.UserID,
		"site.workspace":    env.Workspace,
		"site.org":          env.Org,
		"site.group":        env.Group,
	}, params, op.Params)
	if err != nil {
		return 0, nil, err
	}

	// Slack write methods ignore query-string arguments on a JSON POST
	// (invalid_arguments), so their params travel as a form body instead.
	slackForm := op.Site == "slack" && op.Method == "POST" && op.BodyTemplate == ""

	queryParams := url.Values{}
	for key, val := range params {
		if key == "env" || key == "cluster" {
			continue
		}
		if strings.Contains(op.Path, "{"+key+"}") || strings.Contains(op.Path, "{"+key+"|urlencode}") {
			continue
		}
		if strings.Contains(op.BodyTemplate, "{{"+key+"}}") {
			continue
		}
		if op.Multipart != nil && (key == op.Multipart.FilenameParam || key == op.Multipart.ContentParam) {
			continue
		}
		if op.Msearch != nil && (key == "index" || key == "query") {
			continue
		}
		if op.DsQuery != nil && (key == "queries" || key == "from" || key == "to") {
			continue
		}
		// Strings go in raw: formatParamValue JSON-escapes them for body templates,
		// which would turn a JQL `status = "Open"` into `status = \"Open\"` here.
		if str, ok := val.(string); ok {
			queryParams.Add(key, str)
			continue
		}
		queryParams.Add(key, formatParamValue(val))
	}

	urlStr := baseURL + path
	if encoded := queryParams.Encode(); encoded != "" && !slackForm {
		if strings.Contains(path, "?") {
			urlStr += "&" + encoded
		} else {
			urlStr += "?" + encoded
		}
	}

	body := builtBody
	if op.BodyTemplate != "" {
		body, err = s.buildBody(op.BodyTemplate, params)
		if err != nil {
			return 0, nil, fmt.Errorf("building body: %w", err)
		}
	}
	if slackForm {
		body = []byte(queryParams.Encode())
	}
	multipartType := ""
	if op.Multipart != nil {
		body, multipartType, err = buildMultipart(op.Multipart, params)
		if err != nil {
			return 0, nil, fmt.Errorf("building multipart body: %w", err)
		}
	}

	// Only the body's size is logged: bodies carry agent-supplied content
	// (comments, messages), never fit for an info-level log line (EG0055).
	s.logger.Info().
		Str("url", urlStr).
		Str("method", op.Method).
		Int("body_bytes", len(body)).
		Msg("upstream request")

	headers := map[string]string{
		"Accept": "application/json",
		"Content-Type": "application/json",
	}
	if slackForm {
		headers["Content-Type"] = "application/x-www-form-urlencoded"
	}
	if multipartType != "" {
		headers["Content-Type"] = multipartType
	}
	for k, v := range op.Headers {
		headers[k] = v
	}

	if op.Site == "kibana" {
		headers["kbn-xsrf"] = "true"
	}

	// Jenkins CSRF crumb: POST requests need a valid crumb. Fetch it before the main
	// request by calling the crumbIssuer endpoint with the same auth headers. Jenkins
	// binds the crumb to the web session, so the session cookie it sets goes along too.
	if op.Site == "jenkins" && (op.Method == "POST" || op.Method == "PUT") && env.SecretRef != "" {
		crumbURL := strings.TrimSuffix(baseURL, "/") + "/crumbIssuer/api/json"
		crumbHeaders := map[string]string{"Accept": "application/json"}
		wsName, secretName := parseSecretRef(env.SecretRef)
		if secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace); err == nil && string(secret) != "" {
			auth := base64Auth(env.User, strings.TrimSpace(string(secret)))
			crumbHeaders["Authorization"] = "Basic " + auth
		}
		if crumbResp, crumbErr := s.httpClient.Execute(context.Background(), &connectors.Request{
			Method:   "GET",
			Path:     crumbURL,
			Headers:  crumbHeaders,
			Insecure: env.InsecureSkipVerify,
		}); crumbErr == nil && crumbResp.StatusCode == 200 {
			var crumbData struct {
				Crumb            string `json:"crumb"`
				CrumbRequestField string `json:"crumbRequestField"`
			}
			if json.Unmarshal(crumbResp.Body, &crumbData) == nil && crumbData.Crumb != "" {
				headers[crumbData.CrumbRequestField] = crumbData.Crumb
				if cookie := crumbResp.Headers["Set-Cookie"]; cookie != "" {
					headers["Cookie"] = strings.SplitN(cookie, ";", 2)[0]
				}
				s.logger.Info().Str("crumb_field", crumbData.CrumbRequestField).Msg("Jenkins CSRF crumb fetched")
			}
		} else {
			if crumbErr != nil {
				s.logger.Warn().Err(crumbErr).Msg("Jenkins crumb fetch failed")
			} else {
				s.logger.Warn().Int("status", crumbResp.StatusCode).Msg("Jenkins crumb fetch returned non-200")
			}
		}
	}

	s.logger.Info().
		Str("url", urlStr).
		Str("method", op.Method).
		Msg("executing upstream request")

	formKey, formCookie := "", ""
	if op.Connector == "form-session" {
		// Session-cookie auth (EG0042): auth.type is ignored for form-session ops.
		formKey = formsession.Key(workspace, op.Site, envName)
		formCookie, err = s.formSessionCookie(formKey, env, envName, baseURL, workspace)
		if err != nil {
			return 0, nil, err
		}
		headers["Cookie"] = formsession.SessionCookieName + "=" + formCookie
	} else if env.Auth.Type == "basic" && env.User != "" {
		passwd, _ := params["password"].(string)
		secretName := ""
		if passwd == "" {
			wsName, secretName := parseSecretRef(env.SecretRef)
			if secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace); err == nil {
				passwd = string(secret)
			} else {
				s.logger.Error().Err(err).Str("secret_ref", env.SecretRef).Msg("failed to resolve secret")
			}
		}
		if passwd != "" {
			auth := base64Auth(env.User, passwd)
			s.logger.Info().Str("user", env.User).Str("secret_name", secretName).Msg("basic auth resolved")
			headers["Authorization"] = "Basic " + auth
		}
	} else if env.Auth.Type == "bearer" && env.SecretRef != "" {
		wsName, secretName := parseSecretRef(env.SecretRef)
		if secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace); err == nil {
			headers["Authorization"] = "Bearer " + string(secret)
		} else if op.Connector == "http-rest" && env.OAuth != nil && !isCrossTenant(err) {
			// EG0097 D4: no access token yet (missing or empty): refresh, or ask the owner.
			token, err := s.acquireAccessToken(env, workspace, op.Site, envName)
			if err != nil {
				return 0, nil, err
			}
			if token != "" {
				headers["Authorization"] = "Bearer " + token
			}
		} else {
			s.logger.Error().Err(err).Str("secret_ref", env.SecretRef).Msg("failed to resolve secret")
		}
	} else if env.Auth.Type == "api-key" && env.SecretRef != "" {
		wsName, secretName := parseSecretRef(env.SecretRef)
		if secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace); err == nil {
			headers[env.Auth.Header] = string(secret)
		} else {
			s.logger.Error().Err(err).Str("secret_ref", env.SecretRef).Msg("failed to resolve secret")
		}
	} else if env.Auth.Type == "slack-session" && env.SecretRef != "" {
		// Slack browser/desktop session auth: xoxc token as Bearer + xoxd cookie as `d`.
		// Both resolved server-side from WinCred; the agent never sees either value.
		// NOTE: pass `workspace` (the request workspace) — not ws.Site, which is empty
		// for map-based workspaces and would trip the cross-tenant check.
		s.addSlackSessionAuth(headers, env, workspace)
	} else if env.Auth.Type == "trello" && env.SecretRef != "" {
		// Trello key/token go in the Authorization header (OAuth scheme), never the
		// URL query — credentials in the URL leak to request logs and back to the
		// agent via upstream error strings.
		wsName, secretName := parseSecretRef(env.SecretRef)
		secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace)
		if err != nil {
			s.logger.Error().Err(err).Str("secret_ref", env.SecretRef).Msg("failed to resolve trello key")
		} else {
			token := ""
			if env.CookieSecretRef != "" {
				tWs, tName := parseSecretRef(env.CookieSecretRef)
				if tok, err := secrets.ResolveWithWorkspaceCheck(tWs, tName, workspace); err == nil {
					token = strings.TrimSpace(string(tok))
				} else {
					s.logger.Error().Err(err).Str("cookie_secret_ref", env.CookieSecretRef).Msg("failed to resolve trello token")
				}
			}
			headers["Authorization"] = fmt.Sprintf(`OAuth oauth_consumer_key="%s", oauth_token="%s"`, strings.TrimSpace(string(secret)), token)
		}
	}

	// Trello list-scoped write protection: when trello_allowed_lists is configured,
	// operations that target a list must name an allowed list. Ops without a listId
	// param are denied (e.g. add_comment by card ID — fetch the card first to scope it).
	if op.Site == "trello" && len(ws.Policy.TrelloAllowedLists) > 0 {
		listID, _ := params["listId"].(string)
		if listID == "" {
			listID, _ = params["idList"].(string)
		}
		if listID == "" {
			return 0, nil, fmt.Errorf("list-scoped trello operation %s requires a listId or idList parameter; trello_allowed_lists is configured", op.ID)
		}
		allowed := false
		for _, lid := range ws.Policy.TrelloAllowedLists {
			if lid == listID {
				allowed = true
				break
			}
		}
		if !allowed {
			return 0, nil, fmt.Errorf("list %s is not in trello_allowed_lists; operation %s denied", listID, op.ID)
		}
	}

	resp, err := s.httpClient.Execute(context.Background(), &connectors.Request{
		Method:   op.Method,
		Path:     urlStr,
		Headers:  headers,
		Body:     body,
		Insecure: env.InsecureSkipVerify,
	})

	if err != nil {
		s.logger.Error().Err(err).Str("url", urlStr).Msg("upstream request failed")
		if tunnel != nil {
			return 0, nil, tunnel.requestFailed(err)
		}
		return 0, nil, fmt.Errorf("upstream request failed: %w", err)
	}
	if tunnel != nil {
		if err := tunnel.checkSession(resp.StatusCode, resp.Headers["Location"]); err != nil {
			return 0, nil, err
		}
	}

	// Form-session re-login (EG0042): on a 401 or a redirect to /login, drop the
	// stale cookie, log in once more and retry once; a second signal is an error.
	if op.Connector == "form-session" && formsession.NeedsLogin(resp.StatusCode, resp.Headers["Location"]) {
		s.formSessions.Invalidate(formKey, formCookie)
		formCookie, err = s.formSessionCookie(formKey, env, envName, baseURL, workspace)
		if err != nil {
			return 0, nil, err
		}
		headers["Cookie"] = formsession.SessionCookieName + "=" + formCookie
		resp, err = s.httpClient.Execute(context.Background(), &connectors.Request{
			Method:   op.Method,
			Path:     urlStr,
			Headers:  headers,
			Body:     body,
			Insecure: env.InsecureSkipVerify,
		})
		if err != nil {
			s.logger.Error().Err(err).Str("url", urlStr).Msg("upstream request failed after form-session re-login")
			return 0, nil, fmt.Errorf("upstream request failed after re-login: %w", err)
		}
		if formsession.NeedsLogin(resp.StatusCode, resp.Headers["Location"]) {
			s.formSessions.Invalidate(formKey, formCookie)
			return 0, nil, errors.New("form-session: upstream still asks for login after re-login")
		}
	}

	// OAuth auto-refresh: if bearer auth returns 401 and OAuth config is present,
	// use the refresh token to get a new access token, store it, and retry once.
	if op.Connector == "http-rest" && resp.StatusCode == http.StatusUnauthorized && env.Auth.Type == "bearer" && env.OAuth != nil && env.SecretRef != "" {
		s.logger.Info().Str("site", op.Site).Str("url", urlStr).Msg("received 401, attempting OAuth token refresh")
		// A consent already pending: hand its URL back without the token endpoint (EG0097 D3).
		if env.OAuth.ClientJSONRef != "" {
			if cerr := s.consents.pendingErr(cooldownKey(workspace, env)); cerr != nil {
				return 0, nil, cerr
			}
		}
		// Cooling or failed: no retry, the first 401 goes back to the agent.
		res := s.refreshOAuthToken(env, workspace, strings.TrimPrefix(headers["Authorization"], "Bearer "))
		if res.outcome == refreshConsent {
			return 0, nil, s.startConsent(env, workspace, op.Site, envName)
		}
		if res.outcome == refreshRetry {
			wsName, secretName := parseSecretRef(env.SecretRef)
			if secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace); err == nil {
				headers["Authorization"] = "Bearer " + strings.TrimSpace(string(secret))
				resp, err = s.httpClient.Execute(context.Background(), &connectors.Request{
					Method:   op.Method,
					Path:     urlStr,
					Headers:  headers,
					Body:     body,
					Insecure: env.InsecureSkipVerify,
				})
				if err != nil {
					s.logger.Error().Err(err).Str("url", urlStr).Msg("upstream request failed after token refresh")
					return 0, nil, fmt.Errorf("upstream request failed after token refresh: %w", err)
				}
				s.logger.Info().Str("site", op.Site).Int("status", resp.StatusCode).Msg("retry after OAuth token refresh")
				if resp.StatusCode == http.StatusUnauthorized {
					s.oauthCooldown.start(cooldownKey(workspace, env), res.gen, cooldownWindow(env))
				}
			}
		}
	}

	s.logger.Info().
		Str("url", urlStr).
		Int("status", resp.StatusCode).
		Int("body_len", len(resp.Body)).
		Str("body_preview", func() string { r := string(secrets.GetTaintRegistry().Redact(resp.Body)); return r[:min(200, len(r))] }()).
		Msg("upstream response")

	resp.Body = shapeResponse(resp.StatusCode, resp.Body, op.Response.AllowFields)
	return resp.StatusCode, resp.Body, nil
}

// formSessionCookie returns the form-session cookie for key, logging in on a
// cache miss with the environment's user and its secret_ref password (resolved
// with the cross-tenant check). The cookie is tainted so responses and log
// previews redact it.
func (s *Server) formSessionCookie(key string, env *config.Environment, envName, baseURL, workspace string) (string, error) {
	if env.User == "" || env.SecretRef == "" {
		return "", fmt.Errorf("form-session environment %s needs user and secret_ref", envName)
	}
	return s.formSessions.Get(key, func() (string, error) {
		wsName, secretName := parseSecretRef(env.SecretRef)
		password, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace)
		if err != nil {
			return "", err
		}
		cookie, err := s.formLogin.Login(context.Background(), baseURL, env.User, string(password), env.InsecureSkipVerify)
		if err != nil {
			return "", err
		}
		secrets.GetTaintRegistry().Taint([]byte(cookie))
		return cookie, nil
	})
}

// precheckJiraLink GETs the issue link behind an `id` param through the op's own
// site, env, credential and proxy, and scopes both of its ends. It returns
// status 0 and a nil error when the op's request may go on; otherwise the
// response to return (a GET status >= 400, or a transport error) or a
// *policy.ConstraintDenied.
func (s *Server) precheckJiraLink(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace, envName string) (int, []byte, error) {
	scope, err := policy.JiraKeyScopeFor(op, ws)
	if err != nil {
		return 0, nil, &policy.ConstraintDenied{Detail: err.Error()}
	}
	id, _ := params["id"].(string)
	// The synthetic GET op has no Precheck, so it cannot recurse into this function.
	get := &policy.Operation{
		ID: op.ID + ".precheck", Connector: "http-rest", Site: op.Site, Method: "GET",
		Path: "/rest/api/2/issueLink/{id}", Params: map[string]policy.ParamDef{"id": {Type: "string"}},
	}
	// Pass the RESOLVED env name: resolveEnv also honours params["cluster"], so
	// copying only params["env"] would let the GET and the op hit different envs.
	getParams := map[string]interface{}{"id": id, "env": envName}
	st, body, err := s.executeHttpConnector(ws, get, getParams, workspace)
	if err != nil {
		return 0, nil, err
	}
	if st >= 400 {
		return st, body, nil
	}
	deny := func(reason string) (int, []byte, error) {
		return 0, nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("issue link %s: %s", id, reason)}
	}
	if st < 200 || st >= 300 {
		return deny(fmt.Sprintf("unexpected status %d", st))
	}
	var link map[string]interface{}
	if json.Unmarshal(body, &link) != nil || link == nil {
		return deny("response is not a JSON object")
	}
	for _, end := range []string{"inwardIssue", "outwardIssue"} {
		m, ok := link[end].(map[string]interface{})
		if !ok {
			return deny(end + " is missing or not an object")
		}
		// Never echo upstream data (the out-of-scope key) back to the agent.
		if !scope.IssueKeyInScope(m["key"]) {
			return deny(end + " is out of scope or has no issue key")
		}
	}
	return 0, nil, nil
}

// shapeResponse applies allow_fields response filtering, but ONLY to successful
// responses (status < 400). Error bodies pass through unshaped so the upstream
// error detail survives — otherwise allow_fields strips a rejected write (e.g. an
// invalid Jira transition, HTTP 400) down to an empty envelope that looks
// identical to a success. Non-JSON bodies (e.g. an empty 204) also pass through.
// A top-level array (e.g. a GitLab list endpoint) is shaped element by element.
func shapeResponse(status int, body []byte, allowFields []string) []byte {
	if len(allowFields) == 0 || status >= 400 {
		return body
	}
	// UseNumber keeps integers above 2^53 (e.g. postgres bigint ids) exact; the
	// shaper copies values as they are. Trailing data after the value makes the
	// body non-JSON, as json.Unmarshal would refuse it.
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var jsonData interface{}
	if err := dec.Decode(&jsonData); err != nil {
		return body
	}
	if _, err := dec.Token(); err != io.EOF {
		return body
	}
	shaper := redact.NewResponseShaper(allowFields)
	var filtered interface{}
	switch v := jsonData.(type) {
	case map[string]interface{}:
		filtered = shaper.Shape(v)
	case []interface{}:
		items := make([]interface{}, 0, len(v))
		for _, item := range v {
			if m, ok := item.(map[string]interface{}); ok {
				items = append(items, shaper.Shape(m))
			}
		}
		filtered = items
	default:
		return body
	}
	if filteredBody, err := json.Marshal(filtered); err == nil {
		return filteredBody
	}
	return body
}

// executeMcpConnector fronts a remote MCP server (JSON-RPC 2.0 over Streamable HTTP,
// e.g. the Atlassian Rovo MCP server). The credential stays isolated in egw: it is
// resolved from Credential Manager and injected into the Authorization header here,
// never handed to the agent. Because MCP is stateful, each op call runs the full
// handshake: initialize -> capture Mcp-Session-Id -> notifications/initialized ->
// tools/list or tools/call. Responses may be JSON or SSE (text/event-stream).
//
// The op's `path` selects the action: "tools/list" lists tools; anything else is the
// tool name for tools/call (or the caller supplies a `tool` param). Arguments come
// from `body_template` (rendered) or an `arguments` param (raw JSON).
func (s *Server) executeMcpConnector(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (int, []byte, error) {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return 0, nil, fmt.Errorf("site %s not found in workspace", op.Site)
	}

	_, env, err := resolveEnv(site, op.Site, params)
	if err != nil {
		return 0, nil, err
	}
	endpoint := env.BaseURL
	if endpoint == "" || endpoint == "-" {
		return 0, nil, fmt.Errorf("no base_url configured for MCP site %s", op.Site)
	}

	authHeader, err := resolveMcpAuthHeader(env, workspace)
	if err != nil {
		return 0, nil, err
	}

	headers := map[string]string{
		"Accept":       "application/json, text/event-stream",
		"Content-Type": "application/json",
	}
	if authHeader != "" {
		headers["Authorization"] = authHeader
	}

	// The tools/list or tools/call body is built and checked before anything goes
	// upstream: invalid arguments JSON is refused here instead of reaching the MCP
	// server as a tools/call with params null after the handshake (EG0076).
	var rpcBody []byte
	if op.Path == "tools/list" {
		rpcBody = []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	} else {
		toolName := op.Path
		if toolName == "" {
			toolName, _ = params["tool"].(string)
		}
		if toolName == "" {
			return 0, nil, fmt.Errorf("mcp op %s: no tool name (set op path or a 'tool' param)", op.ID)
		}
		var argsRaw json.RawMessage
		if op.BodyTemplate != "" {
			b, berr := s.buildBody(op.BodyTemplate, params)
			if berr != nil {
				return 0, nil, fmt.Errorf("building mcp arguments: %w", berr)
			}
			argsRaw = json.RawMessage(b)
		} else if a, ok := params["arguments"].(string); ok && a != "" {
			argsRaw = json.RawMessage(a)
		} else {
			argsRaw = json.RawMessage("{}")
		}
		if !json.Valid(argsRaw) {
			return 0, nil, fmt.Errorf("mcp op %s: invalid arguments JSON", op.ID)
		}
		var merr error
		rpcBody, merr = json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0", "id": 2, "method": "tools/call",
			"params": map[string]interface{}{"name": toolName, "arguments": argsRaw},
		})
		if merr != nil {
			return 0, nil, fmt.Errorf("mcp op %s: building tools/call: %w", op.ID, merr)
		}
	}

	// 1. initialize — capture the session id.
	initBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"egw","version":"1.0"}}}`)
	initResp, err := s.httpClient.Execute(context.Background(), &connectors.Request{Method: "POST", Path: endpoint, Headers: headers, Body: initBody})
	if err != nil {
		return 0, nil, fmt.Errorf("mcp initialize failed: %w", err)
	}
	if initResp.StatusCode >= 400 {
		return initResp.StatusCode, nil, fmt.Errorf("mcp initialize HTTP %d: %s", initResp.StatusCode, string(initResp.Body[:min(300, len(initResp.Body))]))
	}
	sessionID := headerLookup(initResp.Headers, "Mcp-Session-Id")

	sessHeaders := map[string]string{}
	for k, v := range headers {
		sessHeaders[k] = v
	}
	if sessionID != "" {
		sessHeaders["Mcp-Session-Id"] = sessionID
	}

	// 2. notifications/initialized (best-effort; server returns 202/no content).
	_, _ = s.httpClient.Execute(context.Background(), &connectors.Request{Method: "POST", Path: endpoint, Headers: sessHeaders, Body: []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)})

	// 3. tools/list or tools/call (body built above).
	callResp, err := s.httpClient.Execute(context.Background(), &connectors.Request{Method: "POST", Path: endpoint, Headers: sessHeaders, Body: rpcBody})
	if err != nil {
		return 0, nil, fmt.Errorf("mcp call failed: %w", err)
	}

	result, rpcErrMsg, perr := parseJSONRPCResult(headerLookup(callResp.Headers, "Content-Type"), callResp.Body)
	if perr != nil {
		return callResp.StatusCode, nil, fmt.Errorf("parsing mcp response (HTTP %d): %w; body: %s", callResp.StatusCode, perr, string(callResp.Body[:min(300, len(callResp.Body))]))
	}
	if rpcErrMsg != "" {
		return callResp.StatusCode, nil, fmt.Errorf("mcp error: %s", rpcErrMsg)
	}

	// allow_fields is applied by connectorDispatch.exec (shape entry, EG0051).
	return callResp.StatusCode, []byte(result), nil
}

// resolveMcpAuthHeader builds the Authorization header for an MCP site from the
// site's configured credential (never exposed to the agent). Supports Atlassian's
// API-token auth: personal token via Basic base64(email:token), or service-account
// key via Bearer.
func resolveMcpAuthHeader(env *config.Environment, workspace string) (string, error) {
	switch env.Auth.Type {
	case "basic":
		wsName, secretName := parseSecretRef(env.SecretRef)
		secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace)
		if err != nil {
			return "", fmt.Errorf("resolving mcp secret: %w", err)
		}
		return "Basic " + base64Auth(env.User, string(secret)), nil
	case "bearer":
		wsName, secretName := parseSecretRef(env.SecretRef)
		secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace)
		if err != nil {
			return "", fmt.Errorf("resolving mcp secret: %w", err)
		}
		return "Bearer " + strings.TrimSpace(string(secret)), nil
	}
	return "", nil
}

func headerLookup(h map[string]string, key string) string {
	if v, ok := h[key]; ok {
		return v
	}
	for k, v := range h {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

// parseJSONRPCResult extracts the JSON-RPC `result` (and any error message) from an
// MCP response body, handling both application/json and text/event-stream (SSE).
func parseJSONRPCResult(contentType string, body []byte) (json.RawMessage, string, error) {
	payload := body
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		var parts []string
		for _, line := range strings.Split(string(body), "\n") {
			line = strings.TrimRight(line, "\r")
			if strings.HasPrefix(line, "data:") {
				parts = append(parts, strings.TrimSpace(line[len("data:"):]))
			}
		}
		payload = []byte(strings.Join(parts, ""))
	}
	var rpc struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &rpc); err != nil {
		return nil, "", err
	}
	if rpc.Error != nil {
		return nil, rpc.Error.Message, nil
	}
	return rpc.Result, "", nil
}

func (s *Server) executePostgresConnector(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (int, []byte, error) {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return 0, nil, fmt.Errorf("site %s not found", op.Site)
	}

	envName, _ := params["env"].(string)
	env, ok := site.Environments[envName]
	if !ok {
		return 0, nil, fmt.Errorf("environment %s not found", envName)
	}

	dbName, _ := params["db"].(string)

	db, ok := env.Databases[dbName]
	if !ok {
		return 0, nil, fmt.Errorf("database %s not found in env %s", dbName, envName)
	}

	host := env.Host
	port := env.Port
	if env.ProxyHost != "" {
		host = env.ProxyHost
	}
	if env.ProxyPort != 0 {
		port = env.ProxyPort
	}

	// Dispatch on the action suffix (postgres.query, pg.query, warehouse.query …),
	// not the full op ID — the op is already routed here by op.Connector, so a DB
	// site named anything other than "postgres" must still work.
	action := op.ID
	if i := strings.LastIndex(op.ID, "."); i >= 0 {
		action = op.ID[i+1:]
	}

	// postgres.exec (EG0081): its SQL check runs before the secret is resolved.
	if policy.IsPostgresExec(op) {
		return executePostgresExec(ws, params, workspace, env, db, host, port)
	}

	// postgres.schema's allow-list check needs no connection, so a refused
	// table never reaches the database.
	var describeSchema, describeTable string
	if action == "schema" {
		describeTable, _ = params["table"].(string)
		if describeTable == "" {
			return 0, nil, fmt.Errorf("table parameter required")
		}
		schemaParam, _ := params["schema"].(string)
		var err error
		if describeSchema, err = pgDescribeSchema(ws.Policy.PgReadTables(), db.Schema, schemaParam, describeTable); err != nil {
			return 0, nil, err
		}
	}

	wsName, secretName := parseSecretRef(env.SecretRef)
	secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace)
	if err != nil {
		return 0, nil, fmt.Errorf("resolving secret: %w", err)
	}

	// One connection per request: a single shared connector was overwritten by
	// concurrent requests, letting one tenant's query run on another tenant's
	// connection.
	pgConn := postgres.NewConnector()
	if err := pgConn.Connect(host, port, env.User, string(secret), db.DB, db.Schema, env.SSLMode); err != nil {
		return 0, nil, fmt.Errorf("connecting to postgres: %w", err)
	}
	defer pgConn.Close()

	var result *postgres.QueryResult
	switch action {
	case "query":
		sqlQuery, _ := params["sql"].(string)
		if sqlQuery == "" {
			return 0, nil, fmt.Errorf("sql parameter required")
		}
		// Restrict agent-supplied SQL to the workspace's allowed tables (if set).
		pgConn.SetAllowedTables(ws.Policy.PgReadTables())
		result, err = pgConn.ExecuteQuery(context.Background(), sqlQuery)
	case "tables":
		// The internal catalog query is not agent SQL, so it runs unscoped; its
		// result is filtered to the allow-list instead.
		schemaParam, _ := params["schema"].(string)
		result, err = pgListTables(func(q string) (*postgres.QueryResult, error) {
			return pgConn.ExecuteQuery(context.Background(), q)
		}, ws.Policy.PgReadTables(), db.Schema, schemaParam)
	case "schema":
		// Table and schema were checked against pg_allowed_tables before Connect.
		result, err = pgConn.ExecuteQuery(context.Background(), describeColumnsSQL(describeSchema, describeTable))
	default:
		return 0, nil, fmt.Errorf("unknown postgres operation: %s", op.ID)
	}
	if err != nil {
		return 0, nil, fmt.Errorf("query failed: %w", err)
	}

	output := map[string]interface{}{
		"columns": result.Columns,
		"rows":    result.Rows,
		"count":   result.Count,
	}
	body, _ := json.Marshal(output)
	return 200, body, nil
}

// queryService runs `sc query <name>` for the local-service STATUS method; a
// variable so tests can stub the Windows service query.
var queryService = func(name string) ([]byte, error) {
	return exec.CommandContext(context.Background(), "sc", "query", name).Output()
}

func (s *Server) executeLocalServiceConnector(ws *config.Workspace, op *policy.Operation, params map[string]interface{}) ([]byte, error) {
	switch op.Method {
	case "STATUS":
		tunnelName, _ := params["tunnel"].(string)
		if tunnelName == "" {
			tunnelName = "vpn1"
		}
		tunCfg := s.cfg().GetTunnel(tunnelName)
		if tunCfg == nil {
			return nil, fmt.Errorf("tunnel %s not configured", tunnelName)
		}
		if _, ok := ws.Sites[op.Site]; !ok {
			return nil, fmt.Errorf("site %s not found", op.Site)
		}
		svcName := fmt.Sprintf("WireGuardTunnel$%s", tunCfg.Tunnel)
		output, err := queryService(svcName)
		if err != nil {
			return nil, fmt.Errorf("service query failed: %v", err)
		}
		running := strings.Contains(string(output), "RUNNING")
		return json.Marshal(map[string]interface{}{
			"tunnel":    tunnelName,
			"type":      tunCfg.Type,
			"connected": running,
			"details":   fmt.Sprintf("WireGuardTunnel$%s status: %s", tunCfg.Tunnel, string(output)),
		})
	case "TEST":
		host, _ := params["host"].(string)
		// An int param arrives as the JSON number the handler decoded (float64);
		// a numeric string is still accepted.
		var port int
		switch v := params["port"].(type) {
		case float64:
			port = int(v)
		case string:
			port, _ = strconv.Atoi(v)
		}
		if host == "" || port == 0 {
			return nil, fmt.Errorf("host and port required")
		}
		target := net.JoinHostPort(host, strconv.Itoa(port))
		conn, err := net.DialTimeout("tcp", target, 5*time.Second)
		if err != nil {
			return json.Marshal(map[string]interface{}{
				"host":      host,
				"port":      port,
				"reachable": false,
				"error":     err.Error(),
			})
		}
		conn.Close()
		return json.Marshal(map[string]interface{}{
			"host":      host,
			"port":      port,
			"reachable": true,
		})
	default:
		return nil, fmt.Errorf("unknown local-service method: %s", op.Method)
	}
}

func base64Auth(username, password string) string {
	auth := username + ":" + password
	enc := base64.StdEncoding.EncodeToString([]byte(auth))
	// The encoded user:secret pair is itself a credential (the Basic header value);
	// taint it so an upstream that echoes the header back is redacted.
	secrets.GetTaintRegistry().Taint([]byte(enc))
	return enc
}

func parseSecretRef(ref string) (workspace, name string) {
	if len(ref) < 9 || ref[:9] != "secret://" {
		return "", ref
	}
	rest := ref[9:]
	slashIdx := strings.Index(rest, "/")
	if slashIdx == -1 {
		return "", rest
	}
	return rest[:slashIdx], rest[slashIdx+1:]
}

// refreshOutcome is what a caller of refreshOAuthToken does next.
type refreshOutcome int

const (
	refreshFailed  refreshOutcome = iota // the refresh failed (and started a cooldown): no retry; the zero value
	refreshCooling                       // inside the cooldown window: no token call, no retry
	refreshRetry                         // refreshed, or another call already did: retry with the stored token
	refreshConsent                       // client-JSON env with no usable refresh token: ask the owner (EG0097 D3)
)

// acquireAccessToken gets an access token for an oauth env whose access secret is
// missing or empty (EG0097 D4): a pending consent hands back its URL; a refresh
// token is spent; a client-JSON env without one starts a consent. It returns ""
// with no error when the env has neither (the call goes on without a bearer, as
// before EG0097).
func (s *Server) acquireAccessToken(env *config.Environment, workspace, site, envName string) (string, error) {
	jsonEnv := env.OAuth.ClientJSONRef != ""
	if jsonEnv {
		if cerr := s.consents.pendingErr(cooldownKey(workspace, env)); cerr != nil {
			return "", cerr
		}
	}
	refWs, refName := parseSecretRef(env.OAuth.RefreshSecretRef)
	if env.OAuth.RefreshSecretRef == "" {
		if jsonEnv {
			return "", s.startConsent(env, workspace, site, envName)
		}
		return "", nil
	}
	if _, err := secrets.ResolveWithWorkspaceCheck(refWs, refName, workspace); err != nil {
		if jsonEnv && !isCrossTenant(err) {
			return "", s.startConsent(env, workspace, site, envName)
		}
		return "", nil
	}
	switch s.refreshOAuthToken(env, workspace, "").outcome {
	case refreshRetry:
		wsName, secretName := parseSecretRef(env.SecretRef)
		secret, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace)
		if err != nil {
			return "", fmt.Errorf("oauth: access token refreshed but not readable: %w", err)
		}
		return strings.TrimSpace(string(secret)), nil
	case refreshConsent:
		return "", s.startConsent(env, workspace, site, envName)
	default:
		return "", errors.New("oauth: no access token and refresh failed")
	}
}

// refreshResult carries the cooldown generation read when the refresh began; a
// caller whose retry is still rejected hands it back to oauthCooldown.start
// (gen is used only with refreshRetry).
type refreshResult struct {
	outcome refreshOutcome
	gen     uint64
}

// refreshOAuthToken gets a new access token for env and stores it; usedToken is
// the access token the rejected call presented. Its outcome tells the caller
// whether to retry once with the stored token (EG0044).
func (s *Server) refreshOAuthToken(env *config.Environment, workspace, usedToken string) refreshResult {
	// Serialize refreshes so two concurrent 401s don't each spend (and race on
	// storing) a rotating refresh token.
	if hook := s.oauthLockHook.Load(); hook != nil {
		(*hook)()
	}
	s.oauthRefreshMu.Lock()
	defer s.oauthRefreshMu.Unlock()
	// Read after the lock: a call that waited across an admin clear uses the new
	// generation (and sees the new token below).
	gen := s.oauthCooldown.generation()
	key := cooldownKey(workspace, env)

	// A concurrent rejection may have refreshed while this call waited for the
	// lock: when the stored token is no longer the one the call used, retry with
	// it instead of refreshing again (EG0045). Set forgets the cached key, so this
	// read sees the other refresh's token. A failed read refreshes as before.
	// Checked before the cooldown, so a token fixed meanwhile is used at once.
	wsName, secretName := parseSecretRef(env.SecretRef)
	if stored, err := secrets.ResolveWithWorkspaceCheck(wsName, secretName, workspace); err == nil &&
		strings.TrimSpace(string(stored)) != strings.TrimSpace(usedToken) {
		s.logger.Info().Str("secret_ref", env.SecretRef).Msg("OAuth access token already refreshed; retrying without a refresh")
		return refreshResult{refreshRetry, gen}
	}

	jsonEnv := env.OAuth.ClientJSONRef != ""
	refWs, refName := parseSecretRef(env.OAuth.RefreshSecretRef)
	refreshToken, refErr := secrets.ResolveWithWorkspaceCheck(refWs, refName, workspace)
	// A client-JSON env with no refresh token needs the owner, whatever the
	// cooldown says (EG0097 D3): checked before it, so a cooldown never hides a consent.
	if refErr != nil && jsonEnv && !isCrossTenant(refErr) {
		s.logger.Info().Str("secret_ref", env.SecretRef).Msg("OAuth refresh token missing; owner consent needed")
		return refreshResult{refreshConsent, gen}
	}

	if s.oauthCooldown.cooling(key) {
		s.logger.Info().Str("secret_ref", env.SecretRef).Msg("OAuth token refresh skipped (cooldown)")
		return refreshResult{refreshCooling, gen}
	}
	// Every failure below starts the cooldown, so a dead refresh token is not
	// presented to the token endpoint on every rejected call.
	fail := func() refreshResult {
		s.oauthCooldown.start(key, gen, cooldownWindow(env))
		return refreshResult{refreshFailed, gen}
	}

	if refErr != nil {
		s.logger.Error().Err(refErr).Msg("failed to resolve OAuth refresh token")
		return fail()
	}
	if !sameWorkspaceRef(env.SecretRef, workspace) {
		s.logger.Error().Str("secret_ref", env.SecretRef).Msg("OAuth access token ref is outside the workspace; not refreshing")
		return fail()
	}
	creds, err := s.oauthClientCreds(env, workspace)
	if err != nil {
		s.logger.Error().Err(err).Str("secret_ref", env.SecretRef).Msg("OAuth client credentials unusable")
		return fail()
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", strings.TrimSpace(string(refreshToken)))
	form.Set("client_id", creds.ClientID)
	if creds.ClientSecret != "" {
		form.Set("client_secret", creds.ClientSecret)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		s.logger.Error().Err(err).Msg("building OAuth token refresh request")
		return fail()
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	oauthClient := &http.Client{Timeout: 30 * time.Second}
	tokenResp, err := oauthClient.Do(tokenReq)
	if err != nil {
		s.logger.Error().Err(err).Str("token_url", creds.TokenURL).Msg("OAuth token refresh request failed")
		return fail()
	}
	defer tokenResp.Body.Close()
	if tokenResp.StatusCode != http.StatusOK {
		// Only the status and the OAuth error code: the body may echo secrets (EG0097 D3).
		var oe struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(tokenResp.Body, 1<<16)).Decode(&oe)
		s.logger.Error().Int("status", tokenResp.StatusCode).Str("error", oe.Error).Msg("OAuth token refresh returned non-200")
		if jsonEnv && oe.Error == "invalid_grant" {
			return refreshResult{refreshConsent, gen}
		}
		return fail()
	}
	var tokenData struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(tokenResp.Body).Decode(&tokenData); err != nil {
		s.logger.Error().Err(err).Msg("failed to decode OAuth token response")
		return fail()
	}
	if tokenData.AccessToken == "" {
		s.logger.Error().Msg("OAuth token response missing access_token")
		return fail()
	}
	resolver := secrets.GetResolver()
	if err := resolver.Set(wsName, secretName, []byte(strings.TrimSpace(tokenData.AccessToken))); err != nil {
		s.logger.Error().Err(err).Msg("failed to store refreshed OAuth access token")
		return fail()
	}
	// Persist a rotated refresh token (Atlassian 3LO, Google offline invalidate the
	// old one on use) so the next refresh doesn't present a dead token and wedge.
	if rt := strings.TrimSpace(tokenData.RefreshToken); rt != "" && env.OAuth.RefreshSecretRef != "" && sameWorkspaceRef(env.OAuth.RefreshSecretRef, workspace) {
		if err := resolver.Set(refWs, refName, []byte(rt)); err != nil {
			s.logger.Error().Err(err).Msg("failed to store rotated OAuth refresh token")
		}
	}
	resolver.FlushCache()
	s.logger.Info().Str("secret_ref", env.SecretRef).Msg("OAuth access token refreshed and stored")
	return refreshResult{refreshRetry, gen}
}

func (s *Server) buildBody(template string, params map[string]interface{}) ([]byte, error) {
	now := time.Now().UTC().Format("20060102150405")
	// One pass over the template only: substituted values are never rescanned, so
	// "{{" or "{{other}}" inside an agent's value stays literal text.
	result := bodyPlaceholder.ReplaceAllStringFunc(template, func(m string) string {
		key := m[2 : len(m)-2]
		if key == "now" {
			return now
		}
		if val, ok := params[key]; ok {
			return formatParamValue(val)
		}
		return ""
	})
	return []byte(result), nil
}

var bodyPlaceholder = regexp.MustCompile(`\{\{[A-Za-z0-9_]+\}\}`)

var multipartQuote = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// buildMultipart renders a multipart/form-data body with one file part whose
// bytes arrive base64-encoded in a param, so an agent can upload a file without
// the gateway (running as LocalSystem) ever reading a path from disk.
func buildMultipart(spec *policy.MultipartSpec, params map[string]interface{}) ([]byte, string, error) {
	filename, _ := params[spec.FilenameParam].(string)
	encoded, _ := params[spec.ContentParam].(string)
	if filename == "" || encoded == "" {
		return nil, "", fmt.Errorf("%s and %s are required", spec.FilenameParam, spec.ContentParam)
	}
	if strings.IndexFunc(filename, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return nil, "", fmt.Errorf("%s contains control characters", spec.FilenameParam)
	}
	content, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "", fmt.Errorf("%s is not valid base64: %w", spec.ContentParam, err)
	}
	contentType := mime.TypeByExtension(filepath.Ext(filename))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, multipartQuote.Replace(spec.Field), multipartQuote.Replace(filename)))
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return nil, "", fmt.Errorf("creating file part: %w", err)
	}
	if _, err := part.Write(content); err != nil {
		return nil, "", fmt.Errorf("writing file part: %w", err)
	}
	if err := mw.Close(); err != nil {
		return nil, "", fmt.Errorf("closing multipart body: %w", err)
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

// formatParamValue renders a param value as a string for template
// substitution. JSON unmarshalling turns every number into a float64, so an
// integer-valued field like 12345678 would render as "1.2345678e+07" under the
// default %v (%g) formatting and break int fields upstream. Integral floats are
// therefore formatted as plain integers, and non-integral floats use 'f'
// formatting to avoid scientific notation entirely.
func formatParamValue(val interface{}) string {
	switch v := val.(type) {
	case string:
		escaped, _ := json.Marshal(v)
		return string(escaped[1 : len(escaped)-1])
	case map[string]interface{}, []interface{}:
		raw, _ := json.Marshal(v)
		return string(raw)
	case float64:
		if isIntegral(v) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		f := float64(v)
		if isIntegral(f) {
			return strconv.FormatInt(int64(f), 10)
		}
		return strconv.FormatFloat(f, 'f', -1, 32)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// isIntegral reports whether f is a finite whole number that fits in an int64,
// so it can be formatted as a plain integer without overflow.
func isIntegral(f float64) bool {
	return f == math.Trunc(f) && !math.IsInf(f, 0) &&
		f >= math.MinInt64 && f <= math.MaxInt64
}

// writeUnknownOp answers a request for an operation id the registry does not
// have: 404, not the 403 of a denial, naming the closest operations this agent
// may call in the workspace (never any outside its grants). The miss is audited
// like any other deny.
func (s *Server) writeUnknownOp(w http.ResponseWriter, agent *config.Agent, agentID, workspace, opID string) {
	requestID := uuid.New().String()
	s.auditLog.LogDeny(requestID, agentID, workspace, opID, "operation", "operation not found")

	body := map[string]interface{}{
		"error":  "not_found",
		"detail": "operation not found",
		"op":     opID,
	}
	if best := s.closestAllowedOps(agent, workspace, opID); len(best) > 0 {
		body["did_you_mean"] = best
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", requestID)
	w.WriteHeader(http.StatusNotFound)
	json.NewEncoder(w).Encode(body)
}

// closestAllowedOps returns up to three registered operations the agent is
// granted in the workspace whose edit distance to opID is within half of the
// longer id's length, best first: smaller distance, then closer length, then
// name. It returns nil when none qualifies or opID is over 128 characters.
func (s *Server) closestAllowedOps(agent *config.Agent, workspace, opID string) []string {
	if len(opID) > 128 {
		return nil
	}
	type scored struct {
		id         string
		dist, diff int
	}
	var found []scored
	seen := map[string]bool{}
	for _, grant := range agent.Grants {
		if grant.Workspace != workspace {
			continue
		}
		role := s.cfg().GetRole(grant.Role)
		if role == nil {
			continue
		}
		for _, cand := range role.Operations {
			if seen[cand] {
				continue
			}
			seen[cand] = true
			if _, ok := s.registry().Get(cand); !ok {
				continue
			}
			longer := max(len(opID), len(cand))
			diff := absInt(len(cand) - len(opID))
			if diff > longer/2 {
				continue
			}
			d := editDistance(opID, cand)
			if d > longer/2 {
				continue
			}
			found = append(found, scored{cand, d, diff})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.dist != b.dist {
			return a.dist < b.dist
		}
		if a.diff != b.diff {
			return a.diff < b.diff
		}
		return a.id < b.id
	})
	if len(found) > 3 {
		found = found[:3]
	}
	var out []string
	for _, f := range found {
		out = append(out, f.id)
	}
	return out
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// editDistance is the Levenshtein distance between a and b.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

func (s *Server) writeDeny(w http.ResponseWriter, r *http.Request, agentID, workspace, opID, rule, detail string) {
	s.writeDenyFields(w, r, agentID, workspace, opID, rule, detail, nil)
}

// writeDenyFields is writeDeny with extra response fields (EG0097: consent_url);
// the audit row gets the rule and detail only.
func (s *Server) writeDenyFields(w http.ResponseWriter, r *http.Request, agentID, workspace, opID, rule, detail string, extra map[string]interface{}) {
	requestID := uuid.New().String()
	s.auditLog.LogDeny(requestID, agentID, workspace, opID, rule, detail)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", requestID)
	w.WriteHeader(http.StatusForbidden)
	body := map[string]interface{}{
		"error":  "denied",
		"rule":   rule,
		"detail": detail,
	}
	for k, v := range extra {
		body[k] = v
	}
	json.NewEncoder(w).Encode(body)
}

func (s *Server) handleHelp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	wsName := r.URL.Query().Get("workspace")

	out := []string{
		"=== external_gateway ===",
		"",
		"Endpoints:",
		"  GET /healthz                        liveness check",
		"  GET /help[?workspace=<name>]        this page",
		"  GET /whoami                         your identity + grants",
		"  GET /capabilities?workspace=<name>  operation schemas, credential status",
		"  POST /v1/workspaces/<w>/op/<id>     execute operation",
		"  POST /v1/workspaces/<w>/op/<id>?dry_run=true  validate only",
		"  POST /feedback                      report bug / feature / todo (needs token)",
		"",
		"Auth:",
		"  Authorization: Bearer <token>",
		"  Get your token from the operator.",
		"",
	}

	// Workspace detail (sites, envs, DB keys, tunnels, ops) needs a valid token and
	// a grant in that workspace. Only the static banner above is public, and only
	// when no token is sent and no workspace is asked for: it names no workspace.
	var agent *config.Agent
	if r.Header.Get("Authorization") != "" || wsName != "" {
		tokenSHA := s.authenticate(r)
		if tokenSHA == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		agent = s.cfg().GetAgentByTokenSHA(tokenSHA)
		if agent == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	switch {
	case agent == nil:
		out = append(out, "Authenticate to see your workspaces: GET /help with the Authorization header.")
	case wsName != "":
		// Unknown and not-granted workspaces answer alike, so names are not probed.
		ws := s.cfg().GetWorkspace(wsName)
		if ws == nil || !agentHasWorkspace(agent, wsName) {
			http.Error(w, "workspace not accessible", http.StatusForbidden)
			return
		}
		out = append(out, s.workspaceHelp(agent, wsName, ws)...)
	default:
		seen := make(map[string]bool)
		for _, g := range agent.Grants {
			if !seen[g.Workspace] {
				seen[g.Workspace] = true
				if ws := s.cfg().GetWorkspace(g.Workspace); ws != nil {
					out = append(out, s.workspaceHelp(agent, g.Workspace, ws)...)
				}
			}
		}
	}

	w.Write([]byte(strings.Join(out, "\r\n")))
}

func (s *Server) workspaceHelp(agent *config.Agent, name string, ws *config.Workspace) []string {
	var out []string

	out = append(out, fmt.Sprintf("Workspace: %s", name))
	if ws.Description != "" {
		out = append(out, fmt.Sprintf("  %s", ws.Description))
	}
	out = append(out, "")

	// Sites and environments
	out = append(out, "Services:")
	for siteType, site := range ws.Sites {
		var envs []string
		for envName := range site.Environments {
			envs = append(envs, envName)
		}
		out = append(out, fmt.Sprintf("  %s: %s", siteType, strings.Join(envs, ", ")))
	}
	out = append(out, "")

	// PostgreSQL connectable databases per environment
	if site, ok := ws.Sites["postgres"]; ok {
		out = append(out, "PostgreSQL databases:")
		for envName, env := range site.Environments {
			var dbs []string
			for key := range env.Databases {
				dbs = append(dbs, key)
			}
			sort.Strings(dbs)
			out = append(out, fmt.Sprintf("  %s: %s", envName, strings.Join(dbs, ", ")))
		}
		out = append(out, "")
	}

	// Tunnels required by this workspace's environments
	tunnelRefs := make(map[string]bool)
	for _, site := range ws.Sites {
		for _, env := range site.Environments {
			if env.RequiresTunnel != "" {
				tunnelRefs[env.RequiresTunnel] = true
			}
		}
	}
	if len(tunnelRefs) > 0 {
		out = append(out, "Required tunnels:")
		for t := range tunnelRefs {
			if tun, ok := s.cfg().Tunnels[t]; ok {
				out = append(out, fmt.Sprintf("  %s (%s)", t, tun.Type))
			}
		}
		out = append(out, "")
	}

	// Operations available for this workspace
	out = append(out, "Operations:")
	wsOps := s.grantedOperations(agent, name, ws)
	opIDs := make([]string, 0, len(wsOps))
	for id := range wsOps {
		opIDs = append(opIDs, id)
	}
	sort.Strings(opIDs)
	for _, id := range opIDs {
		op := wsOps[id]
		required := ""
		if len(op.Params) > 0 {
			var req []string
			for n, p := range op.Params {
				if p.Required {
					req = append(req, n)
				}
			}
			if len(req) > 0 {
				required = "  params: " + strings.Join(req, ", ")
			}
		}
		method := op.Method
		if method == "" {
			method = "POST"
		}
		envHint := ""
		if op.Site != "" {
			if site, ok := ws.Sites[op.Site]; ok {
				var envNames []string
				for e := range site.Environments {
					envNames = append(envNames, e)
				}
				if len(envNames) > 0 {
					envHint = "  env: " + strings.Join(envNames, "|")
				}
			}
		}
		out = append(out, fmt.Sprintf("  %s", id))
		if required != "" {
			out = append(out, fmt.Sprintf("    %s", required))
		}
		if envHint != "" {
			out = append(out, fmt.Sprintf("    %s", envHint))
		}
		if method != "POST" {
			out = append(out, fmt.Sprintf("    method: %s", method))
		}
		if op.Path != "" {
			out = append(out, fmt.Sprintf("    path: %s", op.Path))
		}
		if len(op.Response.AllowFields) > 0 {
			example := buildExampleResponse(id, op.Response.AllowFields)
			out = append(out, fmt.Sprintf("    example response: %s", example))
		}
	}
	out = append(out, "")

	// Usage examples per site type
	out = append(out, "Examples:")
	for siteType := range ws.Sites {
		switch siteType {
		case "jira":
			out = append(out, fmt.Sprintf("  %s.jira.search  POST {\"jql\":\"project=MD\",\"env\":\"prod\"}", name))
			out = append(out, fmt.Sprintf("  %s.jira.issue   POST {\"key\":\"MD-123\",\"env\":\"prod\"}", name))
		case "bitbucket":
			out = append(out, fmt.Sprintf("  %s.bitbucket.pr  POST {\"repo\":\"my-repo\",\"pr_id\":1}", name))
		case "gitlab":
			out = append(out, fmt.Sprintf("  %s.gitlab.mr    POST {\"project_id\":\"group/repo\",\"mr_iid\":1}", name))
			out = append(out, fmt.Sprintf("  %s.gitlab.projects POST {\"search\":\"name\"}  (lists visible projects)", name))
		case "postgres":
			out = append(out, fmt.Sprintf("  %s.postgres.query  POST {\"env\":\"dev\",\"db\":\"mydb\",\"sql\":\"SELECT 1\"}", name))
			out = append(out, fmt.Sprintf("  %s.postgres.tables POST {\"env\":\"dev\",\"db\":\"mydb\"}", name))
		case "kibana":
			out = append(out, fmt.Sprintf("  %s.kibana.search POST {\"env\":\"dev\",\"query\":\"...\"}", name))
			out = append(out, fmt.Sprintf("  %s.kibana.login  POST {\"env\":\"dev\",\"password\":\"...\"}", name))
		case "clockify":
			out = append(out, fmt.Sprintf("  %s.clockify.entries POST {\"env\":\"prod\"}", name))
		}
	}
	out = append(out, "")

	return out
}

func buildExampleResponse(opID string, allowFields []string) string {
	root := make(map[string]interface{})
	parts := strings.SplitN(opID, ".", 2)
	site := ""
	if len(parts) > 0 {
		site = parts[0]
	}

	for _, field := range allowFields {
		root = setExampleValue(root, field, site)
	}
	b, _ := json.Marshal(root)
	return string(b)
}

func setExampleValue(root map[string]interface{}, field string, site string) map[string]interface{} {
	// Fields starting with @ are single keys (e.g. @microsoft.graph.downloadUrl),
	// not dot-separated paths.
	if strings.HasPrefix(field, "@") {
		root[field] = exampleFieldValue(site, field)
		return root
	}
	return root
}

func exampleFieldValue(site, field string) string {
	switch field {
	case "id", "uuid", "uid", "number", "key":
		return "..."
	case "name", "title", "summary", "description", "body", "text", "subject", "displayName":
		return "..."
	case "status", "state":
		return "..."
	case "url", "webUrl", "shortUrl", "downloadUrl":
		return "..."
	case "email", "login", "user", "username", "from", "to":
		return "...@..."
	case "created_at", "updated_at", "date", "start", "end", "timestamp", "createdTime", "modifiedTime":
		return "2026-..."
	case "sha", "hash", "content":
		return "..."
	default:
		return "..."
	}
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}

	// Feedback lands in feedback.log and, for todos, in a file LLM agents read
	// later: only a known agent may write, and its id is recorded with the item.
	var agent *config.Agent
	if tokenSHA := s.authenticate(r); tokenSHA != "" {
		agent = s.cfg().GetAgentByTokenSHA(tokenSHA)
	}
	if agent == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	agentID := normalizeTodoText(agent.ID)

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFeedbackBody))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		http.Error(w, "feedback body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if len(body) == 0 {
		http.Error(w, "empty body", http.StatusBadRequest)
		return
	}

	var fb struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &fb); err != nil {
		http.Error(w, fmt.Sprintf("invalid JSON: %v", err), http.StatusBadRequest)
		return
	}

	if fb.Type == "" {
		fb.Type = "feedback"
	}

	// Empty todo text is rejected only when it would be filed; other types log as before.
	todoText := ""
	if fb.Type == "todo" && s.cfg().Feedback.TodoRepo != "" {
		todoText = normalizeTodoText(fb.Text)
		if r := []rune(todoText); len(r) > maxTodoTextLen {
			todoText = strings.TrimSpace(string(r[:maxTodoTextLen]))
		}
		if todoText == "" {
			http.Error(w, "empty text", http.StatusBadRequest)
			return
		}
	}

	entry := fmt.Sprintf("%s | %s | agent=%s | %s\r\n",
		time.Now().UTC().Format(time.RFC3339),
		strings.NewReplacer("\r", " ", "\n", " ").Replace(fb.Type),
		agentID,
		strings.NewReplacer("\r", " ", "\n", " ").Replace(fb.Text),
	)

	f, err := os.OpenFile("feedback.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		http.Error(w, "failed to write feedback", http.StatusInternalServerError)
		return
	}
	f.WriteString(entry)
	f.Close()

	status, todoID := "recorded", ""
	if fbc := s.cfg().Feedback; fb.Type == "todo" && fbc.TodoRepo != "" {
		var err error
		if status, todoID, err = s.recordTodo(context.WithoutCancel(r.Context()), fbc, todoText, agentID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	resp := map[string]string{"status": status}
	if todoID != "" {
		resp["todo"] = todoID
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/admin/")
	parts := strings.SplitN(path, "/", 2)

	if len(parts) == 0 || parts[0] == "" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"endpoints": "POST /admin/secrets, GET /admin/secrets/status?workspace=, POST /admin/reload, POST /admin/diag, GET /admin/metrics, GET /admin/oauth/consents?workspace=",
		})
		return
	}

	switch parts[0] {
	case "secrets":
		if !s.authenticateAdmin(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if len(parts) == 2 && parts[1] == "status" {
			s.handleSecretStatus(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			workspace := r.URL.Query().Get("workspace")
			name := r.URL.Query().Get("name")
			if workspace == "" || name == "" {
				http.Error(w, "workspace and name query params required", http.StatusBadRequest)
				return
			}
			if !secretIDRe.MatchString(workspace) || !secretIDRe.MatchString(name) {
				http.Error(w, "workspace and name may contain only letters, digits, '_' and '-'", http.StatusBadRequest)
				return
			}
			resolver := secrets.GetResolver()
			if err := resolver.Delete(workspace, name); err != nil {
				http.Error(w, fmt.Sprintf("delete failed: %v", err), http.StatusInternalServerError)
				return
			}
			s.creds.clear()
			s.oauthCooldown.clear()
			s.formSessions.Clear()
			s.uonetSessions.Clear()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"status": "deleted"})
			return
		}
		if r.Method != http.MethodPost && r.Method != http.MethodPut {
			http.Error(w, "POST, PUT, or DELETE required", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAdminSecretBody))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "cannot read body", http.StatusBadRequest)
			return
		}
		var req struct {
			Workspace string `json:"workspace"`
			Name      string `json:"name"`
			Value     string `json:"value"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if req.Workspace == "" || req.Name == "" || req.Value == "" {
			http.Error(w, "workspace, name, value required", http.StatusBadRequest)
			return
		}
		if !secretIDRe.MatchString(req.Workspace) || !secretIDRe.MatchString(req.Name) {
			http.Error(w, "workspace and name may contain only letters, digits, '_' and '-'", http.StatusBadRequest)
			return
		}
		resolver := secrets.GetResolver()
		if err := resolver.Set(req.Workspace, req.Name, []byte(req.Value)); err != nil {
			http.Error(w, fmt.Sprintf("failed: %v", err), http.StatusInternalServerError)
			return
		}
		s.creds.clear()
		s.oauthCooldown.clear()
		s.formSessions.Clear()
		s.uonetSessions.Clear()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})

	case "diag":
		if !s.authenticateAdmin(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Workspace string `json:"workspace"`
			Site      string `json:"site"`
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAdminDiagBody))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "cannot read body", http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(body, &req); err != nil || req.Workspace == "" || req.Site == "" {
			http.Error(w, "workspace and site required", http.StatusBadRequest)
			return
		}
		cfg := s.cfg()
		ws, ok := cfg.Workspaces[req.Workspace]
		if !ok {
			http.Error(w, "workspace not found", http.StatusNotFound)
			return
		}
		site, ok := ws.Sites[req.Site]
		if !ok {
			http.Error(w, "site not found", http.StatusNotFound)
			return
		}
		results := map[string]interface{}{}
		for envName, env := range site.Environments {
			resolved := false
			if env.SecretRef != "" {
				wsName, sName := parseSecretRef(env.SecretRef)
				if _, err := secrets.ResolveWithWorkspaceCheck(wsName, sName, req.Workspace); err == nil {
					resolved = true
				}
			}
			envResult := map[string]interface{}{"secret_resolved": resolved}

			if resolved && env.User != "" {
				// Email / IMAP test
				host := env.Host
				if host == "" {
					host = env.ImapHost
				}
				if host != "" {
					if err := s.withEmail(&env, req.Workspace, func(cfg *email.Config) error {
						_, err := s.emailConn.ListMailboxes(cfg)
						return err
					}); err == nil {
						envResult["imap_login"] = "ok"
					} else {
						envResult["imap_login"] = "failed"
						envResult["imap_error"] = err.Error()
					}
				}

				// SMTP test
				smtpHost := env.SmtpHost
				if smtpHost == "" {
					smtpHost = env.Host
				}
				if smtpHost != "" {
					// Just verify SMTP auth, don't actually send
					if err := s.withEmail(&env, req.Workspace, func(cfg *email.Config) error {
						_, err := s.emailConn.VerifySMTP(cfg)
						return err
					}); err == nil {
						envResult["smtp_login"] = "ok"
					} else {
						envResult["smtp_login"] = "failed"
						envResult["smtp_error"] = err.Error()
					}
				}
			}

			if resolved && env.BaseURL != "" {
				headers := map[string]string{"Accept": "application/json"}
				if env.Auth.Type == "bearer" {
					wsName, sName := parseSecretRef(env.SecretRef)
					if secret, err := secrets.ResolveWithWorkspaceCheck(wsName, sName, req.Workspace); err == nil {
						headers["Authorization"] = "Bearer " + strings.TrimSpace(string(secret))
					}
				} else if env.Auth.Type == "basic" {
					wsName, sName := parseSecretRef(env.SecretRef)
					if secret, err := secrets.ResolveWithWorkspaceCheck(wsName, sName, req.Workspace); err == nil {
						headers["Authorization"] = "Basic " + base64Auth(env.User, strings.TrimSpace(string(secret)))
					}
				}
				if len(headers) > 1 {
					resp, err := s.httpClient.Execute(context.Background(), &connectors.Request{
						Method: "GET", Path: env.BaseURL, Headers: headers, Insecure: env.InsecureSkipVerify,
					})
					if err == nil && resp.StatusCode > 0 && resp.StatusCode < 500 {
						envResult["http_auth"] = "ok"
						envResult["http_status"] = resp.StatusCode
					} else {
						envResult["http_auth"] = "failed"
						if err != nil {
							envResult["http_error"] = err.Error()
						} else {
							envResult["http_status"] = resp.StatusCode
						}
					}
				}
			}

			results[envName] = envResult
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(results)

	case "metrics":
		if !s.authenticateAdmin(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET required", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.metrics.Snapshot())

	case "reload":
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		if !s.authenticateAdmin(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		cfg, err := config.Load(s.cfg().ConfigPath)
		if err != nil {
			http.Error(w, fmt.Sprintf("config reload failed: %v", err), http.StatusInternalServerError)
			return
		}
		newReg, err := policy.NewRegistry(s.opsPath)
		if err != nil {
			http.Error(w, fmt.Sprintf("ops reload failed: %v", err), http.StatusInternalServerError)
			return
		}
		if err := CheckConfigOps(cfg, newReg); err != nil {
			http.Error(w, fmt.Sprintf("reload refused: %v", err), http.StatusInternalServerError)
			return
		}
		// Re-attach a tunnel checker built from the freshly-loaded config; without
		// this the reloaded registry has a nil checker and every tunnel-gated op is
		// denied until the process restarts.
		if s.tunnelCheckerFactory != nil {
			newReg.TunnelChecker = s.tunnelCheckerFactory(cfg)
		}
		checksum := computeChecksum(cfg.ConfigPath)
		s.state.Store(&runtimeState{cfg: cfg, reg: newReg})
		s.configChecksum.Store(checksum)
		s.creds.clear()
		s.oauthCooldown.clear()
		s.consents.clear()
		s.formSessions.Clear()
		s.uonetSessions.Clear()
		// Tunnels restart on demand with the new config (EG0109).
		s.appTunnels.Swap(s.newAppTunnels()).Close()
		s.logger.Info().Str("checksum", checksum).Msg("config and ops hot-reloaded")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":          "ok",
			"config_checksum": checksum,
		})

	case "oauth":
		if len(parts) != 2 || parts[1] != "consents" {
			http.Error(w, "unknown admin endpoint", http.StatusNotFound)
			return
		}
		s.handleOAuthConsents(w, r)

	default:
		http.Error(w, "unknown admin endpoint", http.StatusNotFound)
	}
}

// handleOAuthConsents lists a workspace's pending Google consents for the
// desktop prompt (EG0100 D1): admin token, then method, then workspace.
func (s *Server) handleOAuthConsents(w http.ResponseWriter, r *http.Request) {
	if !s.authenticateAdmin(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	workspace := r.URL.Query().Get("workspace")
	if workspace == "" || !secretIDRe.MatchString(workspace) {
		http.Error(w, "workspace query param required: letters, digits, '_' and '-'", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]interface{}{"consents": s.consents.list(workspace)})
}

func (s *Server) authenticate(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	token := auth[7:]

	hash := sha256.Sum256([]byte(token))
	tokenSHA := hex.EncodeToString(hash[:])

	if s.cfg().GetAgentByTokenSHA(tokenSHA) != nil {
		return tokenSHA
	}

	for _, agent := range s.cfg().Agents {
		if agent.TokenSHA == tokenSHA {
			return tokenSHA
		}
	}

	return ""
}

func (s *Server) authenticateAdmin(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	token := strings.TrimPrefix(auth, "Bearer ")
	if token == "" {
		return false
	}
	h := sha256.Sum256([]byte(token))
	got := hex.EncodeToString(h[:])
	// Fail closed: with neither an admin_token_sha256 nor a machine token file, no token matches.
	if adminSHA := s.cfg().AdminTokenSHA; adminSHA != "" && subtle.ConstantTimeCompare([]byte(got), []byte(adminSHA)) == 1 {
		return true
	}
	// Machine token: a file only Administrators and SYSTEM can read, created by the gateway on first start.
	if mt, err := admintoken.Read(); err == nil && mt != "" {
		return subtle.ConstantTimeCompare([]byte(token), []byte(mt)) == 1
	}
	return false
}

func (s *Server) executeEmailConnector(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (int, []byte, error) {
	site, ok := ws.Sites[op.Site]
	if !ok {
		return 0, nil, fmt.Errorf("site %s not found", op.Site)
	}

	_, env, err := resolveEnv(site, op.Site, params)
	if err != nil {
		return 0, nil, err
	}

	var result interface{}

	// Email operations are named <site>.<action> (e.g. gmail.list_mailboxes, hotmail.send).
	// Extract the action part by taking everything after the first dot.
	action := op.ID
	if idx := strings.Index(op.ID, "."); idx != -1 && idx+1 < len(op.ID) {
		action = op.ID[idx+1:]
	}

	switch action {
	case "list_mailboxes":
		var mboxes []map[string]interface{}
		err := s.withEmail(env, workspace, func(cfg *email.Config) (err error) {
			mboxes, err = s.emailConn.ListMailboxes(cfg)
			return err
		})
		if err != nil {
			return 0, nil, err
		}
		mboxes = filterMailboxes(mboxes, ws.Policy.EmailAllowedMailboxes, ws.Policy.EmailDeniedMailboxes)
		result = map[string]interface{}{"mailboxes": mboxes}

	case "search":
		mailbox, _ := params["mailbox"].(string)
		if mailbox == "" {
			mailbox = "INBOX"
		}
		criteria, _ := params["criteria"].(string)
		var text string
		if v, present := params["text"]; present {
			str, ok := v.(string)
			if !ok {
				return 0, nil, fmt.Errorf("text must be a string")
			}
			// Present means validated: text="" is refused, not read as absent.
			if err := email.ValidateSearchText(str); err != nil {
				return 0, nil, err
			}
			text = str
		}
		since, err := parseEmailDate(params, "since")
		if err != nil {
			return 0, nil, err
		}
		before, err := parseEmailDate(params, "before")
		if err != nil {
			return 0, nil, err
		}

		// Deny access to blacklisted mailboxes
		if denyResource(mailbox, ws.Policy.EmailDeniedMailboxes, ws.Policy.EmailAllowedMailboxes) {
			return 0, nil, fmt.Errorf("mailbox %s denied by policy", mailbox)
		}

		var messages []map[string]interface{}
		err = s.withEmail(env, workspace, func(cfg *email.Config) (err error) {
			messages, err = s.emailConn.SearchWith(cfg, mailbox, email.SearchQuery{Criteria: criteria, Text: text, Since: since, Before: before})
			return err
		})
		if err != nil {
			return 0, nil, err
		}
		messages = filterMessagesByFrom(messages, ws.Policy.EmailAllowedSenders, ws.Policy.EmailDeniedSenders)
		result = map[string]interface{}{"messages": messages}

	case "read":
		mailbox, _ := params["mailbox"].(string)
		if mailbox == "" {
			mailbox = "INBOX"
		}
		if denyResource(mailbox, ws.Policy.EmailDeniedMailboxes, ws.Policy.EmailAllowedMailboxes) {
			return 0, nil, fmt.Errorf("mailbox %s denied by policy", mailbox)
		}

		uidFloat, ok := params["uid"].(float64)
		if !ok {
			return 0, nil, fmt.Errorf("uid parameter required")
		}
		var msg map[string]interface{}
		err := s.withEmail(env, workspace, func(cfg *email.Config) (err error) {
			msg, err = s.emailConn.ReadMessage(cfg, mailbox, uint32(uidFloat))
			return err
		})
		if err != nil {
			return 0, nil, err
		}
		if denyMessageByFrom(msg, ws.Policy.EmailAllowedSenders, ws.Policy.EmailDeniedSenders) {
			return 0, nil, fmt.Errorf("message from %v denied by policy", msg["from"])
		}
		result = msg

	case "send":
		to, _ := params["to"].(string)
		subject, _ := params["subject"].(string)
		body, _ := params["body"].(string)
		if to == "" {
			return 0, nil, fmt.Errorf("to parameter required")
		}
		to, err := email.ParseRecipient(to)
		if err != nil {
			return 0, nil, err
		}
		if denyResource(to, ws.Policy.EmailDeniedSenders, ws.Policy.EmailAllowedSenders) {
			return 0, nil, fmt.Errorf("recipient %s denied by policy", to)
		}
		if err := s.withEmail(env, workspace, func(cfg *email.Config) error {
			return s.emailConn.Send(cfg, to, subject, body)
		}); err != nil {
			return 0, nil, err
		}
		result = map[string]string{"status": "sent", "to": to}

	case "move":
		// The op definition names the allowed destinations (the site's trash) and
		// ValidateParams enforces them; without that list nothing would (EG0124).
		if d := op.Params["destination"]; d.Type != "enum" || len(d.Values) == 0 || d.From != "" {
			return 0, nil, fmt.Errorf("%s must declare destination as an enum with values", op.ID)
		}
		mailbox, _ := params["mailbox"].(string)
		destination, _ := params["destination"].(string)
		messageID, _ := params["message_id"].(string)
		if mailbox == "" || destination == "" || messageID == "" {
			return 0, nil, fmt.Errorf("mailbox, destination and message_id parameters required")
		}
		uid, ok := params["uid"].(float64)
		if !ok || uid < 1 || uid > math.MaxUint32 || uid != math.Trunc(uid) {
			return 0, nil, fmt.Errorf("uid must be an integer from 1 to %d", uint32(math.MaxUint32))
		}
		// Again after ApplyDefaults, which runs after ValidateParams.
		if !slices.Contains(op.Params["destination"].Values, destination) {
			return 0, nil, fmt.Errorf("destination %s is not one of %v", destination, op.Params["destination"].Values)
		}
		for _, name := range []string{mailbox, destination} {
			if denyResource(name, ws.Policy.EmailDeniedMailboxes, ws.Policy.EmailAllowedMailboxes) {
				return 0, nil, fmt.Errorf("mailbox %s denied by policy", name)
			}
		}
		req := email.MoveRequest{
			Mailbox: mailbox, UID: uint32(uid), MessageID: messageID, Destination: destination,
			CheckFrom: func(from email.Addresses) error {
				if denySenders(from, ws.Policy.EmailDeniedSenders, ws.Policy.EmailAllowedSenders) {
					return fmt.Errorf("message from %v denied by policy", from)
				}
				return nil
			},
		}
		if err := s.withEmail(env, workspace, func(cfg *email.Config) error {
			return s.emailConn.MoveMessage(cfg, req)
		}); err != nil {
			return 0, nil, err
		}
		result = map[string]interface{}{"status": "moved", "uid": req.UID, "destination": destination}

	default:
		return 0, nil, fmt.Errorf("unknown email operation: %s", op.ID)
	}

	body, _ := json.Marshal(result)
	return 200, shapeResponse(200, body, op.Response.AllowFields), nil
}

var policyWildcards = strings.NewReplacer(`\*`, `.*`, `\?`, `.`)

// matchPolicyPattern reports whether an email policy entry covers the whole
// value, ignoring case. Only * (any run of characters) and ? (one character) are
// special: filepath.Match would read the [Gmail] of [Gmail]/* as a character
// class, so a deny entry failed open (EG0127).
func matchPolicyPattern(value, pattern string) bool {
	// QuoteMeta escapes every * and ?, so each \* and \? it leaves is a wildcard.
	return regexp.MustCompile(`(?is)\A` + policyWildcards.Replace(regexp.QuoteMeta(pattern)) + `\z`).MatchString(value)
}

func denyResource(value string, denied, allowed []string) bool {
	for _, pattern := range denied {
		if matchPolicyPattern(value, pattern) {
			return true
		}
	}
	if len(allowed) == 0 {
		return false
	}
	for _, pattern := range allowed {
		if matchPolicyPattern(value, pattern) {
			return false
		}
	}
	return true
}

func filterMailboxes(mboxes []map[string]interface{}, allowed, denied []string) []map[string]interface{} {
	var out []map[string]interface{}
	for _, m := range mboxes {
		name, _ := m["name"].(string)
		if denyResource(name, denied, allowed) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// parseEmailDate reads an optional YYYY-MM-DD param for email search; absent or
// empty gives the zero time (no bound).
func parseEmailDate(params map[string]interface{}, name string) (time.Time, error) {
	v, _ := params[name].(string)
	if v == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be YYYY-MM-DD", name)
	}
	return t, nil
}

func filterMessagesByFrom(msgs []map[string]interface{}, allowed, denied []string) []map[string]interface{} {
	if len(allowed) == 0 && len(denied) == 0 {
		return msgs
	}
	var out []map[string]interface{}
	for _, m := range msgs {
		if denyMessageByFrom(m, allowed, denied) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func denyMessageByFrom(msg map[string]interface{}, allowed, denied []string) bool {
	from, ok := msg["from"].(email.Addresses)
	return !ok || denySenders(from, denied, allowed)
}

// denySenders reports whether the policy refuses a mail with these From
// addresses: one refused address is enough, so a second address neither hides a
// denied sender nor lets in one that is not allowed (EG0129). A mail without a
// From is matched as the empty text.
func denySenders(from email.Addresses, denied, allowed []string) bool {
	if len(from) == 0 {
		return denyResource("", denied, allowed)
	}
	return slices.ContainsFunc(from, func(addr string) bool { return denyResource(addr, denied, allowed) })
}
