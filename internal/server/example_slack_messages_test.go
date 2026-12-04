package server

import (
	"encoding/json"
	"testing"

	"github.com/external_gateway/internal/policy"
)

// TestExampleSlackMessagesShapesFilesAndAttachments: the example slack.messages
// keeps file metadata and legacy attachments' text, nothing else (EG0086).
func TestExampleSlackMessagesShapesFilesAndAttachments(t *testing.T) {
	reg, err := policy.NewRegistry("../../config.example/operations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	op := reg.Operations["slack.messages"]
	if op == nil {
		t.Fatal("slack.messages is not declared")
	}
	body := []byte(`{"ok":true,"messages":[
		{"ts":"1.1","text":"see file","user":"U1","reply_count":2,"type":"message",
		 "files":[{"id":"F1","name":"a.png","title":"A","mimetype":"image/png","filetype":"png","size":10,
		           "permalink":"https://x/p","url_private":"https://files.slack.com/x","url_private_download":"https://files.slack.com/d"}]},
		{"ts":"1.2","text":"a link","user":"U2","reply_count":0,
		 "attachments":[{"fallback":"fb","title":"T","title_link":"https://t","text":"body","pretext":"pre",
		                 "from_url":"https://f","service_name":"svc","author_name":"auth","image_bytes":123}]}]}`)
	var out struct {
		Messages []map[string]interface{} `json:"messages"`
	}
	if err := json.Unmarshal(shapeResponse(200, body, op.Response.AllowFields), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Messages) != 2 {
		t.Fatalf("messages = %v", out.Messages)
	}
	m0, m1 := out.Messages[0], out.Messages[1]
	for _, k := range []string{"ts", "text", "user", "reply_count"} {
		if m0[k] == nil || m1[k] == nil {
			t.Errorf("message field %s dropped: %v / %v", k, m0, m1)
		}
	}
	if _, ok := m0["type"]; ok {
		t.Error("unlisted message field type kept")
	}
	files, _ := m0["files"].([]interface{})
	if len(files) != 1 {
		t.Fatalf("files = %v", m0["files"])
	}
	f := files[0].(map[string]interface{})
	for _, k := range []string{"id", "name", "title", "mimetype", "filetype", "size", "permalink"} {
		if f[k] == nil {
			t.Errorf("files[].%s dropped", k)
		}
	}
	for _, k := range []string{"url_private", "url_private_download"} {
		if _, ok := f[k]; ok {
			t.Errorf("files[].%s kept", k)
		}
	}
	atts, _ := m1["attachments"].([]interface{})
	if len(atts) != 1 {
		t.Fatalf("attachments = %v", m1["attachments"])
	}
	a := atts[0].(map[string]interface{})
	for _, k := range []string{"fallback", "title", "title_link", "text", "pretext", "from_url", "service_name", "author_name"} {
		if a[k] == nil {
			t.Errorf("attachments[].%s dropped", k)
		}
	}
	if _, ok := a["image_bytes"]; ok {
		t.Error("attachments[].image_bytes kept")
	}
}
