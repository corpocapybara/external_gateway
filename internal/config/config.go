package config

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Workspaces    map[string]Workspace `yaml:"workspaces"`
	Roles         map[string]Role      `yaml:"roles"`
	Agents        []Agent              `yaml:"agents"`
	Server        ServerConfig         `yaml:"server"`
	Audit         AuditConfig          `yaml:"audit"`
	Log           LogConfig            `yaml:"log"`
	Tunnels       map[string]Tunnel    `yaml:"tunnels"`
	SecretStore   SecretStoreConfig    `yaml:"secret_store"`
	AdminTokenSHA string               `yaml:"admin_token_sha256"`
	Feedback      FeedbackConfig       `yaml:"feedback"`
	ConfigPath    string               `yaml:"-"`
	OpsPath       string               `yaml:"-"`
}

// FeedbackConfig controls where POST /feedback items of type "todo" are also
// recorded. An empty TodoRepo keeps feedback.log as the only destination.
// Once TodoRepo has todo/_config.yaml committed in HEAD, todos are filed there as
// draft todo files (through the ToDo tool's exe at TodoTool when it runs, else by the
// gateway itself); before that they are appended to TodoPath, the legacy to-do list.
type FeedbackConfig struct {
	TodoRepo   string `yaml:"todo_repo"`
	TodoTool   string `yaml:"todo_tool"`
	TodoBucket string `yaml:"todo_bucket"`
	TodoPath   string `yaml:"todo_path"`
}

// LegacyTodoName is the legacy to-do list file name, used before TodoRepo adopts the ToDo tool.
const LegacyTodoName = "TODO" + ".md"

// LegacyTodoPath is the pre-adoption target: TodoPath, or TodoRepo/<legacy file> when unset.
func (f FeedbackConfig) LegacyTodoPath() string {
	if f.TodoPath != "" {
		return f.TodoPath
	}
	return filepath.Join(f.TodoRepo, LegacyTodoName)
}

func (f FeedbackConfig) validate() error {
	for _, k := range []struct{ name, val string }{
		{"todo_repo", f.TodoRepo}, {"todo_tool", f.TodoTool}, {"todo_path", f.TodoPath},
	} {
		if k.val != "" && !filepath.IsAbs(k.val) {
			return fmt.Errorf("feedback.%s %q must be an absolute path", k.name, k.val)
		}
	}
	if f.TodoRepo == "" {
		if f.TodoPath != "" {
			return fmt.Errorf("feedback.todo_path is set but feedback.todo_repo is not: set todo_repo (the repo todos are filed in)")
		}
		return nil
	}
	if f.TodoBucket == "" {
		return fmt.Errorf("feedback.todo_bucket is required when feedback.todo_repo is set")
	}
	return nil
}

type SecretStoreConfig struct {
	Backend    string `yaml:"backend"`
	PassDir    string `yaml:"pass_dir"`
	KDBXPath   string `yaml:"kdbx_path"`
	KDBXSecret string `yaml:"kdbx_secret"`
}

type Tunnel struct {
	Type      string `yaml:"type"`  // wireguard, globalprotect, tcp
	Tunnel    string `yaml:"tunnel"`  // e.g. vpn1 for wireguard
	CheckHost string `yaml:"check_host"`  // for tcp checks
	CheckPort int    `yaml:"check_port"`  // for tcp checks
}

type Workspace struct {
	Description string              `yaml:"description"`
	Site    string                 `yaml:"site"`
	Sites   map[string]Site        `yaml:"sites"`
	Policy  WorkspacePolicy        `yaml:"policy"`
	Secrets map[string]string      `yaml:"secrets"`
}

type Site struct {
	Environments map[string]Environment `yaml:"environments"`
	// DefaultEnv is the environment a request without `env` targets. A site with
	// several environments and no default refuses such requests.
	DefaultEnv string `yaml:"default_env"`
	// Disabled keeps the site's configuration but refuses its operations (soft delete).
	Disabled bool `yaml:"disabled"`
}

type Environment struct {
	BaseURL       string                  `yaml:"base_url"`
	Auth          AuthConfig              `yaml:"auth"`
	Host          string                  `yaml:"host"`
	Port          int                     `yaml:"port"`
	ImapHost      string                  `yaml:"imap_host"`
	ImapPort      int                     `yaml:"imap_port"`
	SmtpHost      string                  `yaml:"smtp_host"`
	SmtpPort      int                     `yaml:"smtp_port"`
	ProxyHost     string                  `yaml:"proxy_host"`
	ProxyPort     int                     `yaml:"proxy_port"`
	Workspace     string                  `yaml:"workspace"`
	WorkspaceID   string                  `yaml:"workspace_id"`
	UserID        string                  `yaml:"user_id"`
	Group         string                  `yaml:"group"`
	Org           string                  `yaml:"org"`
	RequiresTunnel string                `yaml:"requires_tunnel"`
	Databases    map[string]Database      `yaml:"databases"`
	Secret       string                  `yaml:"secret"`
	User          string                  `yaml:"user"`
	SecretRef    string                  `yaml:"secret_ref"`
	CookieSecretRef string               `yaml:"cookie_secret_ref"` // second secret (Slack xoxd / Trello token)
	OAuth          *OAuthRefreshConfig   `yaml:"oauth"`
	InsecureSkipVerify bool              `yaml:"insecure_skip_verify"`
	SSLMode      string                  `yaml:"sslmode"` // postgres: disable|allow|prefer|require|verify-ca|verify-full (default prefer)
	TshPath      string                  `yaml:"tsh_path"` // teleport: absolute path of tsh.exe
	// TeleportApp makes the gateway reach this http-rest env through a tsh app
	// tunnel it runs; it replaces base_url (EG0109).
	TeleportApp *TeleportApp `yaml:"teleport_app"`
	// claude-sessions (site "claude", EG0142): the owner's Claude projects folder
	// and folder-name globs selecting the transcripts served.
	TranscriptsRoot string   `yaml:"transcripts_root"`
	Include         []string `yaml:"include"`
	Exclude         []string `yaml:"exclude"`
}

// TeleportApp names a teleport site of the same workspace, one of its
// environments (the cluster) and the app behind it.
type TeleportApp struct {
	Site string `yaml:"site"`
	Env  string `yaml:"env"`
	App  string `yaml:"app"`
}

var teleportAppName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func checkTeleportApp(ws Workspace, env Environment) error {
	app := env.TeleportApp
	if env.BaseURL != "" || env.ProxyHost != "" {
		return fmt.Errorf("teleport_app cannot be combined with base_url or proxy_host")
	}
	target, ok := ws.Sites[app.Site].Environments[app.Env]
	if !ok {
		return fmt.Errorf("teleport_app: %q env %q is not an environment of this workspace", app.Site, app.Env)
	}
	if target.Host == "" || target.TshPath == "" {
		return fmt.Errorf("teleport_app: %s env %s is not a teleport environment (host and tsh_path)", app.Site, app.Env)
	}
	if !teleportAppName.MatchString(app.App) {
		return fmt.Errorf("teleport_app: app %q must match %s", app.App, teleportAppName)
	}
	return nil
}

type Database struct {
	DB         string `yaml:"db"`
	Schema     string `yaml:"schema"`
}

type AuthConfig struct {
	Type   string `yaml:"type"`
	Header string `yaml:"header"`
}

type OAuthRefreshConfig struct {
	TokenURL         string `yaml:"token_url"`
	ClientID         string `yaml:"client_id"`
	ClientSecretRef  string `yaml:"client_secret_ref"`
	RefreshSecretRef string `yaml:"refresh_secret_ref"`
	// ClientJSONRef names a Google client-secret JSON (an `installed` client) that
	// supplies client_id, client_secret, token_uri and auth_uri; non-empty
	// ClientID, TokenURL and ClientSecretRef override it. With it set, a site with
	// no tokens gets an owner consent URL (EG0097). Scopes are what that consent asks for.
	ClientJSONRef string   `yaml:"client_json_ref"`
	Scopes        []string `yaml:"scopes"`
	// RefreshCooldown is how long a rejected call skips the token endpoint after a
	// failed refresh or a still-rejected retry (EG0044): nil = 5 min, 0 = off,
	// negative is refused by Validate. A Go duration string ("5m").
	RefreshCooldown *time.Duration `yaml:"refresh_cooldown"`
}

type WorkspacePolicy struct {
	JiraProjects      []string `yaml:"jira_projects"`
	BitbucketRepos    []string `yaml:"bitbucket_repos"`
	GitlabProjects    []string `yaml:"gitlab_projects"`
	GithubRepos       []string `yaml:"github_repos"`
	PgAllowedTables   []string `yaml:"pg_allowed_tables"`
	// PgAllowAllTables lets the read ops (postgres.query, .tables, .schema) read
	// every table, ignoring pg_allowed_tables; postgres.exec still uses the list,
	// and the read-only transaction, timeout and function denials stay.
	PgAllowAllTables bool `yaml:"pg_allow_all_tables"`
	SlackChannels   []string `yaml:"slack_channels"`
	KibanaClusters    []string `yaml:"kibana_clusters"`
	KibanaIndices     []string `yaml:"kibana_indices"`
	ClockifyProjects  []string `yaml:"clockify_projects"`
	EmailAllowedSenders   []string `yaml:"email_allowed_senders"`
	EmailAllowedMailboxes []string `yaml:"email_allowed_mailboxes"`
	EmailDeniedSenders    []string `yaml:"email_denied_senders"`
	EmailDeniedMailboxes  []string `yaml:"email_denied_mailboxes"`
	TrelloAllowedLists    []string `yaml:"trello_allowed_lists"`
}

// PgReadTables is the table allow-list for the postgres read ops: ["*"] when
// pg_allow_all_tables is set, else pg_allowed_tables. "*" keeps the SQL walk
// (and its function denials) running, unlike an empty list.
func (p *WorkspacePolicy) PgReadTables() []string {
	if p.PgAllowAllTables {
		return []string{"*"}
	}
	return p.PgAllowedTables
}

// List returns the workspace allow-list named by a `$workspace.<name>` operation
// reference (e.g. "github_repos"), and whether that name is a known allow-list.
// A known-but-empty list means "not configured" and is treated by callers as
// "no restriction" rather than "deny everything".
func (p *WorkspacePolicy) List(name string) ([]string, bool) {
	switch name {
	case "jira_projects":
		return p.JiraProjects, true
	case "bitbucket_repos":
		return p.BitbucketRepos, true
	case "gitlab_projects":
		return p.GitlabProjects, true
	case "github_repos":
		return p.GithubRepos, true
	case "pg_allowed_tables":
		return p.PgAllowedTables, true
	case "slack_channels":
		return p.SlackChannels, true
	case "kibana_clusters":
		return p.KibanaClusters, true
	case "kibana_indices":
		return p.KibanaIndices, true
	case "clockify_projects":
		return p.ClockifyProjects, true
	default:
		return nil, false
	}
}

type Role struct {
	Operations []string `yaml:"operations"`
}

type Agent struct {
	ID       string   `yaml:"id"`
	TokenSHA string   `yaml:"token_sha256"`
	Grants   []Grant  `yaml:"grants"`
}

type Grant struct {
	Workspace string `yaml:"workspace"`
	Role     string `yaml:"role"`
}

// ServerConfig: the gateway always listens on plain HTTP at 127.0.0.1:<port>.
// Retired keys (listen address, TLS cert and key) were never read; Load
// still accepts files that carry them (yaml.Unmarshal is non-strict).
type ServerConfig struct {
	Port int `yaml:"port"`
}

type AuditConfig struct {
	Dir       string `yaml:"dir"`
	MaxSizeMB int    `yaml:"max_size_mb"`
	// RetentionDays is how many days of audit_<date>.log files to keep (EG0065).
	// Unset means DefaultAuditRetentionDays; 0 keeps every file; negative is refused.
	RetentionDays *int `yaml:"retention_days"`
}

// DefaultAuditRetentionDays applies when audit.retention_days is unset.
const DefaultAuditRetentionDays = 90

// Retention returns the effective audit.retention_days.
func (a AuditConfig) Retention() int {
	if a.RetentionDays == nil {
		return DefaultAuditRetentionDays
	}
	return *a.RetentionDays
}

// LogConfig controls the operational (zerolog) log. File overrides the default
// service log path, used only when egw runs under the SCM (EG0065).
type LogConfig struct {
	File string `yaml:"file"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config validation: %w", err)
	}

	cfg.ConfigPath = path

	return &cfg, nil
}

func (c *Config) Validate() error {
	if err := c.Feedback.validate(); err != nil {
		return err
	}
	if c.Audit.RetentionDays != nil && *c.Audit.RetentionDays < 0 {
		return fmt.Errorf("audit.retention_days %d is negative", *c.Audit.RetentionDays)
	}
	if len(c.Agents) == 0 {
		return fmt.Errorf("no agents defined")
	}
	// The audit agent_id is agents[].id (EG0064), so it must be set and unique (EG0069).
	seenID := make(map[string]int, len(c.Agents))
	for i, agent := range c.Agents {
		if strings.TrimSpace(agent.ID) == "" {
			return fmt.Errorf("agents[%d] has no id", i)
		}
		if j, dup := seenID[agent.ID]; dup {
			return fmt.Errorf("agents[%d]: duplicate agent id %q (also agents[%d])", i, agent.ID, j)
		}
		seenID[agent.ID] = i
	}
	for _, agent := range c.Agents {
		if agent.TokenSHA == "" {
			return fmt.Errorf("agent %s has no token_sha256", agent.ID)
		}
		for _, grant := range agent.Grants {
			ws, ok := c.Workspaces[grant.Workspace]
			if !ok {
				return fmt.Errorf("agent %s references unknown workspace %s", agent.ID, grant.Workspace)
			}
			role, ok := c.Roles[grant.Role]
			if !ok {
				return fmt.Errorf("agent %s references unknown role %s", agent.ID, grant.Role)
			}
			for _, op := range role.Operations {
				if !ws.HasOperation(op) {
					return fmt.Errorf("role %s includes operation %s not available in workspace %s", grant.Role, op, grant.Workspace)
				}
			}
		}
	}
	for wsName, ws := range c.Workspaces {
		for siteName, site := range ws.Sites {
			if siteName == ClaudeSessionsSite && len(site.Environments) == 0 {
				return fmt.Errorf("workspace %s site %s: needs an environment with transcripts_root and include", wsName, siteName)
			}
			if _, ok := site.Environments[site.DefaultEnv]; site.DefaultEnv != "" && !ok {
				return fmt.Errorf("workspace %s site %s: default_env %q is not one of its environments", wsName, siteName, site.DefaultEnv)
			}
			for envName, env := range site.Environments {
				if siteName == ClaudeSessionsSite {
					if err := checkClaudeSessionsEnv(env); err != nil {
						return fmt.Errorf("workspace %s site %s env %s: %w", wsName, siteName, envName, err)
					}
				}
				if env.TeleportApp != nil {
					if err := checkTeleportApp(ws, env); err != nil {
						return fmt.Errorf("workspace %s site %s env %s: %w", wsName, siteName, envName, err)
					}
				}
				if env.OAuth != nil && env.OAuth.RefreshCooldown != nil && *env.OAuth.RefreshCooldown < 0 {
					return fmt.Errorf("workspace %s site %s env %s: oauth.refresh_cooldown %s is negative", wsName, siteName, envName, *env.OAuth.RefreshCooldown)
				}
				if env.OAuth != nil && env.OAuth.ClientJSONRef != "" {
					if env.OAuth.RefreshSecretRef == "" {
						return fmt.Errorf("workspace %s site %s env %s: oauth.client_json_ref needs refresh_secret_ref", wsName, siteName, envName)
					}
					if !hasNonEmpty(env.OAuth.Scopes) {
						return fmt.Errorf("workspace %s site %s env %s: oauth.client_json_ref needs at least one scope", wsName, siteName, envName)
					}
				}
			}
		}
	}
	return nil
}

func hasNonEmpty(list []string) bool {
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

func (w *Workspace) HasOperation(op string) bool {
	if w.Sites == nil {
		return false
	}
	parts := splitOp(op)
	if len(parts) < 2 {
		return false
	}
	site := parts[0]
	if _, ok := w.Sites[site]; !ok {
		return false
	}
	return true
}

func splitOp(op string) []string {
	var parts []string
	current := ""
	for _, c := range op {
		if c == '.' {
			parts = append(parts, current)
			current = ""
		} else {
			current += string(c)
		}
	}
	if current != "" {
		parts = append(parts, current)
	}
	return parts
}

func (c *Config) GetAgentByTokenSHA(sha string) *Agent {
	for i := range c.Agents {
		if c.Agents[i].TokenSHA == sha {
			return &c.Agents[i]
		}
	}
	return nil
}

func (c *Config) GetWorkspace(name string) *Workspace {
	ws, ok := c.Workspaces[name]
	if !ok {
		return nil
	}
	return &ws
}

func (c *Config) GetRole(name string) *Role {
	role, ok := c.Roles[name]
	if !ok {
		return nil
	}
	return &role
}

func (c *Config) GetTunnel(name string) *Tunnel {
	if c.Tunnels == nil {
		return nil
	}
	tunnel, ok := c.Tunnels[name]
	if !ok {
		return nil
	}
	return &tunnel
}

func (c *Config) ValidateTunnels() error {
	if c.Tunnels == nil {
		return nil
	}
	for _, ws := range c.Workspaces {
		for _, site := range ws.Sites {
			for _, env := range site.Environments {
				if env.RequiresTunnel != "" {
					if _, ok := c.Tunnels[env.RequiresTunnel]; !ok {
						return fmt.Errorf("workspace %s environment references undefined tunnel: %s", ws.Site, env.RequiresTunnel)
					}
				}
			}
		}
	}
	return nil
}

// ClaudeSessionsSite is the one site name claude-sessions ops use (their ids
// are claude.*); every environment of it is checked at load (EG0142 D9).
const ClaudeSessionsSite = "claude"

func checkClaudeSessionsEnv(env Environment) error {
	if env.TranscriptsRoot == "" || !filepath.IsAbs(env.TranscriptsRoot) {
		return fmt.Errorf("transcripts_root must be an absolute path")
	}
	if !hasNonEmpty(env.Include) {
		return fmt.Errorf("include needs at least one folder-name glob")
	}
	for _, list := range [][]string{env.Include, env.Exclude} {
		for _, g := range list {
			if _, err := path.Match(g, ""); err != nil {
				return fmt.Errorf("bad folder-name glob %q", g)
			}
		}
	}
	return nil
}
