package policy

import "fmt"

// JiraMoveConvertSubtask is the only action of the jira-move connector (EG0080):
// turn a sub-task into the project's Task under an epic via Jira's bulk move.
const JiraMoveConvertSubtask = "convert_subtask"

// checkJiraMove is the load-time shape check of a jira-move op: the connector
// trusts that key and parent are required strings scoped by jira_key_scope.
func checkJiraMove(id string, op *Operation) error {
	if op.Connector != "jira-move" {
		return nil
	}
	if op.Path != JiraMoveConvertSubtask {
		return fmt.Errorf("operation %s: unknown jira-move action %q (path must be %s)", id, op.Path, JiraMoveConvertSubtask)
	}
	for _, name := range []string{"key", "parent"} {
		if def, ok := op.Params[name]; !ok || !def.Required || def.Type != "string" {
			return fmt.Errorf("operation %s: jira-move needs a required string param %s", id, name)
		}
	}
	for _, constraint := range op.Constraints {
		if t, _ := constraint["type"].(string); t != "jira_key_scope" {
			continue
		}
		c, err := parseJiraKeyScope(id, constraint, nil)
		if err != nil {
			return fmt.Errorf("operation %s: %w", id, err)
		}
		if containsString(c.IssueKeys, "key") && containsString(c.IssueKeys, "parent") {
			return nil
		}
	}
	return fmt.Errorf("operation %s: jira-move needs a jira_key_scope constraint with key and parent in issue_keys", id)
}
