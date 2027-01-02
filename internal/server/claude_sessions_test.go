package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const claudeOps = "operations:\n" +
	"  claude.session_usage:\n    connector: claude-sessions\n    site: claude\n    method: USAGE\n" +
	"    params:\n" +
	"      start: {type: string, required: true, maxlen: 40, pattern: '^[0-9T:.+Z-]+$', format: rfc3339}\n" +
	"      end: {type: string, required: true, maxlen: 40, pattern: '^[0-9T:.+Z-]+$', format: rfc3339}\n" +
	"    response:\n      allow_fields: [start, end, rows]\n"

func claudeHarness(t *testing.T) (*credHarness, string) {
	t.Helper()
	root := t.TempDir()
	p := filepath.Join(root, "C--dev-acme", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"assistant","timestamp":"2027-01-01T01:00:00Z","message":{"id":"m1","model":"opus","content":[{"type":"text","text":"secret words"},{"type":"tool_use","id":"t1","name":"Bash","input":{}}],"usage":{"input_tokens":3,"output_tokens":4,"cache_read_input_tokens":5,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":4}}}}` + "\n"
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	mt := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	site := "      claude:\n        default_env: local\n        environments:\n          local:\n" +
		"            transcripts_root: '" + filepath.ToSlash(root) + "'\n" +
		"            include: ['C--dev-acme*']\n            exclude: ['C--dev-acme-dev-tools*']\n"
	h := newCredHarness(t, map[string]string{"w": site}, []string{"claude.session_usage"}, claudeOps)
	return h, root
}

func claudeCall(t *testing.T, h *credHarness, query, start, end string) (int, string) {
	t.Helper()
	body := map[string]interface{}{}
	if start != "-" {
		body["start"] = start
	}
	if end != "-" {
		body["end"] = end
	}
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/claude.session_usage"+query, strings.NewReader(string(b)))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestSessionUsageOp(t *testing.T) {
	h, root := claudeHarness(t)
	const s, e = "2027-01-01T00:00:00Z", "2027-01-02T00:00:00Z"

	code, body := claudeCall(t, h, "", s, e)
	if code != 200 {
		t.Fatalf("granted call: %d %s", code, body)
	}
	var out struct {
		Start, End string
		Rows       []map[string]interface{}
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Start != s || out.End != e || len(out.Rows) != 1 {
		t.Fatalf("reply = %s", body)
	}
	row := out.Rows[0]
	models, _ := row["models"].(map[string]interface{})
	opus, _ := models["opus"].(map[string]interface{})
	want := map[string]float64{"calls": 1, "input": 3, "output": 4, "cache_read": 5, "cache_creation": 6, "cache_creation_5m": 2, "cache_creation_1h": 4}
	for k, v := range want {
		if opus[k] != v {
			t.Errorf("opus %s = %v, want %v (%s)", k, opus[k], v, body)
		}
	}
	tools, _ := row["tools"].(map[string]interface{})
	if row["session"] != "s1" || row["agent"] != "" || row["project"] != "C--dev-acme" || tools["Bash"] != float64(1) ||
		row["first"] != "2027-01-01T01:00:00Z" || row["last"] != "2027-01-01T01:00:00Z" || row["compactions"] != float64(0) {
		t.Errorf("row = %v", row)
	}
	if strings.Contains(body, "secret words") || strings.Contains(body, filepath.ToSlash(root)) || strings.Contains(body, strings.ReplaceAll(root, `\`, `\\`)) {
		t.Errorf("reply leaks text or path: %s", body)
	}

	for _, q := range []string{"", "?dry_run=true"} {
		for _, c := range []struct{ name, start, end, rule string }{
			{"missing start", "-", e, "validation"},
			{"missing end", s, "-", "validation"},
			{"bad start", "not-a-date", e, "validation"},
			{"bad end", s, "not-a-date", "validation"},
			{"impossible date", "2027-02-30T00:00:00Z", "2027-03-01T00:00:00Z", "validation"},
			{"end equals start", s, s, "constraint"},
			{"reversed", e, s, "constraint"},
			{"over 192h", s, "2027-01-09T00:00:01Z", "constraint"},
		} {
			code, body := claudeCall(t, h, q, c.start, c.end)
			if code != 403 || !strings.Contains(body, `"rule":"`+c.rule+`"`) {
				t.Errorf("%s%s: %d %s, want 403 rule %s", c.name, q, code, body, c.rule)
			}
		}
		for _, c := range []struct{ name, start, end string }{
			{"exactly 192h", s, "2027-01-09T00:00:00Z"},
			{"offset form", "2027-01-01T02:00:00+02:00", "2027-01-02T02:00:00+02:00"},
		} {
			if code, body := claudeCall(t, h, q, c.start, c.end); code != 200 {
				t.Errorf("%s%s: %d %s", c.name, q, code, body)
			}
		}
	}
}

// deadlineRecorder records the write deadline executeOp sets.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error { d.deadline = t; return nil }

func TestSessionUsageOpWriteDeadlineAndError(t *testing.T) {
	h, root := claudeHarness(t)
	body := `{"start":"2027-01-01T00:00:00Z","end":"2027-01-02T00:00:00Z"}`
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/claude.session_usage", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	before := time.Now()
	h.s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("call: %d %s", w.Code, w.Body.String())
	}
	if d := w.deadline.Sub(before); d < claudeSessionsWriteLimit || d > claudeSessionsWriteLimit+10*time.Second {
		t.Errorf("write deadline %v after the call, want %v", d, claudeSessionsWriteLimit)
	}

	// an unreadable root is an error reply that names no path
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	code, out := claudeCall(t, h, "", "2027-01-01T00:00:00Z", "2027-01-02T00:00:00Z")
	if code != 200 || !strings.Contains(out, `"status":"error"`) || !strings.Contains(out, "cannot read transcripts_root") {
		t.Fatalf("missing root: %d %s", code, out)
	}
	if strings.Contains(out, filepath.ToSlash(root)) || strings.Contains(out, strings.ReplaceAll(root, `\`, `\\`)) || strings.Contains(out, filepath.Base(root)) {
		t.Errorf("error reply names the path: %s", out)
	}
}
