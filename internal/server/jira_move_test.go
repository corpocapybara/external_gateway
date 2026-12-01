package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/external_gateway/internal/audit"
	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/policy"
	"github.com/rs/zerolog"
)

type moveResp struct {
	code int
	body string
}

// moveFake is a Jira Cloud stand-in for jira.convert_subtask: per-path reply
// sequences (the last reply repeats) and a log of every request.
type moveFake struct {
	mu      sync.Mutex
	replies map[string][]moveResp // "GET /rest/api/3/issue/ACME-5" -> replies in call order
	calls   map[string]int
	reqs    []exReq
}

func (f *moveFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, exReq{r.Method, r.URL.Path, r.URL.RawQuery, string(b)})
	k := r.Method + " " + r.URL.Path
	seq := f.replies[k]
	if len(seq) == 0 {
		http.NotFound(w, r)
		return
	}
	i := f.calls[k]
	f.calls[k]++
	if i >= len(seq) {
		i = len(seq) - 1
	}
	w.WriteHeader(seq[i].code)
	w.Write([]byte(seq[i].body))
}

const (
	moveSubtask = `{"id":"10005","key":"ACME-5","fields":{"issuetype":{"id":"10002","name":"Sub-task","subtask":true,"hierarchyLevel":-1},"project":{"key":"ACME"},"status":{"name":"In Review"},"fixVersions":[{"name":"9.22.0"}],"parent":{"key":"ACME-2"}}}`
	moveMoved   = `{"id":"10005","key":"ACME-5","fields":{"issuetype":{"id":"10001","name":"Task","subtask":false,"hierarchyLevel":0},"project":{"key":"ACME"},"status":{"name":"Done"},"fixVersions":[{"name":"9.23.0"}],"parent":{"key":"ACME-1"}}}`
	moveEpic    = `{"id":"10100","key":"ACME-1","fields":{"issuetype":{"id":"10004","name":"Epic","subtask":false,"hierarchyLevel":1},"project":{"key":"ACME"}}}`
	// A sub-task type named Task comes first, so the subtask filter is exercised.
	moveProject = `{"issueTypes":[{"id":"10009","name":"Task","subtask":true},{"id":"10001","name":"Task","subtask":false},{"id":"10003","name":"Story","subtask":false}]}`
	moveBody    = `{"sendBulkNotification":false,"targetToSourcesMapping":{"ACME,10001,10100":{"inferClassificationDefaults":true,"inferFieldDefaults":true,"inferStatusDefaults":true,"inferSubtaskTypeDefault":true,"issueIdsOrKeys":["ACME-5"]}}}`
)

func queued(statuses ...string) []moveResp {
	out := make([]moveResp, len(statuses))
	for i, s := range statuses {
		out[i] = moveResp{200, `{"taskId":"777","status":"` + s + `","progressPercent":50}`}
	}
	return out
}

func newMoveFake() *moveFake {
	return &moveFake{calls: map[string]int{}, replies: map[string][]moveResp{
		"GET /rest/api/3/issue/ACME-5":      {{200, moveSubtask}, {200, moveMoved}},
		"GET /rest/api/3/issue/ACME-1":      {{200, moveEpic}},
		"GET /rest/api/3/project/ACME":      {{200, moveProject}},
		"POST /rest/api/3/bulk/issues/move": {{201, `{"taskId":"777"}`}},
		"GET /rest/api/3/bulk/queue/777":    queued("ENQUEUED", "RUNNING", "COMPLETE"),
		"GET /rest/api/3/issue/SUP-1":       {{200, `{"id":"10200","key":"SUP-1","fields":{"issuetype":{"id":"10004","name":"Epic","subtask":false,"hierarchyLevel":1},"project":{"key":"SUP"}}}`}},
	}}
}

// convertSubtask runs jira.convert_subtask from config.example/operations.yaml
// through the HTTP handler against f; the workspace has no Tempo site.
func convertSubtask(t *testing.T, f *moveFake, body string) (int, map[string]interface{}) {
	t.Helper()
	srv := newMoveServer(t, f)
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/acme/op/jira.convert_subtask", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer bot-tok")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	var out map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("response not JSON: %v (%s)", err, w.Body.String())
	}
	return w.Code, out
}

// TestJiraConvertSubtaskOutlastsWriteTimeout: a bulk task slower than the
// server's WriteTimeout still answers, because the op extends its response's
// write deadline (adversarial review, EG0080).
func TestJiraConvertSubtaskOutlastsWriteTimeout(t *testing.T) {
	fastMoveWait(t, 50*time.Millisecond, 5*time.Second)
	f := newMoveFake()
	f.replies["GET /rest/api/3/bulk/queue/777"] = queued("RUNNING", "RUNNING", "RUNNING", "RUNNING", "COMPLETE")
	ts := httptest.NewUnstartedServer(newMoveServer(t, f))
	ts.Config.WriteTimeout = 100 * time.Millisecond
	ts.Start()
	t.Cleanup(ts.Close)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/workspaces/acme/op/jira.convert_subtask", strings.NewReader(okConvert))
	req.Header.Set("Authorization", "Bearer bot-tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed (write deadline not extended?): %v", err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != 200 || out["task_id"] != "777" {
		t.Fatalf("HTTP %d %v (decode err %v)", resp.StatusCode, out, err)
	}
}

// newMoveServer builds the gateway with the example ops and a workspace whose
// jira site points at f (no Tempo site).
func newMoveServer(t *testing.T, f *moveFake) *Server {
	t.Helper()
	if err := audit.Init(t.TempDir(), 1, 0); err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(f)
	t.Cleanup(up.Close)
	cfg := &config.Config{
		Workspaces: map[string]config.Workspace{"acme": {
			Policy: config.WorkspacePolicy{JiraProjects: []string{"ACME", "SUP"}},
			Sites: map[string]config.Site{"jira": {DefaultEnv: "prod", Environments: map[string]config.Environment{
				"prod": {BaseURL: up.URL}, "corpo": {BaseURL: "http://corpo.invalid"},
			}}},
		}},
		Roles:  map[string]config.Role{"dev": {Operations: []string{"jira.convert_subtask"}}},
		Agents: []config.Agent{{ID: "bot", TokenSHA: tokenSHA("bot-tok"), Grants: []config.Grant{{Workspace: "acme", Role: "dev"}}}},
	}
	return New(cfg, reg, "", zerolog.Nop())
}

// fastMoveWait lowers the bulk-task wait for one test and restores it after.
func fastMoveWait(t *testing.T, interval, limit time.Duration) {
	oldI, oldL := jiraMovePollInterval, jiraMoveWaitLimit
	jiraMovePollInterval, jiraMoveWaitLimit = interval, limit
	t.Cleanup(func() { jiraMovePollInterval, jiraMoveWaitLimit = oldI, oldL })
}

func movePosts(f *moveFake) int {
	n := 0
	for _, r := range f.reqs {
		if r.method == "POST" {
			n++
		}
	}
	return n
}

const okConvert = `{"key":"ACME-5","parent":"ACME-1"}`

func TestJiraConvertSubtask(t *testing.T) {
	fastMoveWait(t, time.Millisecond, time.Second)

	t.Run("happy", func(t *testing.T) {
		f := newMoveFake()
		code, out := convertSubtask(t, f, okConvert)
		if code != 200 || out["status"] == "error" {
			t.Fatalf("HTTP %d: %v", code, out)
		}
		want := []exReq{
			{"GET", "/rest/api/3/issue/ACME-5", "fields=issuetype,project,status,fixVersions,parent", ""},
			{"GET", "/rest/api/3/issue/ACME-1", "fields=issuetype,project", ""},
			{"GET", "/rest/api/3/project/ACME", "expand=issueTypes", ""},
			{"POST", "/rest/api/3/bulk/issues/move", "", moveBody},
			{"GET", "/rest/api/3/bulk/queue/777", "", ""},
			{"GET", "/rest/api/3/bulk/queue/777", "", ""},
			{"GET", "/rest/api/3/bulk/queue/777", "", ""},
			{"GET", "/rest/api/3/issue/ACME-5", "fields=issuetype,project,status,fixVersions,parent", ""},
		}
		if len(f.reqs) != len(want) {
			t.Fatalf("upstream saw %d requests %v, want %v", len(f.reqs), f.reqs, want)
		}
		for i := range want {
			if f.reqs[i] != want[i] {
				t.Errorf("request %d = %+v, want %+v", i, f.reqs[i], want[i])
			}
		}
		got, _ := json.Marshal(map[string]interface{}{
			"key": out["key"], "id": out["id"], "issue_type": out["issue_type"], "parent_key": out["parent_key"],
			"status_before": out["status_before"], "status_after": out["status_after"],
			"fix_versions": out["fix_versions"], "task_id": out["task_id"],
		})
		const wantOut = `{"fix_versions":["9.23.0"],"id":"10005","issue_type":{"id":"10001","name":"Task"},"key":"ACME-5","parent_key":"ACME-1","status_after":"Done","status_before":"In Review","task_id":"777"}`
		if string(got) != wantOut {
			t.Errorf("answer = %s\nwant      %s", got, wantOut)
		}
	})

	type refusal struct {
		body, rule string
		mutate     func(f *moveFake)
		reads      int // upstream requests expected before the refusal
	}
	setIssue := func(key, body string) func(f *moveFake) {
		return func(f *moveFake) { f.replies["GET /rest/api/3/issue/"+key] = []moveResp{{200, body}} }
	}
	refusals := map[string]refusal{
		"key out of scope":       {body: `{"key":"ABC-1","parent":"ACME-1"}`, rule: "constraint"},
		"parent out of scope":    {body: `{"key":"ACME-5","parent":"ABC-1"}`, rule: "constraint"},
		"malformed key":          {body: `{"key":"acme-1","parent":"ACME-1"}`, rule: "validation"},
		"malformed parent":       {body: `{"key":"ACME-5","parent":"ACME-1/x"}`, rule: "validation"},
		"parent other project":   {body: `{"key":"ACME-5","parent":"SUP-1"}`, rule: "constraint", reads: 2},
		"parent without project": {body: okConvert, rule: "constraint", reads: 2, mutate: setIssue("ACME-1", `{"id":"10100","fields":{"issuetype":{"hierarchyLevel":1}}}`)},
		"key not a sub-task": {body: okConvert, rule: "constraint", reads: 2, mutate: setIssue("ACME-5",
			`{"id":"10005","fields":{"issuetype":{"id":"10003","name":"Story","subtask":false},"project":{"key":"ACME"}}}`)},
		"key subtask absent": {body: okConvert, rule: "constraint", reads: 2, mutate: setIssue("ACME-5",
			`{"id":"10005","fields":{"issuetype":{"id":"10003","name":"Story"},"project":{"key":"ACME"}}}`)},
		"parent level 0": {body: okConvert, rule: "constraint", reads: 2, mutate: setIssue("ACME-1",
			`{"id":"10100","fields":{"issuetype":{"name":"Story","hierarchyLevel":0},"project":{"key":"ACME"}}}`)},
		"issue in an out-of-scope project": {body: okConvert, rule: "constraint", reads: 2, mutate: func(f *moveFake) {
			setIssue("ACME-5", strings.Replace(moveSubtask, `"project":{"key":"ACME"}`, `"project":{"key":"OPS"}`, 1))(f)
			setIssue("ACME-1", strings.Replace(moveEpic, `"project":{"key":"ACME"}`, `"project":{"key":"OPS"}`, 1))(f)
		}},
		"parent level absent": {body: okConvert, rule: "constraint", reads: 2, mutate: setIssue("ACME-1",
			`{"id":"10100","fields":{"issuetype":{"name":"Epic"},"project":{"key":"ACME"}}}`)},
	}
	for name, c := range refusals {
		t.Run("refusal/"+name, func(t *testing.T) {
			f := newMoveFake()
			if c.mutate != nil {
				c.mutate(f)
			}
			code, out := convertSubtask(t, f, c.body)
			if code != 403 || out["rule"] != c.rule {
				t.Errorf("HTTP %d rule %v, want 403 %s (%v)", code, out["rule"], c.rule, out)
			}
			if len(f.reqs) != c.reads || movePosts(f) != 0 {
				t.Errorf("upstream saw %v, want %d reads and no POST", f.reqs, c.reads)
			}
		})
	}

	type failure struct {
		body   string
		mutate func(f *moveFake)
		want   []string // substrings of the error text
		posted bool     // whether the move POST was sent
	}
	set := func(k string, rs ...moveResp) func(f *moveFake) {
		return func(f *moveFake) { f.replies[k] = rs }
	}
	queue := "GET /rest/api/3/bulk/queue/777"
	failures := map[string]failure{
		"other env":           {body: `{"key":"ACME-5","parent":"ACME-1","env":"corpo"}`, want: []string{`environment "prod" only`}},
		"key 404":             {mutate: set("GET /rest/api/3/issue/ACME-5", moveResp{404, `{"errorMessages":["Issue does not exist"]}`}), want: []string{"returned 404", "Issue does not exist"}},
		"parent 404":          {mutate: set("GET /rest/api/3/issue/ACME-1", moveResp{404, `{}`}), want: []string{"/rest/api/3/issue/ACME-1 returned 404"}},
		"project 404":         {mutate: set("GET /rest/api/3/project/ACME", moveResp{404, `{}`}), want: []string{"/rest/api/3/project/ACME returned 404"}},
		"key without project": {mutate: setIssue("ACME-5", `{"id":"10005","fields":{"issuetype":{"subtask":true}}}`), want: []string{"ACME-5 came back without fields.project"}},
		"parent without id":   {mutate: setIssue("ACME-1", `{"fields":{"issuetype":{"hierarchyLevel":1},"project":{"key":"ACME"}}}`), want: []string{"parent ACME-1 came back without its numeric id"}},
		"no issue types":      {mutate: set("GET /rest/api/3/project/ACME", moveResp{200, `{}`}), want: []string{"no standard issue type named Task"}},
		"only sub-task Task": {mutate: set("GET /rest/api/3/project/ACME", moveResp{200, `{"issueTypes":[{"id":"10009","name":"Task","subtask":true}]}`}),
			want: []string{"no standard issue type named Task"}},
		"Task without id": {mutate: set("GET /rest/api/3/project/ACME", moveResp{200, `{"issueTypes":[{"id":"","name":"Task","subtask":false}]}`}),
			want: []string{"no standard issue type named Task"}},
		"move 400": {mutate: set("POST /rest/api/3/bulk/issues/move", moveResp{400, `{"errors":{"x":"bad mapping"}}`}),
			want: []string{"/rest/api/3/bulk/issues/move returned 400", "bad mapping"}, posted: true},
		"empty taskId": {mutate: set("POST /rest/api/3/bulk/issues/move", moveResp{201, `{"taskId":""}`}), want: []string{"no usable taskId"}, posted: true},
		"poll 404":     {mutate: set(queue, moveResp{404, `{}`}), want: []string{"bulk task 777: polling failed", "returned 404"}, posted: true},
		"poll 500 after RUNNING": {mutate: set(queue, moveResp{200, `{"status":"RUNNING"}`}, moveResp{500, `oops`}),
			want: []string{"bulk task 777: polling failed (last status RUNNING)", "returned 500"}, posted: true},
		"FAILED":           {mutate: set(queue, queued("RUNNING", "FAILED")...), want: []string{`bulk task 777 ended with status "FAILED"`}, posted: true},
		"CANCELLED":        {mutate: set(queue, queued("CANCELLED")...), want: []string{`bulk task 777 ended with status "CANCELLED"`}, posted: true},
		"CANCEL_REQUESTED": {mutate: set(queue, queued("CANCEL_REQUESTED")...), want: []string{`bulk task 777 ended with status "CANCEL_REQUESTED"`}, posted: true},
		"DEAD":             {mutate: set(queue, queued("DEAD")...), want: []string{`bulk task 777 ended with status "DEAD"`}, posted: true},
		"unknown status":   {mutate: set(queue, queued("PAUSED")...), want: []string{`bulk task 777 ended with status "PAUSED"`}, posted: true},
		"COMPLETE failed array": {mutate: set(queue, moveResp{200, `{"status":"COMPLETE","failedAccessibleIssues":[{"key":"ACME-5"}]}`}),
			want: []string{"bulk task 777: COMPLETE with failed issues", "ACME-5"}, posted: true},
		"COMPLETE failed object": {mutate: set(queue, moveResp{200, `{"status":"COMPLETE","failedAccessibleIssues":{"10005":["no permission"]}}`}),
			want: []string{"bulk task 777: COMPLETE with failed issues", "no permission"}, posted: true},
		"COMPLETE invalid count": {mutate: set(queue, moveResp{200, `{"status":"COMPLETE","invalidOrInaccessibleIssueCount":1}`}),
			want: []string{"bulk task 777: COMPLETE with failed issues", "1 invalid or inaccessible"}, posted: true},
		"re-read wrong type": {mutate: set("GET /rest/api/3/issue/ACME-5", moveResp{200, moveSubtask}),
			want: []string{"bulk task 777 completed, but ACME-5 is now type \"Sub-task\"", "not Task (id 10001) under ACME-1"}, posted: true},
		"re-read wrong parent": {mutate: set("GET /rest/api/3/issue/ACME-5", moveResp{200, moveSubtask}, moveResp{200, strings.Replace(moveMoved, `"ACME-1"`, `"ACME-9"`, 1)}),
			want: []string{"bulk task 777 completed, but ACME-5", `under "ACME-9"`}, posted: true},
		"re-read 404": {mutate: set("GET /rest/api/3/issue/ACME-5", moveResp{200, moveSubtask}, moveResp{404, `{}`}),
			want: []string{"bulk task 777 completed, but re-reading ACME-5 failed"}, posted: true},
	}
	for name, c := range failures {
		t.Run("failure/"+name, func(t *testing.T) {
			f := newMoveFake()
			if c.mutate != nil {
				c.mutate(f)
			}
			body := c.body
			if body == "" {
				body = okConvert
			}
			code, out := convertSubtask(t, f, body)
			msg, _ := out["error"].(string)
			if code != 200 || out["status"] != "error" || out["key"] != nil {
				t.Fatalf("HTTP %d %v, want the status:error body", code, out)
			}
			for _, w := range c.want {
				if !strings.Contains(msg, w) {
					t.Errorf("error %q lacks %q", msg, w)
				}
			}
			if got := movePosts(f) == 1; got != c.posted {
				t.Errorf("move POST sent = %v, want %v (%v)", got, c.posted, f.reqs)
			}
		})
	}

	t.Run("failure/wait limit", func(t *testing.T) {
		fastMoveWait(t, time.Millisecond, 20*time.Millisecond)
		f := newMoveFake()
		f.replies[queue] = queued("RUNNING")
		start := time.Now()
		_, out := convertSubtask(t, f, okConvert)
		msg, _ := out["error"].(string)
		if out["status"] != "error" || !strings.Contains(msg, "bulk task 777 still RUNNING after 20ms; the move may still finish") {
			t.Errorf("answer %v", out)
		}
		if polls := f.calls[queue]; polls < 2 || time.Since(start) > 5*time.Second {
			t.Errorf("polled %d times in %s", polls, time.Since(start))
		}
	})

	successes := map[string]func(f *moveFake){
		"failed []":       set(queue, moveResp{200, `{"status":"COMPLETE","failedAccessibleIssues":[]}`}),
		"failed {}":       set(queue, moveResp{200, `{"status":"COMPLETE","failedAccessibleIssues":{}}`}),
		"failed null":     set(queue, moveResp{200, `{"status":"COMPLETE","failedAccessibleIssues":null}`}),
		"failed absent":   set(queue, moveResp{200, `{"status":"COMPLETE"}`}),
		"numeric taskId":  set("POST /rest/api/3/bulk/issues/move", moveResp{201, `{"taskId":777}`}),
		"first poll done": set(queue, queued("COMPLETE")...),
	}
	for name, mutate := range successes {
		t.Run("success/"+name, func(t *testing.T) {
			f := newMoveFake()
			mutate(f)
			code, out := convertSubtask(t, f, okConvert)
			if code != 200 || out["status"] == "error" || out["task_id"] != "777" || out["parent_key"] != "ACME-1" {
				t.Errorf("HTTP %d %v", code, out)
			}
		})
	}
}
