package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
)

// jira-move connector (EG0080): jira.convert_subtask turns a sub-task into its
// project's Task under an epic through Jira Cloud's bulk move, which is the only
// API that changes a sub-task into a standard issue type (an edit of issuetype
// answers 400). The target project is always the key's own, so the key stays.

// The bulk move is asynchronous: the task is polled at once and then every
// jiraMovePollInterval until jiraMoveWaitLimit. Package variables so tests can
// lower them (server tests do not run in parallel).
var (
	jiraMovePollInterval = time.Second
	jiraMoveWaitLimit    = 60 * time.Second
)

type jiraMoveIssue struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		IssueType *struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			Subtask        bool   `json:"subtask"`
			HierarchyLevel *int   `json:"hierarchyLevel"`
		} `json:"issuetype"`
		Project *struct {
			Key string `json:"key"`
		} `json:"project"`
		Status *struct {
			Name string `json:"name"`
		} `json:"status"`
		FixVersions []struct {
			Name string `json:"name"`
		} `json:"fixVersions"`
		Parent *struct {
			Key string `json:"key"`
		} `json:"parent"`
	} `json:"fields"`
}

func (i jiraMoveIssue) projectKey() string {
	if i.Fields.Project == nil {
		return ""
	}
	return i.Fields.Project.Key
}

func (i jiraMoveIssue) statusName() string {
	if i.Fields.Status == nil {
		return ""
	}
	return i.Fields.Status.Name
}

func (i jiraMoveIssue) parentKey() string {
	if i.Fields.Parent == nil {
		return ""
	}
	return i.Fields.Parent.Key
}

// The struct fields are declared in alphabetical order, so the marshalled body
// matches the key order Jira's docs show and the tests pin.
type jiraMoveMapping struct {
	InferClassificationDefaults bool     `json:"inferClassificationDefaults"`
	InferFieldDefaults          bool     `json:"inferFieldDefaults"`
	InferStatusDefaults         bool     `json:"inferStatusDefaults"`
	InferSubtaskTypeDefault     bool     `json:"inferSubtaskTypeDefault"`
	IssueIdsOrKeys              []string `json:"issueIdsOrKeys"`
}

type jiraMovePayload struct {
	SendBulkNotification   bool                       `json:"sendBulkNotification"`
	TargetToSourcesMapping map[string]jiraMoveMapping `json:"targetToSourcesMapping"`
}

type jiraBulkProgress struct {
	Status                          string          `json:"status"`
	FailedAccessibleIssues          json.RawMessage `json:"failedAccessibleIssues"`
	InvalidOrInaccessibleIssueCount int             `json:"invalidOrInaccessibleIssueCount"`
}

// failedIssues reports whether failedAccessibleIssues names any issue; absent,
// null, [] and {} are empty (its JSON type is not pinned by the spec's examples).
func (p jiraBulkProgress) failedIssues() bool {
	raw := bytes.TrimSpace(p.FailedAccessibleIssues)
	switch string(raw) {
	case "", "null", "[]", "{}":
		return false
	}
	return true
}

func (s *Server) executeJiraMove(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace string) (int, []byte, error) {
	if op.Path != policy.JiraMoveConvertSubtask {
		return 0, nil, fmt.Errorf("operation %s: unknown jira-move action %q", op.ID, op.Path)
	}
	site, ok := ws.Sites[op.Site]
	if !ok {
		return 0, nil, fmt.Errorf("site %s not found in workspace", op.Site)
	}
	// The bulk move is Jira Cloud v3: the site's default environment only (a
	// jira site's second env may be Jira Server), the jira-worklog rule.
	if e, _ := params["env"].(string); e != "" && site.DefaultEnv != "" && e != site.DefaultEnv {
		return 0, nil, fmt.Errorf("jira-move operations run on environment %q only", site.DefaultEnv)
	}
	key, _ := params["key"].(string)
	parent, _ := params["parent"].(string)
	// Defence in depth: the op's jira_key_scope has already scoped both keys.
	scope, err := policy.JiraKeyScopeFor(op, ws)
	if err != nil {
		return 0, nil, &policy.ConstraintDenied{Detail: err.Error()}
	}
	for _, p := range []struct{ name, v string }{{"key", key}, {"parent", parent}} {
		if err := scope.CheckIssueKey(p.name, p.v); err != nil {
			return 0, nil, &policy.ConstraintDenied{Detail: err.Error()}
		}
	}
	c, err := s.newRestClient("jira", op.Site, site, params, workspace)
	if err != nil {
		return 0, nil, err
	}
	out, err := c.convertSubtask(scope, key, parent)
	if err != nil {
		return 0, nil, err
	}
	body, err := json.Marshal(out)
	if err != nil {
		return 0, nil, err
	}
	return 200, body, nil
}

const jiraMoveIssueFields = "issuetype,project,status,fixVersions,parent"

func (c *restClient) moveIssue(key, fields string) (jiraMoveIssue, error) {
	var iss jiraMoveIssue
	_, err := c.do("GET", "/rest/api/3/issue/"+url.PathEscape(key)+"?fields="+fields, nil, &iss)
	return iss, err
}

func (c *restClient) convertSubtask(scope *policy.JiraKeyScopeConstraint, key, parent string) (map[string]interface{}, error) {
	src, err := c.moveIssue(key, jiraMoveIssueFields)
	if err != nil {
		return nil, err
	}
	epic, err := c.moveIssue(parent, "issuetype,project")
	if err != nil {
		return nil, err
	}
	project := src.projectKey()
	switch {
	case project == "":
		return nil, fmt.Errorf("issue %s came back without fields.project", key)
	case !scope.ProjectInScope(project):
		// The key's prefix was in scope, but Jira resolved it (an old key of a
		// moved issue) to a project that is not.
		return nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("issue %s is in project %s, which is not in scope", key, project)}
	case epic.projectKey() != project:
		return nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("parent %s is in project %q, not in %s's project %s; a move to another project would change the key", parent, epic.projectKey(), key, project)}
	case src.Fields.IssueType == nil || !src.Fields.IssueType.Subtask:
		return nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("issue %s is not a sub-task", key)}
	case epic.Fields.IssueType == nil || epic.Fields.IssueType.HierarchyLevel == nil || *epic.Fields.IssueType.HierarchyLevel != 1:
		return nil, &policy.ConstraintDenied{Detail: fmt.Sprintf("parent %s is not an epic (issue type hierarchy level 1)", parent)}
	case epic.ID == "":
		return nil, fmt.Errorf("parent %s came back without its numeric id", parent)
	}

	var proj struct {
		IssueTypes []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Subtask bool   `json:"subtask"`
		} `json:"issueTypes"`
	}
	if _, err := c.do("GET", "/rest/api/3/project/"+url.PathEscape(project)+"?expand=issueTypes", nil, &proj); err != nil {
		return nil, err
	}
	taskType := ""
	for _, t := range proj.IssueTypes {
		if t.Name == "Task" && !t.Subtask && t.ID != "" {
			taskType = t.ID
			break
		}
	}
	if taskType == "" {
		return nil, fmt.Errorf("project %s has no standard issue type named Task", project)
	}

	// sendBulkNotification must be true: turning it off needs Jira admin rights
	// (live 403 "permissions to disable bulk mail notifications", owner OK).
	payload := jiraMovePayload{SendBulkNotification: true, TargetToSourcesMapping: map[string]jiraMoveMapping{
		project + "," + taskType + "," + epic.ID: {
			InferClassificationDefaults: true, InferFieldDefaults: true, InferStatusDefaults: true,
			InferSubtaskTypeDefault: true, IssueIdsOrKeys: []string{key},
		},
	}}
	var submitted struct {
		TaskID json.RawMessage `json:"taskId"`
	}
	if _, err := c.do("POST", "/rest/api/3/bulk/issues/move", payload, &submitted); err != nil {
		return nil, err
	}
	taskID := strings.Trim(strings.TrimSpace(string(submitted.TaskID)), `"`)
	if taskID == "" || taskID == "null" || strings.ContainsAny(taskID, `/?#\ `) {
		return nil, fmt.Errorf("bulk move of %s returned no usable taskId (%s)", key, string(submitted.TaskID))
	}

	if err := c.waitBulkTask(taskID); err != nil {
		return nil, err
	}

	after, err := c.moveIssue(key, jiraMoveIssueFields)
	if err != nil {
		return nil, fmt.Errorf("bulk task %s completed, but re-reading %s failed: %w", taskID, key, err)
	}
	if after.Fields.IssueType == nil || after.Fields.IssueType.ID != taskType || after.parentKey() != parent {
		typ, typID := "", ""
		if after.Fields.IssueType != nil {
			typ, typID = after.Fields.IssueType.Name, after.Fields.IssueType.ID
		}
		return nil, fmt.Errorf("bulk task %s completed, but %s is now type %q (id %q) under %q, not Task (id %s) under %s", taskID, key, typ, typID, after.parentKey(), taskType, parent)
	}
	fix := make([]string, 0, len(after.Fields.FixVersions))
	for _, v := range after.Fields.FixVersions {
		fix = append(fix, v.Name)
	}
	return map[string]interface{}{
		"key":           after.Key,
		"id":            after.ID,
		"issue_type":    map[string]interface{}{"id": after.Fields.IssueType.ID, "name": after.Fields.IssueType.Name},
		"parent_key":    after.parentKey(),
		"status_before": src.statusName(),
		"status_after":  after.statusName(),
		"fix_versions":  fix,
		"task_id":       taskID,
	}, nil
}

// waitBulkTask polls the bulk task at once, then every jiraMovePollInterval,
// until it ends or jiraMoveWaitLimit runs out.
func (c *restClient) waitBulkTask(taskID string) error {
	deadline := time.Now().Add(jiraMoveWaitLimit)
	last := "unknown"
	for {
		var p jiraBulkProgress
		if _, err := c.do("GET", "/rest/api/3/bulk/queue/"+url.PathEscape(taskID), nil, &p); err != nil {
			return fmt.Errorf("bulk task %s: polling failed (last status %s): %w", taskID, last, err)
		}
		last = p.Status
		switch p.Status {
		case "COMPLETE":
			if p.failedIssues() || p.InvalidOrInaccessibleIssueCount != 0 {
				return fmt.Errorf("bulk task %s: COMPLETE with failed issues %s and %d invalid or inaccessible issues", taskID, string(p.FailedAccessibleIssues), p.InvalidOrInaccessibleIssueCount)
			}
			return nil
		case "ENQUEUED", "RUNNING":
		default:
			return fmt.Errorf("bulk task %s ended with status %q, not COMPLETE", taskID, p.Status)
		}
		if time.Now().Add(jiraMovePollInterval).After(deadline) {
			return fmt.Errorf("bulk task %s still %s after %s; the move may still finish, check the issue in Jira", taskID, last, jiraMoveWaitLimit)
		}
		time.Sleep(jiraMovePollInterval)
	}
}
