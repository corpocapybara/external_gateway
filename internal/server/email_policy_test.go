package server

import (
	"slices"
	"strings"
	"testing"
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
