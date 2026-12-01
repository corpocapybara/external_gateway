package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
)

// gitlabIDRe is the only accepted form of a GitLab user or note id in the
// precheck: a plain positive integer literal. Any other JSON form of the same
// number (7.0, 7e0, -7, "7") is refused, fail closed (EG0083).
var gitlabIDRe = regexp.MustCompile(`^[1-9][0-9]*$`)

// precheckGitLabOwnNote GETs the MR note behind the op's project_id, mr_iid and
// note_id, then the token's own user (/user), through the op's own site, env,
// credential and proxy, and lets the op's request go on only when the note is
// not a system note and its author is that user. It returns status 0 and a nil
// error when the request may go on; otherwise the response to return (a GET
// status >= 400, or a transport error) or a *policy.ConstraintDenied. A deny
// detail names the note id but never echoes upstream data.
func (s *Server) precheckGitLabOwnNote(ws *config.Workspace, op *policy.Operation, params map[string]interface{}, workspace, envName string) (int, []byte, error) {
	noteID, _ := params["note_id"].(string)
	deny := func(format string, a ...interface{}) (int, []byte, error) {
		return 0, nil, &policy.ConstraintDenied{Detail: fmt.Sprintf(format, a...)}
	}
	// The synthetic GET ops have no Precheck, so they cannot recurse into this
	// function. Pass the RESOLVED env name: resolveEnv also honours
	// params["cluster"], so copying only params["env"] could split the requests.
	noteGet := &policy.Operation{
		ID: op.ID + ".precheck", Connector: "http-rest", Site: op.Site, Method: "GET",
		Path: "/projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}",
		Params: map[string]policy.ParamDef{
			"project_id": {Type: "string"}, "mr_iid": {Type: "int"}, "note_id": {Type: "string"},
		},
	}
	noteParams := map[string]interface{}{
		"project_id": params["project_id"], "mr_iid": params["mr_iid"], "note_id": noteID, "env": envName,
	}
	note, st, body, err := s.gitlabPrecheckGet(ws, noteGet, noteParams, workspace)
	if err != nil || st != 0 {
		return st, body, err
	}
	if note == nil {
		return deny("note %s: unexpected status or a response that is not a JSON object", noteID)
	}
	if id, ok := note["id"].(json.Number); !ok || id.String() != noteID {
		return deny("note %s: the response names another note", noteID)
	}
	if sys, present := note["system"]; present && sys != false {
		return deny("note %s: system note", noteID)
	}
	author, _ := note["author"].(map[string]interface{})
	authorID, ok := gitlabID(author)
	if !ok {
		return deny("note %s: author id missing or not a plain integer", noteID)
	}

	userGet := &policy.Operation{
		ID: op.ID + ".precheck", Connector: "http-rest", Site: op.Site, Method: "GET", Path: "/user",
	}
	user, st, body, err := s.gitlabPrecheckGet(ws, userGet, map[string]interface{}{"env": envName}, workspace)
	if err != nil || st != 0 {
		return st, body, err
	}
	if user == nil {
		return deny("note %s: token user: unexpected status or a response that is not a JSON object", noteID)
	}
	userID, ok := gitlabID(user)
	if !ok {
		return deny("note %s: token user id missing or not a plain integer", noteID)
	}
	if authorID != userID {
		return deny("note %s: written by another user", noteID)
	}
	return 0, nil, nil
}

// gitlabPrecheckGet runs one precheck GET. A transport error or a status >= 400
// comes back as (nil, status, body, err) for the caller to return; a 2xx JSON
// object as (obj, 0, nil, nil); any other status or body as (nil, 0, nil, nil),
// which the caller denies.
func (s *Server) gitlabPrecheckGet(ws *config.Workspace, get *policy.Operation, params map[string]interface{}, workspace string) (map[string]interface{}, int, []byte, error) {
	st, body, err := s.executeHttpConnector(ws, get, params, workspace)
	if err != nil {
		return nil, 0, nil, err
	}
	if st >= 400 {
		return nil, st, body, nil
	}
	if st < 200 || st >= 300 {
		return nil, 0, nil, nil
	}
	return decodeJSONObject(body), 0, nil, nil
}

// decodeJSONObject decodes body as one JSON object with numbers kept as
// json.Number; an array, a scalar, invalid JSON or trailing data gives nil.
func decodeJSONObject(body []byte) map[string]interface{} {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var obj map[string]interface{}
	if dec.Decode(&obj) != nil || obj == nil {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return obj
}

// gitlabID returns m["id"] when it is a plain positive integer literal.
func gitlabID(m map[string]interface{}) (string, bool) {
	n, ok := m["id"].(json.Number)
	if !ok || !gitlabIDRe.MatchString(n.String()) {
		return "", false
	}
	return n.String(), true
}
