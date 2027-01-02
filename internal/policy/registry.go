package policy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/external_gateway/internal/config"
	"gopkg.in/yaml.v3"
)

type OperationRegistry struct {
	Operations map[string]*Operation
	TunnelChecker TunnelChecker
}

type TunnelChecker interface {
	CheckTunnel(ctx context.Context, tunnelName string) (bool, string, error)
}

type Operation struct {
	ID          string
	Connector   string
	Site        string
	Method      string
	Path        string
	Params      map[string]ParamDef
	BodyTemplate string     `yaml:"body_template"`
	Headers     map[string]string        `yaml:"headers"`
	Multipart   *MultipartSpec           `yaml:"multipart"`
	// Msearch builds an Elasticsearch _msearch body from the params index and
	// query (EG0109).
	Msearch *MsearchSpec `yaml:"msearch"`
	// DsQuery builds a Grafana /api/ds/query body from the params queries, from
	// and to, limited to the listed datasources (EG0110).
	DsQuery *DsQuerySpec `yaml:"ds_query"`
	SlackFileContent bool                `yaml:"slack_file_content"`
	// SlackFileMaxBytesRaw is the YAML value of slack_file_max_bytes, decoded raw
	// like jira_attachment_max_bytes; checkSlackFileContent validates it at load and
	// sets SlackFileMaxBytes (0 = the handler's 1 MB default; EG0085).
	SlackFileMaxBytesRaw interface{} `yaml:"slack_file_max_bytes"`
	SlackFileMaxBytes    int64       `yaml:"-"`
	// JiraAttachmentContent serves one Jira attachment's content (base64 or text)
	// through a dedicated handler, scoped by issue key + attachment id (T0008).
	JiraAttachmentContent bool `yaml:"jira_attachment_content"`
	// JiraAttachmentAPI picks the download endpoint: nil or "server" =
	// /secure/attachment/{id}/{filename}, "cloud" = /rest/api/3/attachment/content/{id} (EG0082).
	JiraAttachmentAPI *string `yaml:"jira_attachment_api"`
	// JiraAttachmentMaxBytesRaw is the YAML value of jira_attachment_max_bytes; it is
	// decoded raw so a bad type fails with the op's name. checkJiraAttachmentContent
	// validates it at load and sets JiraAttachmentMaxBytes (0 = the handler's 1 MB
	// default; EG0082). Only JiraAttachmentMaxBytes is read after load.
	JiraAttachmentMaxBytesRaw interface{} `yaml:"jira_attachment_max_bytes"`
	JiraAttachmentMaxBytes    int64       `yaml:"-"`
	Constraints []map[string]interface{} `yaml:"constraints"`
	// Precheck names a server-side check run before the op's request:
	// "jira_issue_link" (scope both ends of an issue link by id),
	// "gitlab_own_note" (the MR note must be written by the token's own user) or
	// "command" (an external executable decides, see PrecheckCommand).
	Precheck string `yaml:"precheck"`
	// PrecheckCommand is the executable run by precheck: command; refused otherwise.
	PrecheckCommand *PrecheckCommandSpec `yaml:"precheck_command"`
	Response    ResponsePolicy
}

// MultipartSpec sends the request as multipart/form-data with one file part,
// built from a filename param and a base64 content param.
type MultipartSpec struct {
	Field         string `yaml:"field"`
	FilenameParam string `yaml:"filename_param"`
	ContentParam  string `yaml:"content_param"`
}

type ParamDef struct {
	Type     string
	Required bool
	From     string
	Values   []string
	Max      int    `yaml:"max"`
	Min      int    `yaml:"min"` // int params: lower bound, applied only when non-zero
	MaxLen   int    `yaml:"maxlen"`
	Pattern  string `yaml:"pattern"`
	// Format (string params): "rfc3339" makes ValidateParams parse the value as an
	// RFC 3339 timestamp, so an impossible date is a validation refusal (EG0142).
	Format string `yaml:"format"`
	Keys     []string `yaml:"keys"`
	// MaxItems caps a param of type array (0 = no cap).
	MaxItems int `yaml:"max_items"`
	// Rows (array params): every item must itself be an array of scalar cells
	// (string, number, bool or null), at most MaxItems cells wide when MaxItems > 0.
	Rows bool `yaml:"rows"`
	Default  interface{}
	// MultiSegment lets a raw {param} path value contain "/" (e.g. a GitHub file
	// path or a branch name like feature/x). Off by default: "/" and "%" are
	// rejected in raw path values so they cannot add or encode path segments.
	MultiSegment bool `yaml:"multi_segment"`
}

type Constraint interface {
	Check(op *Operation, params map[string]interface{}, workspace *config.Workspace) error
}

type ResponsePolicy struct {
	AllowFields []string `yaml:"allow_fields"`
}

type JQLScopeConstraint struct {
	Projects []string
}

func (c *JQLScopeConstraint) Check(op *Operation, params map[string]interface{}, workspace *config.Workspace) error {
	jql, ok := params["jql"].(string)
	if !ok || strings.TrimSpace(jql) == "" {
		return fmt.Errorf("jql parameter is required")
	}
	projects := c.Projects
	if projects == nil {
		projects = workspace.Policy.JiraProjects
	}
	if len(projects) == 0 {
		// No configured project scope: nothing to enforce.
		return nil
	}
	// Enforce scope by constraining the query to the allowed projects rather than
	// trusting a substring match — which `project = OTHER OR summary ~ "ALLOWED"`
	// trivially defeated. Wrapping preserves the original query's precedence:
	//   (<jql>) AND project in (A,B)
	// Project keys are simple identifiers, so they are emitted unquoted (quotes
	// would be JSON-escaped when jql is placed into a request body or query).
	// A trailing ORDER BY is not part of the filter: it is split off first and
	// re-appended after the scope, since JQL rejects it inside parentheses.
	filter, order, err := splitJQLOrderBy(jql)
	if err != nil {
		return err
	}
	scoped := fmt.Sprintf("project in (%s)", strings.Join(projects, ","))
	if filter != "" {
		scoped = fmt.Sprintf("(%s) AND %s", filter, scoped)
	}
	if order != "" {
		scoped += " " + order
	}
	params["jql"] = scoped
	return nil
}

var (
	orderByStart  = regexp.MustCompile(`(?i)^order\s+by\b`)
	orderField    = `(?:"[^"]*"|'[^']*'|cf\[\d+\]|[A-Za-z_][A-Za-z0-9_.]*)(?:\s+(?:asc|desc))?`
	orderByClause = regexp.MustCompile(`(?i)^order\s+by\s+` + orderField + `(?:\s*,\s*` + orderField + `)*$`)
)

// splitJQLOrderBy separates the filter from a top-level trailing ORDER BY clause.
// Quotes and parentheses must balance, so a stray ")" in the filter cannot close
// the scope wrapper early (`x) OR (project = OTHER`), and the ORDER BY clause may
// only list sort fields, so it cannot smuggle in a predicate.
func splitJQLOrderBy(jql string) (filter, order string, err error) {
	var quote byte
	depth := 0
	orderAt := -1
	for i := 0; i < len(jql); i++ {
		c := jql[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return "", "", fmt.Errorf("jql has an unbalanced parenthesis")
			}
		case 'o', 'O':
			if depth == 0 && orderAt < 0 && (i == 0 || !isJQLWordByte(jql[i-1])) && orderByStart.MatchString(jql[i:]) {
				orderAt = i
			}
		}
	}
	if quote != 0 || depth != 0 {
		return "", "", fmt.Errorf("jql has an unbalanced quote or parenthesis")
	}
	if orderAt < 0 {
		return strings.TrimSpace(jql), "", nil
	}
	order = strings.TrimSpace(jql[orderAt:])
	if !orderByClause.MatchString(order) {
		return "", "", fmt.Errorf("jql ORDER BY clause must list only sort fields, each optionally ASC or DESC")
	}
	return strings.TrimSpace(jql[:orderAt]), order, nil
}

func isJQLWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// JiraFieldsConstraint lets a caller pick which Jira fields a search returns,
// from an allowlist (`- type: jira_fields` with `allowed: [...]`). It checks only
// the request's `fields` param: absent passes (the op default applies later),
// present must be a non-empty JSON array of allowed field names. Response
// shaping (allow_fields) still decides what reaches the caller.
type JiraFieldsConstraint struct {
	Allowed []string
}

func (c *JiraFieldsConstraint) Check(op *Operation, params map[string]interface{}, workspace *config.Workspace) error {
	val, present := params["fields"]
	if !present {
		return nil
	}
	if len(c.Allowed) == 0 {
		// Ops built in code skip the load check: fail closed, never unscoped.
		return fmt.Errorf("jira_fields on %s lists no allowed fields", op.ID)
	}
	allowed := strings.Join(c.Allowed, ", ")
	list, ok := val.([]interface{})
	if !ok || len(list) == 0 {
		return fmt.Errorf("parameter fields must be a non-empty JSON array of field names (allowed: %s)", allowed)
	}
	for _, item := range list {
		if _, ok := item.(string); !ok {
			return fmt.Errorf("parameter fields must be a non-empty JSON array of field names (allowed: %s)", allowed)
		}
	}
	for _, item := range list {
		if s := item.(string); !containsString(c.Allowed, s) {
			return fmt.Errorf("field %q is not allowed (allowed: %s)", s, allowed)
		}
	}
	return nil
}

// stringList converts a YAML/JSON list to strings; ok is false for a non-list
// or a list holding a non-string item.
func stringList(v interface{}) ([]string, bool) {
	list, ok := v.([]interface{})
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// checkJiraFields validates every jira_fields constraint of an op at load time,
// so a misconfigured allowlist or default never reaches a request.
func checkJiraFields(id string, op *Operation) error {
	for _, constraint := range op.Constraints {
		if t, _ := constraint["type"].(string); t != "jira_fields" {
			continue
		}
		allowed, ok := stringList(constraint["allowed"])
		if !ok || len(allowed) == 0 {
			return fmt.Errorf("operation %s: jira_fields needs allowed: a non-empty list of field names", id)
		}
		def, declared := op.Params["fields"]
		if !declared || def.Type != "list" {
			return fmt.Errorf("operation %s: jira_fields needs a param fields of type list", id)
		}
		// Without the placeholder, fields would go out as a query param and the
		// constraint would guard nothing (same test as the query-param skip in server.go).
		if !strings.Contains(op.BodyTemplate, "{{fields}}") {
			return fmt.Errorf("operation %s: jira_fields needs {{fields}} in body_template", id)
		}
		// Without a default, an omitted fields renders `"fields":,` (invalid JSON).
		if def.Default == nil {
			return fmt.Errorf("operation %s: jira_fields needs a fields default", id)
		}
		defaults, ok := stringList(def.Default)
		if !ok || len(defaults) == 0 {
			return fmt.Errorf("operation %s: jira_fields needs the fields default to be a non-empty list of field names", id)
		}
		for _, f := range defaults {
			if !containsString(allowed, f) {
				return fmt.Errorf("operation %s: jira_fields default field %q is not in allowed", id, f)
			}
		}
	}
	return nil
}

type PostgresReadOnlyConstraint struct{}

func (c *PostgresReadOnlyConstraint) Check(op *Operation, params map[string]interface{}, workspace *config.Workspace) error {
	return nil
}

type AllowedTablesConstraint struct {
	Tables []string
}

func (c *AllowedTablesConstraint) Check(op *Operation, params map[string]interface{}, workspace *config.Workspace) error {
	return nil
}

type TunnelConstraint struct {
	TunnelName string
}

func (c *TunnelConstraint) Check(op *Operation, params map[string]interface{}, workspace *config.Workspace) error {
	return nil
}

type OperationsConfig struct {
	Operations map[string]*Operation `yaml:"operations"`
}

func NewRegistry(opsConfigPath string) (*OperationRegistry, error) {
	reg := &OperationRegistry{
		Operations: make(map[string]*Operation),
	}

	if opsConfigPath != "" {
		if err := reg.loadFromFile(opsConfigPath); err != nil {
			return nil, fmt.Errorf("loading operations from %s: %w", opsConfigPath, err)
		}
	}

	if len(reg.Operations) == 0 {
		reg.registerBuiltIn()
	}

	return reg, nil
}

// CheckOpsFile loads the operations file and refuses everything NewRegistry
// refuses, plus any key this build does not know. A normal load ignores
// such a key, so an exe older than the file would silently drop the op block, and a
// restriction with it. The deploy runs this before it stops a gateway (EG0114).
func CheckOpsFile(path string) (*OperationRegistry, error) {
	reg, err := NewRegistry(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading operations file: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	// An empty file is io.EOF here; NewRegistry accepts it.
	if err := dec.Decode(&OperationsConfig{}); err != nil && err != io.EOF {
		return nil, fmt.Errorf("operations file %s has keys this egw.exe does not know: %w", path, err)
	}
	return reg, nil
}

func (r *OperationRegistry) loadFromFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading operations file: %w", err)
	}

	var cfg OperationsConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parsing operations file: %w", err)
	}

	// Sorted, so a file with several bad ops always names the same one (EG0041).
	ids := make([]string, 0, len(cfg.Operations))
	for id := range cfg.Operations {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		op := cfg.Operations[id]
		// `a.b:` with no body unmarshals to a nil *Operation (EG0023).
		if op == nil {
			return fmt.Errorf("operation %s: empty definition", id)
		}
		// An op whose connector no dispatch branch handles would run as a silent
		// no-op (empty body, status 0), so it is refused here (EG0041).
		if !isKnownConnector(op.Connector) {
			return fmt.Errorf("operation %s: unknown connector %q", id, op.Connector)
		}
		// Path placeholders take single braces; in "{{index}}" only the inner
		// "{index}" is replaced and the outer braces reach the upstream URL (EG0031).
		if strings.Contains(op.Path, "{{") || strings.Contains(op.Path, "}}") {
			return fmt.Errorf("operation %s: path %q has a double brace; path placeholders take single braces ({name})", id, op.Path)
		}
		for name, def := range op.Params {
			if def.Pattern == "" {
				continue
			}
			if _, err := regexp.Compile(def.Pattern); err != nil {
				return fmt.Errorf("operation %s param %s: invalid pattern: %w", id, name, err)
			}
		}
		if err := checkConstraintTypes(id, op); err != nil {
			return err
		}
		if err := checkJQLScope(id, op); err != nil {
			return err
		}
		if err := checkJiraFields(id, op); err != nil {
			return err
		}
		if err := validateJiraKeyScope(id, op); err != nil {
			return err
		}
		if err := validateKibanaIndexScope(id, op); err != nil {
			return err
		}
		if err := checkPostgresExec(id, op); err != nil {
			return err
		}
		if err := checkJiraMove(id, op); err != nil {
			return err
		}
		if err := checkOutlookCalendar(id, op); err != nil {
			return err
		}
		if op.Connector == "teleport" && op.Method != "STATUS" && op.Method != "LOGIN" {
			return fmt.Errorf("operation %s: unknown teleport method %q", id, op.Method)
		}
		if err := checkParamFormats(id, op); err != nil {
			return err
		}
		if err := checkClaudeSessions(id, op); err != nil {
			return err
		}
		if err := checkJiraAttachmentContent(id, op); err != nil {
			return err
		}
		if err := checkSlackFileContent(id, op); err != nil {
			return err
		}
		if mp := op.Multipart; mp != nil {
			_, hasName := op.Params[mp.FilenameParam]
			_, hasContent := op.Params[mp.ContentParam]
			if mp.Field == "" || !hasName || !hasContent || op.BodyTemplate != "" {
				return fmt.Errorf("operation %s: multipart needs field plus declared filename_param and content_param, and no body_template", id)
			}
		}
		if err := checkMsearch(id, op); err != nil {
			return err
		}
		if err := checkDsQuery(id, op); err != nil {
			return err
		}
		op.ID = id
		r.Operations[id] = op
	}

	return nil
}

// checkJiraAttachmentContent enforces the shape the jira_attachment_content
// handler relies on: it builds both upstream requests itself, so the op carries
// no request or response shaping of its own, and it needs key and id.
func checkJiraAttachmentContent(id string, op *Operation) error {
	if !op.JiraAttachmentContent {
		if op.JiraAttachmentAPI != nil {
			return fmt.Errorf("operation %s: jira_attachment_api needs jira_attachment_content", id)
		}
		if op.JiraAttachmentMaxBytesRaw != nil {
			return fmt.Errorf("operation %s: jira_attachment_max_bytes needs jira_attachment_content", id)
		}
		return nil
	}
	if op.Connector != "http-rest" || op.SlackFileContent || op.Multipart != nil || op.BodyTemplate != "" ||
		len(op.Response.AllowFields) > 0 || op.Precheck != "" {
		return fmt.Errorf("operation %s: jira_attachment_content needs an http-rest op without slack_file_content, multipart, body_template, response.allow_fields or precheck", id)
	}
	if api := op.JiraAttachmentAPI; api != nil && *api != "server" && *api != "cloud" {
		return fmt.Errorf("operation %s: jira_attachment_api must be server or cloud, got %q", id, *api)
	}
	if raw := op.JiraAttachmentMaxBytesRaw; raw != nil {
		// yaml.v3 decodes a plain integer into interface{} as int; every other
		// type (string, float, bool, uint64 or float64 beyond int) is refused.
		n, ok := raw.(int)
		if !ok || n < 1 || n > jiraAttachmentMaxBytesLimit {
			return fmt.Errorf("operation %s: jira_attachment_max_bytes must be an integer from 1 to %d", id, jiraAttachmentMaxBytesLimit)
		}
		op.JiraAttachmentMaxBytes = int64(n)
	}
	if def, ok := op.Params["key"]; !ok || !def.Required {
		return fmt.Errorf("operation %s: jira_attachment_content needs a required key param", id)
	}
	idDef, hasID := op.Params["id"]
	fnDef, hasFilename := op.Params["filename"]
	// The handler reads both as strings and needs "absent" to mean absent.
	for name, has := range map[string]bool{"id": hasID, "filename": hasFilename} {
		if def := op.Params[name]; has && (def.Type != "string" || def.Default != nil) {
			return fmt.Errorf("operation %s: jira_attachment_content needs %s to be type string without a default", id, name)
		}
	}
	switch {
	case !hasFilename:
		if !hasID || !idDef.Required {
			return fmt.Errorf("operation %s: jira_attachment_content needs a required id param", id)
		}
	case hasID && (idDef.Required || fnDef.Required):
		return fmt.Errorf("operation %s: jira_attachment_content with both id and filename needs both optional", id)
	}
	return nil
}

// jiraAttachmentMaxBytesLimit is the highest jira_attachment_max_bytes an op may set (owner, EG0082).
const jiraAttachmentMaxBytesLimit = 10 << 20

// slackFileMaxBytesLimit is the highest slack_file_max_bytes an op may set (owner, EG0085).
const slackFileMaxBytesLimit = 10 << 20

// checkSlackFileContent validates slack_file_max_bytes: only on a
// slack_file_content op, and only a YAML integer from 1 to the limit (EG0085).
func checkSlackFileContent(id string, op *Operation) error {
	raw := op.SlackFileMaxBytesRaw
	if raw == nil {
		return nil
	}
	if !op.SlackFileContent {
		return fmt.Errorf("operation %s: slack_file_max_bytes needs slack_file_content", id)
	}
	// yaml.v3 decodes a plain integer into interface{} as int; every other
	// type (string, float, bool, uint64 or float64 beyond int) is refused.
	n, ok := raw.(int)
	if !ok || n < 1 || n > slackFileMaxBytesLimit {
		return fmt.Errorf("operation %s: slack_file_max_bytes must be an integer from 1 to %d", id, slackFileMaxBytesLimit)
	}
	op.SlackFileMaxBytes = int64(n)
	return nil
}

func (r *OperationRegistry) registerBuiltIn() {
	r.Operations["jira.search"] = &Operation{
		ID:        "jira.search",
		Connector: "http-rest",
		Site:      "jira",
		Method:    "POST",
		Path:      "/rest/api/3/search/jql",
		Params: map[string]ParamDef{
			"jql":        {Type: "string", Required: true},
			"maxResults": {Type: "int", Max: 100, Default: 50},
		},
		Constraints: nil,
		Response: ResponsePolicy{
			AllowFields: []string{"issues[].key", "issues[].fields.summary", "issues[].fields.status"},
		},
	}

	r.Operations["jira.create"] = &Operation{
		ID:        "jira.create",
		Connector: "http-rest",
		Site:      "jira",
		Method:    "POST",
		Path:      "/rest/api/2/issue",
		Params: map[string]ParamDef{
			"project":     {Type: "enum", Required: true},
			"type":        {Type: "enum", Values: []string{"Bug", "Task", "Story"}, Required: true},
			"summary":     {Type: "string", MaxLen: 255, Required: true},
			"description": {Type: "string", MaxLen: 8000},
		},
		BodyTemplate: `{"fields":{"project":{"key":"{{project}}"},"issuetype":{"name":"{{type}}"},"summary":"{{summary}}","description":"{{description}}"}}`,
		Constraints:  nil,
	}

	r.Operations["jira.comment"] = &Operation{
		ID:        "jira.comment",
		Connector: "http-rest",
		Site:      "jira",
		Method:    "POST",
		Path:      "/rest/api/3/issue/{issueKey}/comment",
		Params: map[string]ParamDef{
			"issueKey": {Type: "string", Required: true},
			"body":     {Type: "string", MaxLen: 8000, Required: true},
		},
		Constraints: nil,
	}

	r.Operations["jira.status"] = &Operation{
		ID:        "jira.status",
		Connector: "http-rest",
		Site:      "jira",
		Method:    "GET",
		Path:      "/rest/api/3/issue/{issueKey}/transitions",
		Params: map[string]ParamDef{
			"issueKey": {Type: "string", Required: true},
		},
		Constraints: nil,
	}

	r.Operations["pg.query"] = &Operation{
		ID:        "pg.query",
		Connector: "postgres",
		Site:      "postgres",
		Params: map[string]ParamDef{
			"env": {Type: "string", Required: true},
			"db":  {Type: "string", Required: true},
			"sql": {Type: "string", Required: true},
		},
		Constraints: nil,
	}
}

func (r *OperationRegistry) Get(id string) (*Operation, bool) {
	op, ok := r.Operations[id]
	return op, ok
}

func (r *OperationRegistry) ApplyDefaults(op *Operation, params map[string]interface{}) {
	if params == nil {
		return
	}
	for name, def := range op.Params {
		if _, exists := params[name]; !exists && def.Default != nil {
			params[name] = def.Default
		}
	}
}

func (r *OperationRegistry) ValidateParams(op *Operation, params map[string]interface{}, workspace *config.Workspace) error {
	// Sorted, so a request missing several required params is always told the same one.
	names := make([]string, 0, len(op.Params))
	for name := range op.Params {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		def := op.Params[name]
		val, exists := params[name]
		if def.Required && !exists {
			return fmt.Errorf("missing required parameter: %s%s", name, paramHint(op))
		}
		if !exists {
			continue
		}
		switch def.Type {
		case "string":
			s, ok := val.(string)
			if !ok {
				return fmt.Errorf("parameter %s must be a string", name)
			}
			if def.MaxLen > 0 && len(s) > def.MaxLen {
				return fmt.Errorf("parameter %s exceeds max length %d", name, def.MaxLen)
			}
			if def.Pattern != "" {
				re, err := regexp.Compile(def.Pattern)
				if err != nil {
					return fmt.Errorf("parameter %s has an invalid pattern: %w", name, err)
				}
				if !re.MatchString(s) {
					return fmt.Errorf("parameter %s must match %s", name, def.Pattern)
				}
			}
			if def.Format == "rfc3339" {
				if _, err := time.Parse(time.RFC3339, s); err != nil {
					return fmt.Errorf("parameter %s must be an RFC 3339 timestamp (e.g. 2027-01-02T00:00:00Z)", name)
				}
			}
		case "object":
			m, ok := val.(map[string]interface{})
			if !ok {
				return fmt.Errorf("parameter %s must be a JSON object", name)
			}
			if def.Keys != nil {
				for k := range m {
					if !containsString(def.Keys, k) {
						return fmt.Errorf("parameter %s has key %q, allowed keys are %v", name, k, def.Keys)
					}
				}
			}
		case "array":
			a, ok := val.([]interface{})
			if !ok {
				return fmt.Errorf("parameter %s must be a JSON array", name)
			}
			if def.MaxItems > 0 && len(a) > def.MaxItems {
				return fmt.Errorf("parameter %s exceeds max %d items", name, def.MaxItems)
			}
			if def.Rows {
				for i, row := range a {
					cells, ok := row.([]interface{})
					if !ok {
						return fmt.Errorf("parameter %s item %d must be an array of cells", name, i)
					}
					if def.MaxItems > 0 && len(cells) > def.MaxItems {
						return fmt.Errorf("parameter %s item %d exceeds max %d cells", name, i, def.MaxItems)
					}
					for _, c := range cells {
						switch c.(type) {
						case string, float64, bool, nil:
						default:
							return fmt.Errorf("parameter %s item %d: cells must be strings, numbers, booleans or null", name, i)
						}
					}
				}
			}
		case "int":
			f, ok := val.(float64)
			if !ok || f != math.Trunc(f) {
				return fmt.Errorf("parameter %s must be an integer", name)
			}
			if def.Max > 0 && f > float64(def.Max) {
				return fmt.Errorf("parameter %s exceeds max %d", name, def.Max)
			}
			if def.Min != 0 && f < float64(def.Min) {
				return fmt.Errorf("parameter %s is below min %d", name, def.Min)
			}
		case "bool":
			if _, ok := val.(bool); !ok {
				return fmt.Errorf("parameter %s must be a boolean", name)
			}
		case "enum":
			s, ok := val.(string)
			if !ok {
				return fmt.Errorf("parameter %s must be a string", name)
			}
			if strings.HasPrefix(def.From, "$workspace.") {
				field := strings.TrimPrefix(def.From, "$workspace.")
				allowed, known := workspace.Policy.List(field)
				// Enforce membership only when the allow-list is configured. An
				// empty/unset list means the operator has not restricted this
				// value, not "deny everything".
				if known && len(allowed) > 0 {
					found := false
					for _, p := range allowed {
						if p == s {
							found = true
							break
						}
					}
					if !found {
						return fmt.Errorf("parameter %s=%q is not in the workspace's allowed %s", name, s, field)
					}
				}
			} else if def.Values != nil {
				found := false
				for _, v := range def.Values {
					if v == s {
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("parameter %s must be one of %v", name, def.Values)
				}
			}
		}
	}

	// Reject parameters the operation does not declare. Undeclared params were
	// otherwise forwarded verbatim as upstream query parameters (e.g. ?sudo=root
	// or ?per_page=100000) — an arbitrary injection/amplification vector.
	// `env`/`cluster` select the environment and are always permitted.
	for name := range params {
		if name == "env" || name == "cluster" {
			continue
		}
		if _, declared := op.Params[name]; !declared {
			return fmt.Errorf("unknown parameter: %s%s", name, paramHint(op))
		}
	}
	return nil
}

// paramHint names the operation's parameters for a missing/unknown parameter
// error, so an agent that guessed a name fixes the call in one retry. `env` is
// listed even when undeclared because every operation accepts it (`cluster` is
// its legacy alias and left out).
func paramHint(op *Operation) string {
	valid := []string{}
	if _, declared := op.Params["env"]; !declared {
		valid = append(valid, "env")
	}
	var required []string
	for name, def := range op.Params {
		valid = append(valid, name)
		if def.Required {
			required = append(required, name)
		}
	}
	sort.Strings(valid)
	if len(required) == 0 {
		return fmt.Sprintf(" (valid: %s)", strings.Join(valid, ", "))
	}
	sort.Strings(required)
	return fmt.Sprintf(" (valid: %s; required: %s)", strings.Join(valid, ", "), strings.Join(required, ", "))
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (r *OperationRegistry) CheckConstraints(op *Operation, params map[string]interface{}, workspace *config.Workspace) error {
	for _, constraint := range op.Constraints {
		constraintType, _ := constraint["type"].(string)
		switch constraintType {
		case "jql_scope":
			projectsVal, present := constraint["projects"]
			if present && !validJQLScopeProjects(projectsVal) {
				// Fails closed for an op built in code; loaded ops passed checkJQLScope.
				return fmt.Errorf("jql_scope on %s: %s", op.ID, jqlScopeProjectsRule)
			}
			var projects []string
			if source, ok := projectsVal.(string); ok {
				projects = jqlScopeSources[source](&workspace.Policy)
			} else if list, ok := projectsVal.([]interface{}); ok {
				// A literal list pins the scope in the operation itself (a second Jira
				// with its own projects); an empty one denies rather than unscopes.
				projects = []string{}
				for _, p := range list {
					if s, ok := p.(string); ok && s != "" {
						projects = append(projects, s)
					}
				}
				if len(projects) == 0 {
					return fmt.Errorf("jql_scope on %s lists no projects", op.ID)
				}
			}
			c := &JQLScopeConstraint{Projects: projects}
			if err := c.Check(op, params, workspace); err != nil {
				return err
			}
		case "jira_fields":
			allowed, ok := stringList(constraint["allowed"])
			if !ok {
				allowed = nil // fails closed in Check
			}
			c := &JiraFieldsConstraint{Allowed: allowed}
			if err := c.Check(op, params, workspace); err != nil {
				return err
			}
		case "jira_key_scope":
			// Built on every call (no parse cache): a malformed map fails closed.
			c, err := parseJiraKeyScope(op.ID, constraint, workspace)
			if err != nil {
				return err
			}
			if err := c.Check(op, params, workspace); err != nil {
				return err
			}
		case "kibana_index_scope":
			if err := checkKibanaIndexScope(op, constraint, params, workspace); err != nil {
				return err
			}
		case "env_scope":
			if err := checkEnvScope(op, constraint, params); err != nil {
				return err
			}
		case "readonly":
			c := &PostgresReadOnlyConstraint{}
			if err := c.Check(op, params, workspace); err != nil {
				return err
			}
		case "allowed_tables":
			c := &AllowedTablesConstraint{}
			if err := c.Check(op, params, workspace); err != nil {
				return err
			}
		default:
			// Loaded ops are already filtered by checkConstraintTypes; this
			// fails closed for an op built in code with a missing or unknown type.
			kind, known := constraintTypes[constraintType]
			if !known {
				return fmt.Errorf("unknown constraint type %q on %s", constraintType, op.ID)
			}
			// A type listed as checked but given no case above must not pass unchecked.
			if kind == constraintChecked {
				return fmt.Errorf("constraint type %q on %s has no check", constraintType, op.ID)
			}
		}
	}
	return nil
}

func (r *OperationRegistry) CheckTunnel(tunnelName string) error {
	if r.TunnelChecker == nil {
		return fmt.Errorf("tunnel checker not configured")
	}
	if tunnelName == "" {
		return nil
	}
	connected, details, err := r.TunnelChecker.CheckTunnel(context.Background(), tunnelName)
	if err != nil {
		return fmt.Errorf("tunnel check failed: %w", err)
	}
	if !connected {
		return fmt.Errorf("tunnel %s is down: %s", tunnelName, details)
	}
	return nil
}

// checkParamFormats refuses a param format other than rfc3339, and format on
// a non-string param (EG0142).
func checkParamFormats(id string, op *Operation) error {
	for name, def := range op.Params {
		if def.Format == "" {
			continue
		}
		if def.Format != "rfc3339" {
			return fmt.Errorf("operation %s: param %s has unknown format %q (only rfc3339)", id, name, def.Format)
		}
		if def.Type != "string" {
			return fmt.Errorf("operation %s: param %s: format needs type string", id, name)
		}
	}
	return nil
}

// checkClaudeSessions refuses at load a claude-sessions op whose site is not
// config.ClaudeSessionsSite (config validates every environment of it), whose
// method is not USAGE, or whose start and end are not required strings with
// format rfc3339, so a bad date is a validation refusal (EG0142 D3, D9).
func checkClaudeSessions(id string, op *Operation) error {
	if op.Connector != "claude-sessions" {
		return nil
	}
	if op.Site != config.ClaudeSessionsSite {
		return fmt.Errorf("operation %s: a claude-sessions op needs site %s, not %q", id, config.ClaudeSessionsSite, op.Site)
	}
	if op.Method != "USAGE" {
		return fmt.Errorf("operation %s: unknown claude-sessions method %q", id, op.Method)
	}
	for _, name := range []string{"start", "end"} {
		def, ok := op.Params[name]
		if !ok || !def.Required || def.Type != "string" || def.Format != "rfc3339" {
			return fmt.Errorf("operation %s: a claude-sessions op needs param %s: {type: string, required: true, format: rfc3339}", id, name)
		}
	}
	return nil
}
