package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/emersion/go-imap/backend/memory"

	"github.com/external_gateway/internal/connectors/email"
	"github.com/external_gateway/internal/connectors/email/emailtest"
)

func TestMatchPolicyPattern(t *testing.T) {
	for _, tc := range []struct {
		pattern, value string
		want           bool
	}{
		{"[Gmail]/*", "[Gmail]/Kosz", true},
		{"[Gmail]/*", "[gmail]/a/b", true},
		{"[Gmail]/*", "[Gmail]/", true}, // * matches nothing
		{"[Gmail]/*", "[Gmail]", false},
		{"[Gmail]/*", "G/Kosz", false},
		{"[[]Gmail]/*", "[Gmail]/Kosz", false}, // filepath.Match's spelling
		{"[Gmail]/*", "INBOX", false},
		{"[Gmail]/*", "x[Gmail]/Kosz", false},
		{"*@x.com", "a@x.com", true},
		{"*@x.com", "a@x.com@x.com", true},
		{"*@x.com", "a@x.com.evil", false},
		{"*@x.com", "a@xycom", false},
		{"*@x.com", `a\b@x.com`, true},
		{"*@x.com", "a\r\nb@x.com", true},
		{"a?c", "aŻc", true},
		{"a?c", "ac", false},
		{"a?c", "abbc", false},
		{`a\*`, `a\b`, true},
		{`a\*`, "a*", false},
		{"INBOX", "inbox", true},
		{"INBOX", "INBOX2", false},
		{"[Gmail]/Wysłane", "[Gmail]/WYSŁANE", true},
		{"[Gmail]/Wysł*", "[Gmail]/WYSŁANE", true},
	} {
		if got := matchPolicyPattern(tc.value, tc.pattern); got != tc.want {
			t.Errorf("pattern %q, value %q: %v, want %v", tc.pattern, tc.value, got, tc.want)
		}
	}
}

// TestEmailMailboxGlob: a [Gmail]/* entry covers Gmail's folders in every email
// op that names a mailbox (EG0127).
func TestEmailMailboxGlob(t *testing.T) {
	const (
		trash = "[Gmail]/Kosz"
		read  = "    params:\n      env: {type: string, required: true}\n      mailbox: {type: string}\n"
		ops   = emailMoveOps + "      destination: {type: enum, values: [\"" + trash + "\", INBOX], required: true}\n" +
			"  hotmail.list_mailboxes:\n    connector: email\n    site: hotmail\n    params:\n      env: {type: string, required: true}\n" +
			"  hotmail.search:\n    connector: email\n    site: hotmail\n" + read +
			"  hotmail.read:\n    connector: email\n    site: hotmail\n" + read + "      uid: {type: int, required: true}\n"
		search  = "hotmail.search"
		moveIn  = `{"env":"prod","mailbox":"INBOX","uid":6,"message_id":"<0000000@localhost/>","destination":"` + trash + `"}`
		moveOut = `{"env":"prod","mailbox":"` + trash + `","uid":6,"message_id":"<0000000@localhost/>","destination":"INBOX"}`
	)
	in := func(mailbox string) string { return `{"env":"prod","mailbox":"` + mailbox + `"}` }

	for _, tc := range []struct {
		name, policy string
		listed       []string
		calls        []struct{ op, body, denied string } // denied: the mailbox refused, "" = the op works
	}{
		{"denied", "      email_denied_mailboxes: [\"[Gmail]/*\"]\n", []string{"INBOX"}, []struct{ op, body, denied string }{
			{search, in(trash), trash},
			{"hotmail.read", `{"env":"prod","mailbox":"` + trash + `","uid":6}`, trash},
			{"hotmail.move", moveIn, trash},
			{"hotmail.move", moveOut, trash},
			{search, in("INBOX"), ""},
		}},
		{"allowed", "      email_allowed_mailboxes: [\"[Gmail]/*\"]\n", []string{trash}, []struct{ op, body, denied string }{
			{search, in("INBOX"), "INBOX"},
			{"hotmail.move", moveIn, "INBOX"},
			{search, in(trash), ""}, // after the refused move
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := emailMoveHarnessOps(t, ops, trash, tc.policy, "hotmail.list_mailboxes", search, "hotmail.read")

			_, out := postEmailOp(t, h, "hotmail.list_mailboxes", `{"env":"prod"}`)
			var names []string
			boxes, _ := out["mailboxes"].([]interface{})
			for _, b := range boxes {
				names = append(names, b.(map[string]interface{})["name"].(string))
			}
			if !slices.Equal(names, tc.listed) {
				t.Errorf("list_mailboxes shows %q, want %q", names, tc.listed)
			}

			for _, c := range tc.calls {
				code, out := postEmailOp(t, h, c.op, c.body)
				msg, _ := out["error"].(string)
				if c.denied == "" {
					// INBOX keeps its one mail and the trash stays empty: nothing was moved.
					want := 0
					if c.body == in("INBOX") {
						want = 1
					}
					mails, _ := out["messages"].([]interface{})
					if _, ok := out["messages"]; code != 200 || msg != "" || !ok || len(mails) != want {
						t.Errorf("%s %s: got %d %v, want %d messages", c.op, c.body, code, out, want)
					}
				} else if !strings.Contains(msg, "mailbox "+c.denied+" denied by policy") {
					t.Errorf("%s %s: got %d %v, want %s denied by policy", c.op, c.body, code, out, c.denied)
				}
			}
		})
	}
}

// TestSendersDenied: each From address is matched on its own (EG0129).
func TestSendersDenied(t *testing.T) {
	spam, ok := []string{"*@spam.com"}, []string{"*@ok.com"}
	for _, tc := range []struct {
		name            string
		from            email.Addresses
		allowed, denied []string
		want            bool
	}{
		{"no From, allow list", nil, ok, nil, true},
		{"no From, deny list", nil, nil, spam, false},
		{"no From, no list", nil, nil, nil, false},
		{"empty local part denied", email.Addresses{"b@ok.com", "@spam.com"}, nil, spam, true},
		{"joined text of two is no address", email.Addresses{"a@evil.com; b@ok.com"}, []string{"b@ok.com"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := denySenders(tc.from, tc.denied, tc.allowed); got != tc.want {
				t.Errorf("denied %v, want %v", got, tc.want)
			}
			msg := map[string]interface{}{"from": tc.from}
			if got := denyMessageByFrom(msg, tc.allowed, tc.denied); got != tc.want {
				t.Errorf("message denied %v, want %v", got, tc.want)
			}
		})
	}
	// A from of another type cannot be matched, so it is refused.
	if !denyMessageByFrom(map[string]interface{}{"from": "b@ok.com"}, nil, spam) {
		t.Error("a from that is no address list passes")
	}
}

// TestEmailSeveralFrom: one refused From address refuses the mail in search,
// read and move, wherever it stands in the header (EG0129).
func TestEmailSeveralFrom(t *testing.T) {
	const (
		params = "    params:\n      env: {type: string, required: true}\n      mailbox: {type: string}\n"
		ops    = emailMoveOps + trashOnly + "  hotmail.search:\n    connector: email\n    site: hotmail\n" + params +
			"  hotmail.read:\n    connector: email\n    site: hotmail\n" + params + "      uid: {type: int, required: true}\n"
		denied  = "      email_denied_senders: [\"*@spam.com\"]\n"
		allowed = "      email_allowed_senders: [\"*@ok.com\"]\n"
		both    = "      email_allowed_senders: [\"*@ok.com\", \"*@spam.com\"]\n" + denied
	)
	for _, tc := range []struct {
		name, policy, from string
		passes             bool
	}{
		{"denied first", denied, "a@spam.com, b@ok.com, c@ok.com", false},
		{"denied in the middle", denied, "b@ok.com, a@spam.com, c@ok.com", false},
		{"denied last", denied, "b@ok.com, c@ok.com, a@spam.com", false},
		{"none denied", denied, "b@ok.com, c@other.com", true},
		{"not allowed first", allowed, "a@other.com, b@ok.com", false},
		{"not allowed last", allowed, "b@ok.com, a@other.com", false},
		{"all allowed", allowed, "b@ok.com, c@ok.com", true},
		{"both lists, one denied", both, "b@ok.com, a@spam.com", false},
		{"both lists, none denied", both, "b@ok.com, c@ok.com", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, imap := emailMoveHarnessOps(t, ops, "Trash", tc.policy, "hotmail.search", "hotmail.read")
			user, err := imap.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
			if err != nil {
				t.Fatal(err)
			}
			inbox, err := user.GetMailbox("INBOX")
			if err != nil {
				t.Fatal(err)
			}
			mail := inbox.(*memory.Mailbox).Messages[0]
			body := strings.Replace(string(mail.Body), "From: contact@example.org\r\nTo: contact@example.org\r\n",
				"From: "+tc.from+"\r\nTo: t1@to.com, t2@to.com\r\nCc: c1@copy.com, c2@copy.com\r\n", 1) // leakcheck:allow (the mail header)
			if body == string(mail.Body) {
				t.Fatalf("no From and To lines replaced in %q", body)
			}
			mail.Body, mail.Size = []byte(body), uint32(len(body))
			text := strings.ReplaceAll(tc.from, ", ", "; ")
			const to, copied = "t1@to.com; t2@to.com", "c1@copy.com; c2@copy.com"

			_, out := postEmailOp(t, h, "hotmail.search", `{"env":"prod","mailbox":"INBOX"}`)
			mails, _ := out["messages"].([]interface{})
			if _, ok := out["messages"]; !ok || (len(mails) == 1) != tc.passes {
				t.Errorf("search: got %v, want the mail listed: %v", out, tc.passes)
			} else if tc.passes {
				if m := mails[0].(map[string]interface{}); m["from"] != text || m["to"] != to {
					t.Errorf("search: got %v, want from %q and to %q", m, text, to)
				}
			}

			_, out = postEmailOp(t, h, "hotmail.read", `{"env":"prod","mailbox":"INBOX","uid":6}`)
			refusal := "message from " + text + " denied by policy"
			if msg, _ := out["error"].(string); tc.passes && (out["from"] != text || out["to"] != to || out["cc"] != copied) || !tc.passes && !strings.Contains(msg, refusal) { // leakcheck:allow (the mail field)
				t.Errorf("read: got %v, want it to pass: %v", out, tc.passes)
			}

			_, out = postEmailMove(t, h, emailMoveBody)
			if !tc.passes {
				if msg, _ := out["error"].(string); !strings.Contains(msg, refusal) {
					t.Errorf("move: got %v, want %q", out, refusal)
				}
				assertNotMoved(t, imap)
			} else if out["status"] != "moved" || boxSizes(t, imap) != [2]int{0, 1} {
				t.Errorf("move: got %v, boxes %v, want it moved", out, boxSizes(t, imap))
			}
		})
	}
}
