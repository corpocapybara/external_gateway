package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"

	"github.com/external_gateway/internal/connectors/email/emailtest"
)

const hotmailSearchOps = "operations:\n" +
	"  hotmail.search:\n    connector: email\n    site: hotmail\n    params:\n" +
	"      env:\n        type: string\n        required: true\n" +
	"      mailbox:\n        type: string\n        default: INBOX\n" +
	"      criteria:\n        type: string\n" +
	"      text:\n        type: string\n        maxlen: 200\n" +
	"    response:\n      allow_fields:\n        - messages[].uid\n        - messages[].subject\n"

// TestEmailSearchText: the search op passes `text` to the connector's IMAP
// SEARCH TEXT and refuses a text the connector would not send (EG0105).
func TestEmailSearchText(t *testing.T) {
	tl := testEmailTLS(t)
	srv := emailtest.StartIMAP(t, emailtest.IMAPOptions{TLS: tl.Server, ValidToken: "tok"})
	user, err := srv.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
	if err != nil {
		t.Fatal(err)
	}
	mb, _ := user.GetMailbox("INBOX")
	inbox := mb.(*memory.Mailbox)
	inbox.Messages = nil
	for _, m := range [][2]string{{"receipt", "Suma 43,99 PLN"}, {"other", "Suma 12,00 PLN"}} {
		raw := "From: a@example.com\r\nTo: me@example.com\r\nSubject: " + m[0] + "\r\n\r\n" + m[1] + "\r\n"
		if err := inbox.CreateMessage(nil, time.Now(), strings.NewReader(raw)); err != nil {
			t.Fatal(err)
		}
	}

	env := "            host: 127.0.0.1\n            imap_port: " + strconv.Itoa(srv.Port) + "\n" +
		"            smtp_port: " + strconv.Itoa(emailtest.ClosedPort(t)) + "\n" +
		"            user: me@example.com\n            auth:\n              type: oauth2\n" +
		"            secret_ref: secret://w/hotmail\n"
	h := newCredHarness(t, map[string]string{"w": "      hotmail:\n        environments:\n          prod:\n" + env},
		[]string{"hotmail.search"}, hotmailSearchOps)
	h.s.emailRootCAs = tl.Roots
	h.store.Set("w", "hotmail", []byte("tok"))

	call := func(body string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/hotmail.search", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+credAgentTok)
		w := httptest.NewRecorder()
		h.s.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}

	code, body := call(`{"env":"prod","text":"43,99"}`)
	if code != 200 || strings.Contains(body, `"status":"error"`) || !strings.Contains(body, "receipt") || strings.Contains(body, "other") {
		t.Fatalf("text hit: %d %s; want 200 with only receipt", code, body)
	}
	before := srv.AuthAttempts()
	for _, bad := range []string{`"a\r\nb"`, `""`, `"   "`} {
		code, body = call(`{"env":"prod","text":` + bad + `}`)
		// An op error is the gateway's error envelope (status "error"), never a result.
		if !strings.Contains(body, `"status":"error"`) || !strings.Contains(body, `"error":"text `) || strings.Contains(body, "messages") {
			t.Fatalf("text %s: %d %s; want an op error naming text", bad, code, body)
		}
	}
	if n := srv.AuthAttempts(); n != before {
		t.Fatalf("refused texts reached IMAP: %d auth attempts, want %d", n, before)
	}

	// A non-string text is refused by the server itself, not dropped (the
	// registry's type check would stop it first over HTTP, so call it directly).
	ws := h.s.cfg().Workspaces["w"]
	op, _ := h.s.registry().Get("hotmail.search")
	for _, v := range []interface{}{43.99, []interface{}{"43,99"}} {
		_, _, err := h.s.executeEmailConnector(&ws, op, map[string]interface{}{"env": "prod", "text": v}, "w")
		if err == nil || err.Error() != "text must be a string" {
			t.Fatalf("text %v: err = %v, want text must be a string", v, err)
		}
	}
}
