package policy

// PrecheckJiraIssueLink is the Operation.Precheck value that scopes both ends of
// an issue link by id before the op's own request is sent.
const PrecheckJiraIssueLink = "jira_issue_link"

// PrecheckGitLabOwnNote is the Operation.Precheck value that lets an op act on a
// GitLab MR note only when the token's own user wrote it (EG0083): the server
// GETs the note and /user and compares the author id before the op's request.
const PrecheckGitLabOwnNote = "gitlab_own_note"

// PrecheckCommand is the Operation.Precheck value that runs the op's
// precheck_command executable before the op's request; exit 0 allows.
const PrecheckCommand = "command"

// GitLabNotePath is the one path an op with precheck gitlab_own_note may have:
// the note the precheck GETs is the note the op's own request acts on.
const GitLabNotePath = "/projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}"

// ConstraintDenied is returned by a pre-check that refuses a request: the server
// turns it into a 403 with rule "constraint" (and no allow audit record).
type ConstraintDenied struct {
	Detail string
}

func (e *ConstraintDenied) Error() string { return e.Detail }
