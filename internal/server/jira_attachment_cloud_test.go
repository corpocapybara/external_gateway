package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// EG0082: Jira Cloud download, per-op cap and the filename lookup.
// Design docs/design/EG0082-jira-cloud-attachment-media.md §Test plan.

// attOpsWith builds the jira.att op with extra op fields and a params block.
func attOpsWith(fields, params string) string {
	return "operations:\n" +
		"  jira.att:\n    connector: http-rest\n    site: jira\n    method: GET\n    path: /x\n" +
		"    jira_attachment_content: true\n" + fields + "    params:\n" + params
}

const (
	attKeyReq     = "      key: {type: string, required: true}\n"
	attBothOpt    = attKeyReq + "      id: {type: string}\n      filename: {type: string, maxlen: 255}\n"
	attCloud      = "    jira_attachment_api: cloud\n"
	cloudDLPrefix = "/rest/api/3/attachment/content/"
	cloudDL10     = cloudDLPrefix + "10?redirect=false"
)

func newAttHarnessOps(t *testing.T, env, ops string) *credHarness {
	t.Helper()
	h := newCredHarness(t, map[string]string{"ws1": attSite(env)}, []string{"jira.att"}, ops)
	h.store.Set("ws1", "jira", []byte(" s3cr3t\n"))
	return h
}

// attCallBody posts a raw body, so absent and empty params can be sent.
func attCallBody(t *testing.T, h *credHarness, body map[string]interface{}) (int, map[string]interface{}) {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/ws1/op/jira.att", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	var out map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("reply not JSON (%d): %s", w.Code, w.Body.String())
	}
	return w.Code, out
}

func wantContent(t *testing.T, code int, out map[string]interface{}, want []byte) {
	t.Helper()
	if code != 200 || out["encoding"] != "base64" {
		t.Fatalf("want a base64 reply, got %d %v", code, out["error"])
	}
	got, err := base64.StdEncoding.DecodeString(out["content"].(string))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("content differs (%v): %d bytes, want %d", err, len(got), len(want))
	}
}

func TestJiraAttachmentParamChoice(t *testing.T) {
	const exactlyOne = "give exactly one of id or filename"
	cases := []struct {
		name   string
		body   map[string]interface{}
		errTxt string // "" = served
	}{
		{"neither", map[string]interface{}{"key": "PROJ-1"}, exactlyOne},
		{"both", map[string]interface{}{"key": "PROJ-1", "id": "10", "filename": "f.png"}, exactlyOne},
		{"filename empty alone", map[string]interface{}{"key": "PROJ-1", "filename": ""}, exactlyOne},
		{"both empty", map[string]interface{}{"key": "PROJ-1", "id": "", "filename": ""}, exactlyOne},
		{"id, filename empty", map[string]interface{}{"key": "PROJ-1", "id": "10", "filename": ""}, ""},
		{"id empty, filename", map[string]interface{}{"key": "PROJ-1", "id": "", "filename": "f.png"}, ""},
		{"id not numeric", map[string]interface{}{"key": "PROJ-1", "id": "12a"}, "parameter id must match"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newMockJira(t, false)
			m.issueBody = issueJSON("PROJ-1", attEntry{ID: "10", Filename: "f.png", MimeType: "image/png"})
			m.dlCT, m.dlBody = "image/png", pngBytes
			h := newAttHarnessOps(t, bearerEnv(m.srv.URL), attOpsWith(attCloud, attBothOpt))
			code, out := attCallBody(t, h, c.body)
			if c.errTxt != "" {
				wantError(t, code, out, c.errTxt)
				wantRequests(t, m)
				return
			}
			wantContent(t, code, out, pngBytes)
			wantRequests(t, m, issueURI, cloudDL10)
		})
	}
}

func TestJiraAttachmentCloudRoundTrip(t *testing.T) {
	m := newMockJira(t, false)
	m.issueBody = issueJSON("PROJ-1", attEntry{ID: "10", Filename: "a b.png", MimeType: "image/png", Size: len(pngBytes)})
	m.dlCT, m.dlBody = "image/png", pngBytes
	h := newAttHarnessOps(t, bearerEnv(m.srv.URL+"/"), attOpsWith(attCloud, attBothOpt))
	code, out := attCallBody(t, h, map[string]interface{}{"key": "PROJ-1", "id": "10"})
	wantContent(t, code, out, pngBytes)
	wantRequests(t, m, issueURI, cloudDL10)
	if len(m.auths) != 2 || m.auths[0] != "Bearer s3cr3t" || m.auths[1] != "Bearer s3cr3t" {
		t.Fatalf("Authorization = %q, want the bearer on both requests", m.auths)
	}
}

func TestJiraAttachmentCloudRedirects(t *testing.T) {
	for _, status := range []int{302, 303, 307} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			other := newMockJira(t, false)
			m := newMockJira(t, false)
			m.issueBody = issueJSON("PROJ-1", attEntry{ID: "10", Filename: "f.png", MimeType: "image/png"})
			m.dlStatus, m.dlLocation = status, other.srv.URL+"/file/x/binary"
			h := newAttHarnessOps(t, bearerEnv(m.srv.URL), attOpsWith(attCloud, attBothOpt))
			code, out := attCallBody(t, h, map[string]interface{}{"key": "PROJ-1", "id": "10"})
			wantError(t, code, out, fmt.Sprintf("download returned status %d", status))
			wantRequests(t, m, issueURI, cloudDL10)
			wantRequests(t, other)
		})
	}
}

func TestJiraAttachmentCloudShared(t *testing.T) {
	cases := []struct {
		name    string
		att     attEntry
		dlSt    int
		dlCT    string
		refusal string // 403 detail
		errTxt  string // status-error text
		wantDL  bool
	}{
		{"id not on issue", attEntry{ID: "11", Filename: "f.png", MimeType: "image/png"}, 200, "image/png", "attachment 10 is not on issue PROJ-1", "", false},
		{"disallowed type", attEntry{ID: "10", Filename: "f.zip", MimeType: "application/zip"}, 200, "", `"application/zip" is not served`, "", false},
		{"listed size over cap", attEntry{ID: "10", Filename: "f.png", MimeType: "image/png", Size: 1048577}, 200, "image/png", "1048577 bytes; the limit is 1048576", "", false},
		{"pdf listed, png served", attEntry{ID: "10", Filename: "f.pdf", MimeType: "application/pdf"}, 200, "image/png", "", "expected pdf", true},
		{"download 404", attEntry{ID: "10", Filename: "f.png", MimeType: "image/png"}, 404, "image/png", "", "download returned status 404", true},
		{"no content type", attEntry{ID: "10", Filename: "f.png", MimeType: "image/png"}, 200, "", "", "", true},
		{"filename dotdot served by id", attEntry{ID: "10", Filename: "..", MimeType: "image/png"}, 200, "image/png", "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newMockJira(t, false)
			m.issueBody = issueJSON("PROJ-1", c.att)
			m.dlStatus, m.dlCT, m.dlBody = c.dlSt, c.dlCT, pngBytes
			h := newAttHarnessOps(t, bearerEnv(m.srv.URL), attOpsWith(attCloud, attBothOpt))
			code, out := attCallBody(t, h, map[string]interface{}{"key": "PROJ-1", "id": "10"})
			switch {
			case c.refusal != "":
				wantRefusal(t, code, out, c.refusal)
			case c.errTxt != "":
				wantError(t, code, out, c.errTxt)
			default:
				wantContent(t, code, out, pngBytes)
			}
			if c.wantDL {
				wantRequests(t, m, issueURI, cloudDL10)
			} else {
				wantRequests(t, m, issueURI)
			}
		})
	}
}

func TestJiraAttachmentServerExplicit(t *testing.T) {
	m := newMockJira(t, false)
	m.issueBody = issueJSON("PROJ-1", attEntry{ID: "10", Filename: "f.png", MimeType: "image/png"})
	m.dlCT, m.dlBody = "image/png", pngBytes
	h := newAttHarnessOps(t, bearerEnv(m.srv.URL), attOpsWith("    jira_attachment_api: server\n", attBothOpt))
	code, out := attCallBody(t, h, map[string]interface{}{"key": "PROJ-1", "id": "10"})
	wantContent(t, code, out, pngBytes)
	wantRequests(t, m, issueURI, "/secure/attachment/10/f.png")
}

func TestJiraAttachmentByFilename(t *testing.T) {
	png := func(id, name string) attEntry { return attEntry{ID: id, Filename: name, MimeType: "image/png"} }
	cases := []struct {
		name, fields, filename string
		atts                   []attEntry
		refusal, errTxt, dl    string // dl: the expected download URI, "" = none
	}{
		{"cloud match", attCloud, "b.png", []attEntry{png("10", "a.png"), png("11", "b.png")}, "", "", cloudDLPrefix + "11?redirect=false"},
		{"no match", attCloud, "c.png", []attEntry{png("10", "a.png")}, `no attachment named "c.png" on issue PROJ-1`, "", ""},
		{"duplicates", attCloud, "d.png", []attEntry{png("11", "d.png"), png("10", "x.png"), png("12", "d.png")},
			`2 attachments named "d.png" on issue PROJ-1 (ids "11", "12"); call with id`, "", ""},
		{"case differs, no match", attCloud, "A.PNG", []attEntry{png("10", "a.png")}, `no attachment named "A.PNG"`, "", ""},
		{"case differs, not a duplicate", attCloud, "a.png", []attEntry{png("10", "a.png"), png("11", "A.PNG")}, "", "", cloudDL10},
		{"server match escaped", "", "a b ü.png", []attEntry{png("10", "a b ü.png")}, "", "", "/secure/attachment/10/a%20b%20%C3%BC.png"},
		{"upstream id not numeric, cloud", attCloud, "e.png", []attEntry{png("1/../2", "e.png")}, "", `attachment id "1/../2" from Jira is not numeric`, ""},
		{"upstream id not numeric, server", "", "e.png", []attEntry{png("1/../2", "e.png")}, "", `attachment id "1/../2" from Jira is not numeric`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newMockJira(t, false)
			m.issueBody = issueJSON("PROJ-1", c.atts...)
			m.dlCT, m.dlBody = "image/png", pngBytes
			h := newAttHarnessOps(t, bearerEnv(m.srv.URL), attOpsWith(c.fields, attBothOpt))
			code, out := attCallBody(t, h, map[string]interface{}{"key": "PROJ-1", "filename": c.filename})
			switch {
			case c.refusal != "":
				wantRefusal(t, code, out, c.refusal)
			case c.errTxt != "":
				wantError(t, code, out, c.errTxt)
			default:
				wantContent(t, code, out, pngBytes)
			}
			if c.dl != "" {
				wantRequests(t, m, issueURI, c.dl)
			} else {
				wantRequests(t, m, issueURI)
			}
		})
	}
}

func TestJiraAttachmentPerOpCap(t *testing.T) {
	cap10 := attCloud + "    jira_attachment_max_bytes: 10485760\n"
	cap1k := attCloud + "    jira_attachment_max_bytes: 1024\n"
	cases := []struct {
		name, fields string
		listed       interface{}
		body         []byte
		issueBody    string // overrides the issue JSON when set
		refusal      string
		errTxt       string
		wantDL       bool
	}{
		{"10 MB op serves 2 MB", cap10, 2 << 20, bytes.Repeat([]byte{0x89}, 2<<20), "", "", "", true},
		{"10 MB op refuses listed over cap", cap10, 10485761, pngBytes, "", "10485761 bytes; the limit is 10485760", "", false},
		{"10 MB op errors on body over cap", cap10, 10, bytes.Repeat([]byte{1}, 10485761), "", "", "response exceeds 10485760 bytes", true},
		{"10 MB op keeps the 1 MB issue cap", cap10, nil, pngBytes, string(bytes.Repeat([]byte{'a'}, 1048577)), "", "response exceeds 1048576 bytes", false},
		{"1 KB op serves 1024", cap1k, 1024, bytes.Repeat([]byte{2}, 1024), "", "", "", true},
		{"1 KB op refuses listed 1025", cap1k, 1025, pngBytes, "", "1025 bytes; the limit is 1024", "", false},
		{"1 KB op errors on 1025-byte body", cap1k, 10, bytes.Repeat([]byte{3}, 1025), "", "", "response exceeds 1024 bytes", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newMockJira(t, false)
			m.issueBody = issueJSON("PROJ-1", attEntry{ID: "10", Filename: "f.png", MimeType: "image/png", Size: c.listed})
			if c.issueBody != "" {
				m.issueBody = c.issueBody
			}
			m.dlCT, m.dlBody = "image/png", c.body
			h := newAttHarnessOps(t, bearerEnv(m.srv.URL), attOpsWith(c.fields, attBothOpt))
			code, out := attCallBody(t, h, map[string]interface{}{"key": "PROJ-1", "id": "10"})
			switch {
			case c.refusal != "":
				wantRefusal(t, code, out, c.refusal)
			case c.errTxt != "":
				wantError(t, code, out, c.errTxt)
			default:
				wantContent(t, code, out, c.body)
			}
			if c.wantDL {
				wantRequests(t, m, issueURI, cloudDL10)
			} else {
				wantRequests(t, m, issueURI)
			}
		})
	}
}
