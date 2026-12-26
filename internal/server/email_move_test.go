package server

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/emersion/go-imap/backend/memory"

	"github.com/external_gateway/internal/config"
	"github.com/external_gateway/internal/connectors/email/emailtest"
	"github.com/external_gateway/internal/policy"
)

const (
	emailMoveOps = "operations:\n  hotmail.move:\n    connector: email\n    site: hotmail\n    params:\n" +
		"      env: {type: string, required: true}\n      mailbox: {type: string, required: true}\n" +
		"      uid: {type: int, min: 1, max: 4294967295, required: true}\n" +
		"      message_id: {type: string, maxlen: 998, required: true}\n"
	trashOnly = "      destination: {type: enum, values: [Trash], required: true}\n"
	// emailMoveBody moves the memory backend's only mail, INBOX uid 6 from contact@example.org.
	emailMoveBody = `{"env":"prod","mailbox":"INBOX","uid":6,"message_id":"<0000000@localhost/>","destination":"Trash"}`
)

// emailMoveHarness serves hotmail.move, whose destination param is destYAML, under
// the workspace policy lines (six spaces deep), against an IMAP fake with a
// Trash mailbox.
func emailMoveHarness(t *testing.T, destYAML, policyYAML string) (*credHarness, *emailtest.IMAPServer) {
	t.Helper()
	return emailMoveHarnessOps(t, emailMoveOps+destYAML, "Trash", policyYAML)
}

// emailMoveHarnessOps serves the ops hotmail.move and gmail.move of opsYAML, both
// sites on one IMAP fake with the mailbox trash; moreGrants are further ops of
// opsYAML the agent may call.
func emailMoveHarnessOps(t *testing.T, opsYAML, trash, policyYAML string, moreGrants ...string) (*credHarness, *emailtest.IMAPServer) {
	t.Helper()
	imap := emailtest.StartIMAP(t, emailtest.IMAPOptions{TLS: testEmailTLS(t).Server, ValidToken: "tok"})
	user, err := imap.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := user.CreateMailbox(trash); err != nil {
		t.Fatal(err)
	}
	var ws string
	for _, site := range []string{"hotmail", "gmail"} {
		ws += "      " + site + ":\n        environments:\n          prod:\n" +
			"            host: 127.0.0.1\n            imap_port: " + strconv.Itoa(imap.Port) + "\n" +
			"            user: me@example.com\n            auth:\n              type: oauth2\n" +
			"            secret_ref: secret://w/hotmail\n"
	}
	if policyYAML != "" {
		ws += "    policy:\n" + policyYAML
	}
	h := newCredHarness(t, map[string]string{"w": ws}, append([]string{"hotmail.move", "gmail.move"}, moreGrants...), opsYAML)
	h.s.emailRootCAs = testEmailTLS(t).Roots
	h.store.Set("w", "hotmail", []byte("tok"))
	return h, imap
}

// postEmailMove returns the HTTP code and reply of hotmail.move.
func postEmailMove(t *testing.T, h *credHarness, body string) (int, map[string]interface{}) {
	t.Helper()
	return postEmailOp(t, h, "hotmail.move", body)
}

// postEmailOp returns the HTTP code and reply of op, an error reply included.
func postEmailOp(t *testing.T, h *credHarness, op, body string) (int, map[string]interface{}) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/workspaces/w/op/"+op, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+credAgentTok)
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, r)
	var out map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v in %s", err, w.Body.String())
	}
	return w.Code, out
}

// boxSizes returns how many mails INBOX and Trash hold.
func boxSizes(t *testing.T, imap *emailtest.IMAPServer) [2]int {
	t.Helper()
	user, err := imap.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
	if err != nil {
		t.Fatal(err)
	}
	var n [2]int
	for i, name := range []string{"INBOX", "Trash"} {
		mb, err := user.GetMailbox(name)
		if err != nil {
			t.Fatal(err)
		}
		n[i] = len(mb.(*memory.Mailbox).Messages)
	}
	return n
}

func assertNotMoved(t *testing.T, imap *emailtest.IMAPServer) {
	t.Helper()
	if n := boxSizes(t, imap); n != [2]int{1, 0} {
		t.Errorf("INBOX and Trash hold %v mails, want [1 0]", n)
	}
}

func TestEmailMoveOp(t *testing.T) {
	h, imap := emailMoveHarness(t, trashOnly, "")

	for _, tc := range []struct{ name, from, to, rule, detail string }{
		{"wrong message_id", "0000000", "other", "", "message_id does not match the message at uid 6 in INBOX"},
		{"missing uid", `"uid":6`, `"uid":7`, "", "message uid 7 not found"},
		{"empty message_id", "<0000000@localhost/>", "", "", "message_id parameters required"},
		{"empty mailbox", "INBOX", "", "", "mailbox, destination and message_id parameters required"},
		{"other destination", "Trash", "INBOX", "validation", "destination"},
		{"no env", `"env":"prod",`, "", "validation", "env"},
		{"no mailbox", `"mailbox":"INBOX",`, "", "validation", "mailbox"},
		{"no uid", `"uid":6,`, "", "validation", "uid"},
		{"no message_id", `"message_id":"<0000000@localhost/>",`, "", "validation", "message_id"},
		{"no destination", `,"destination":"Trash"`, "", "validation", "destination"},
		{"uid 0", `"uid":6`, `"uid":0`, "validation", "uid"},
		{"fractional uid", `"uid":6`, `"uid":6.5`, "validation", "uid"},
		{"uid as text", `"uid":6`, `"uid":"6"`, "validation", "uid"},
		{"uid over 32 bits", `"uid":6`, `"uid":4294967302`, "validation", "uid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(emailMoveBody, tc.from, tc.to, 1)
			if body == emailMoveBody {
				t.Fatal("the case changed nothing")
			}
			code, out := postEmailMove(t, h, body)
			if tc.rule != "" {
				if detail, _ := out["detail"].(string); code != 403 || out["rule"] != tc.rule || !strings.Contains(detail, tc.detail) {
					t.Errorf("got %d %v, want 403 rule %s naming %s", code, out, tc.rule, tc.detail)
				}
			} else if msg, _ := out["error"].(string); code != 200 || out["status"] != "error" || !strings.Contains(msg, tc.detail) {
				t.Errorf(`got %d %v, want 200 "status":"error" with %q`, code, out, tc.detail)
			}
			assertNotMoved(t, imap)
		})
	}

	out := emailOp(t, h, "hotmail.move", emailMoveBody)
	want := map[string]interface{}{"status": "moved", "uid": float64(6), "destination": "Trash"}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("reply = %v, want %v", out, want)
	}
	if n := boxSizes(t, imap); n != [2]int{0, 1} {
		t.Errorf("INBOX and Trash hold %v mails, want [0 1]", n)
	}
}

func TestEmailMovePolicy(t *testing.T) {
	for _, tc := range []struct{ name, policy, want string }{
		{"source denied", "      email_denied_mailboxes: [INBOX]\n", "mailbox INBOX denied by policy"},
		{"destination denied", "      email_denied_mailboxes: [Trash]\n", "mailbox Trash denied by policy"},
		{"source not allowed", "      email_allowed_mailboxes: [Trash]\n", "mailbox INBOX denied by policy"},
		{"destination not allowed", "      email_allowed_mailboxes: [INBOX]\n", "mailbox Trash denied by policy"},
		{"sender denied", "      email_denied_senders: [\"*@example.org\"]\n", "denied by policy"},
		{"sender not allowed", "      email_allowed_senders: [\"*@example.com\"]\n", "denied by policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, imap := emailMoveHarness(t, trashOnly, tc.policy)
			code, out := postEmailMove(t, h, emailMoveBody)
			if msg, _ := out["error"].(string); code != 200 || out["status"] != "error" || !strings.Contains(msg, tc.want) {
				t.Errorf("got %d %v, want the error %q", code, out, tc.want)
			}
			assertNotMoved(t, imap)
		})
	}

	t.Run("all allowed", func(t *testing.T) {
		h, imap := emailMoveHarness(t, trashOnly, "      email_allowed_mailboxes: [INBOX, Trash]\n      email_allowed_senders: [\"*@example.org\"]\n")
		if out := emailOp(t, h, "hotmail.move", emailMoveBody); out["status"] != "moved" || boxSizes(t, imap) != [2]int{0, 1} {
			t.Errorf("reply = %v, boxes %v", out, boxSizes(t, imap))
		}
	})
}

// TestEmailMoveNeedsDestinationList: an op definition that leaves the
// destination open is refused, so it cannot move mail anywhere (EG0124 D5).
func TestEmailMoveNeedsDestinationList(t *testing.T) {
	const declare = "must declare destination as an enum with values"
	noDest := strings.Replace(emailMoveBody, `,"destination":"Trash"`, "", 1)
	for _, tc := range []struct{ name, dest, body, want string }{
		{"free string", "      destination: {type: string, required: true}\n", emailMoveBody, declare},
		{"enum without values", "      destination: {type: enum, required: true}\n", emailMoveBody, declare},
		{"enum from the workspace", "      destination: {type: enum, from: $workspace.email_allowed_mailboxes, values: [Trash], required: true}\n", emailMoveBody, declare},
		{"undeclared", "", noDest, declare},
		{"default outside the values", "      destination: {type: enum, values: [Junk], default: Trash}\n", noDest, "destination Trash is not one of [Junk]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, imap := emailMoveHarness(t, tc.dest, "")
			code, out := postEmailMove(t, h, tc.body)
			if msg, _ := out["error"].(string); code != 200 || out["status"] != "error" || !strings.Contains(msg, tc.want) {
				t.Errorf("got %d %v, want the error %q", code, out, tc.want)
			}
			assertNotMoved(t, imap)
		})
	}
}

// TestExampleMoveOps: the shipped move ops run on a configured email site, take
// only that site's trash and require every param.
func TestExampleMoveOps(t *testing.T) {
	cfg, err := config.Load("../../config.example/config.globex.yaml")
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	reg, err := policy.NewRegistry("../../config.example/operations.globex.yaml")
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	for site, trash := range map[string]string{"gmail": "[Gmail]/Kosz", "hotmail": "Deleted"} {
		op := reg.Operations[site+".move"]
		if op == nil {
			t.Fatalf("op %s.move missing", site)
		}
		if op.Connector != "email" || op.Site != site || !slices.Equal(op.Params["destination"].Values, []string{trash}) {
			t.Errorf("%s.move: connector %q site %q destination %+v", site, op.Connector, op.Site, op.Params["destination"])
		}
		if env := cfg.Workspaces["globex"].Sites[site].Environments["prod"]; env.Host == "" || env.ImapPort != 993 || env.SecretRef != "secret://globex/"+site {
			t.Errorf("site %s prod env = %+v", site, env)
		}
		if !slices.Contains(cfg.Roles["dev-bot"].Operations, site+".move") {
			t.Errorf("role dev-bot does not grant %s.move", site)
		}
		body := func() map[string]interface{} {
			return map[string]interface{}{"env": "prod", "mailbox": "INBOX", "uid": float64(6), "message_id": "<a@x>", "destination": trash}
		}
		if err := reg.ValidateParams(op, body(), nil); err != nil {
			t.Errorf("%s.move refuses a valid call: %v", site, err)
		}
		for name, bad := range map[string]interface{}{"uid": float64(0), "UID": float64(math.MaxUint32 + 1), "message_id": strings.Repeat("a", 999)} {
			p := body()
			p[strings.ToLower(name)] = bad
			if err := reg.ValidateParams(op, p, nil); err == nil {
				t.Errorf("%s.move accepts an out-of-range %s", site, name)
			}
		}
		for name := range body() {
			p := body()
			delete(p, name)
			if err := reg.ValidateParams(op, p, nil); err == nil || !strings.Contains(err.Error(), "missing required parameter: "+name) {
				t.Errorf("%s.move without %s: %v", site, name, err)
			}
		}
		for _, dest := range []string{"INBOX", "Trash", strings.ToLower(trash), ""} {
			p := body()
			p["destination"] = dest
			if err := reg.ValidateParams(op, p, nil); err == nil {
				t.Errorf("%s.move accepts destination %q", site, dest)
			}
		}
	}
}

// TestEmailMoveUIDWithoutLimits: the executor checks uid itself, so an op
// definition without min and max cannot wrap a large uid onto another mail.
func TestEmailMoveUIDWithoutLimits(t *testing.T) {
	ops := strings.Replace(emailMoveOps, "{type: int, min: 1, max: 4294967295, required: true}", "{type: float}", 1)
	if ops == emailMoveOps {
		t.Fatal("uid is still limited")
	}
	h, imap := emailMoveHarnessOps(t, ops+trashOnly, "Trash", "")
	for _, uid := range []string{`"uid":4294967302`, `"uid":0`, `"uid":-6`, `"uid":6.5`, `"x":1`} {
		body := strings.Replace(emailMoveBody, `"uid":6`, uid, 1)
		if uid == `"x":1` {
			body = strings.Replace(emailMoveBody, `"uid":6,`, "", 1)
		}
		code, out := postEmailMove(t, h, body)
		if msg, _ := out["error"].(string); code != 200 || out["status"] != "error" || !strings.Contains(msg, "uid must be an integer from 1") {
			t.Errorf("%s: got %d %v, want the uid error", uid, code, out)
		}
		assertNotMoved(t, imap)
	}
}

// TestExampleMoveOpsRun moves a mail with each shipped op definition through the
// HTTP handler, into the trash that definition names.
func TestExampleMoveOpsRun(t *testing.T) {
	ops, err := os.ReadFile("../../config.example/operations.globex.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for site, trash := range map[string]string{"gmail": "[Gmail]/Kosz", "hotmail": "Deleted"} {
		h, imap := emailMoveHarnessOps(t, string(ops), trash, "")
		out := emailOp(t, h, site+".move", strings.Replace(emailMoveBody, "Trash", trash, 1))
		want := map[string]interface{}{"status": "moved", "uid": float64(6), "destination": trash}
		if !reflect.DeepEqual(out, want) {
			t.Errorf("%s.move reply = %v, want %v", site, out, want)
		}
		user, err := imap.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
		if err != nil {
			t.Fatal(err)
		}
		for name, n := range map[string]int{"INBOX": 0, trash: 1} {
			mb, err := user.GetMailbox(name)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(mb.(*memory.Mailbox).Messages); got != n {
				t.Errorf("%s.move: %s holds %d mails, want %d", site, name, got, n)
			}
		}
	}
}
