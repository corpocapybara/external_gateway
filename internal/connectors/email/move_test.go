package email

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend/memory"

	"github.com/external_gateway/internal/connectors/email/emailtest"
)

// moveServer starts the fake with an empty Trash and an INBOX of
// uid 1 "one", 2 "target", 3 "flagged" (\Deleted), 4 "no-id", 5 "folded" and
// 6 "twice" (two Message-ID headers).
func moveServer(t *testing.T, opts emailtest.IMAPOptions) (*emailtest.IMAPServer, *Config) {
	t.Helper()
	opts.TLS, opts.ValidToken = testTLS.Server, "tok"
	srv := emailtest.StartIMAP(t, opts)
	user, err := srv.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := user.CreateMailbox("Trash"); err != nil {
		t.Fatal(err)
	}
	inbox := memBox(t, srv, "INBOX")
	inbox.Messages = nil
	for _, m := range []struct{ subject, ids string }{
		{"one", "Message-ID: <one@x>\r\n"},
		{"target", "Message-ID: <target@x>\r\n"},
		{"flagged", "Message-ID: <flagged@x>\r\n"},
		{"no-id", ""},
		{"folded", "Message-ID:\r\n <folded@x>\r\n"},
		{"twice", "Message-ID: <first@x>\r\nMessage-ID: <second@x>\r\n"},
	} {
		mail := "From: a@example.com\r\nSubject: " + m.subject + "\r\n" + m.ids + "\r\nbody\r\n"
		if err := inbox.CreateMessage(nil, time.Now(), strings.NewReader(mail)); err != nil {
			t.Fatal(err)
		}
	}
	inbox.Messages[2].Flags = []string{imap.DeletedFlag}
	return srv, imapCfg(srv.Port, AuthOAuth2, "tok")
}

func memBox(t *testing.T, srv *emailtest.IMAPServer, name string) *memory.Mailbox {
	t.Helper()
	user, err := srv.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
	if err != nil {
		t.Fatal(err)
	}
	mb, err := user.GetMailbox(name)
	if err != nil {
		t.Fatal(err)
	}
	return mb.(*memory.Mailbox)
}

var subjectRE = regexp.MustCompile(`Subject: (\S+)`)

// contents lists a mailbox as "subject" or "subject[flags]", in order.
func contents(t *testing.T, srv *emailtest.IMAPServer, name string) string {
	t.Helper()
	var out []string
	for _, m := range memBox(t, srv, name).Messages {
		s := subjectRE.FindStringSubmatch(string(m.Body))[1]
		if len(m.Flags) > 0 {
			s += fmt.Sprint(m.Flags)
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

const untouched = `one target flagged[\Deleted] no-id folded twice`

var (
	changeRE       = regexp.MustCompile(`(?m)^\S+ (UID )?(MOVE|COPY|STORE|EXPUNGE|CREATE|APPEND|DELETE|RENAME)\b`)
	plainExpungeRE = regexp.MustCompile(`(?m)^\S+ (EXPUNGE|CLOSE)\b`)
)

func assertUntouched(t *testing.T, srv *emailtest.IMAPServer) {
	t.Helper()
	if got := contents(t, srv, "INBOX"); got != untouched {
		t.Errorf("INBOX = %s, want %s", got, untouched)
	}
	if got := contents(t, srv, "Trash"); got != "" {
		t.Errorf("Trash = %s, want it empty", got)
	}
	if cmd := changeRE.FindString(srv.Traffic()); cmd != "" {
		t.Errorf("a refused move sent %q", cmd)
	}
}

func TestMoveMessage(t *testing.T) {
	target := MoveRequest{Mailbox: "INBOX", UID: 2, MessageID: "<target@x>", Destination: "Trash"}
	for _, tc := range []struct {
		name      string
		opts      emailtest.IMAPOptions
		trash     string
		sent, not []string
	}{
		{"MOVE", emailtest.IMAPOptions{UIDPlus: true}, "target", []string{"UID MOVE 2 "}, []string{"UID COPY", "UID STORE", "UID EXPUNGE"}},
		{"COPY+UID EXPUNGE", emailtest.IMAPOptions{NoMove: true, UIDPlus: true}, "target",
			[]string{"UID COPY 2 ", "UID STORE 2 ", "UID EXPUNGE 2"}, []string{"UID MOVE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, cfg := moveServer(t, tc.opts)
			var from string
			req := target
			req.CheckFrom = func(f Addresses) error { from = f.String(); return nil }
			if err := NewConnector().MoveMessage(cfg, req); err != nil {
				t.Fatalf("MoveMessage: %v", err)
			}
			if got, want := contents(t, srv, "INBOX"), `one flagged[\Deleted] no-id folded twice`; got != want {
				t.Errorf("INBOX = %s, want %s", got, want)
			}
			if got := contents(t, srv, "Trash"); got != tc.trash {
				t.Errorf("Trash = %s, want %s", got, tc.trash)
			}
			if from != "a@example.com" {
				t.Errorf("CheckFrom saw %q, want a@example.com", from)
			}
			wire := srv.Traffic()
			for _, s := range tc.sent {
				if !strings.Contains(wire, s) {
					t.Errorf("%q not sent", s)
				}
			}
			for _, s := range tc.not {
				if strings.Contains(wire, s) {
					t.Errorf("%q was on the wire", s)
				}
			}
			if cmd := plainExpungeRE.FindString(wire); cmd != "" {
				t.Errorf("%q sent: it removes every message flagged deleted", cmd)
			}
			for _, items := range srv.FetchItems() {
				if slices.ContainsFunc(items, func(i imap.FetchItem) bool { return strings.HasPrefix(string(i), "BODY[") }) {
					t.Errorf("fetch %v would set \\Seen", items)
				}
			}
		})
	}
}

func TestMoveMessageNeedsMoveOrUIDPlus(t *testing.T) {
	srv, cfg := moveServer(t, emailtest.IMAPOptions{NoMove: true})
	err := NewConnector().MoveMessage(cfg, MoveRequest{Mailbox: "INBOX", UID: 2, MessageID: "<target@x>", Destination: "Trash"})
	if err == nil || !strings.Contains(err.Error(), "neither MOVE nor UIDPLUS") {
		t.Errorf("err = %v, want neither MOVE nor UIDPLUS", err)
	}
	assertUntouched(t, srv)
}

func TestMoveMessageReadOnly(t *testing.T) {
	srv, cfg := moveServer(t, emailtest.IMAPOptions{ReadOnly: true})
	err := NewConnector().MoveMessage(cfg, MoveRequest{Mailbox: "INBOX", UID: 2, MessageID: "<target@x>", Destination: "Trash"})
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("err = %v, want read-only", err)
	}
	assertUntouched(t, srv)
}

func TestMoveMessageRefusals(t *testing.T) {
	const mismatch = "message_id does not match the message at uid"
	srv, cfg := moveServer(t, emailtest.IMAPOptions{UIDPlus: true})
	for _, tc := range []struct {
		name string
		req  MoveRequest
		want string
	}{
		{"other id", MoveRequest{UID: 2, MessageID: "<one@x>"}, mismatch},
		{"id of another case", MoveRequest{UID: 2, MessageID: "<TARGET@x>"}, mismatch},
		{"id without brackets", MoveRequest{UID: 2, MessageID: "target@x"}, mismatch},
		{"mail without the header", MoveRequest{UID: 4, MessageID: "<target@x>"}, "has no Message-ID header"},
		{"second of two ids", MoveRequest{UID: 6, MessageID: "<second@x>"}, mismatch},
		{"missing uid", MoveRequest{UID: 99, MessageID: "<target@x>"}, "message uid 99 not found"},
		{"blank id", MoveRequest{UID: 4, MessageID: " \r\n"}, "message_id must not be blank"},
		{"uid 0", MoveRequest{MessageID: "<target@x>"}, "uid must be at least 1"},
		{"no destination", MoveRequest{UID: 2, MessageID: "<target@x>", Destination: "-"}, "must not be empty"},
		{"same mailbox", MoveRequest{UID: 2, MessageID: "<target@x>", Destination: "inbox"}, "already in"},
		{"no mailbox", MoveRequest{Mailbox: "-", UID: 2, MessageID: "<target@x>"}, "must not be empty"},
		{"missing mailbox", MoveRequest{Mailbox: "Nowhere", UID: 2, MessageID: "<target@x>"}, "selecting Nowhere"},
		{"sender refused", MoveRequest{UID: 2, MessageID: "<target@x>",
			CheckFrom: func(Addresses) error { return errors.New("sender refused") }}, "sender refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.req
			switch req.Mailbox {
			case "":
				req.Mailbox = "INBOX"
			case "-":
				req.Mailbox = ""
			}
			switch req.Destination {
			case "":
				req.Destination = "Trash"
			case "-":
				req.Destination = ""
			}
			err := NewConnector().MoveMessage(cfg, req)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "target@x") {
				t.Errorf("error names a message id: %v", err)
			}
			assertUntouched(t, srv)
		})
	}
}

// TestMoveMessageFoldedID: folding and outer white space do not count, on
// either side, and the first of two Message-ID headers is the one compared.
func TestMoveMessageFoldedID(t *testing.T) {
	srv, cfg := moveServer(t, emailtest.IMAPOptions{})
	for uid, id := range map[uint32]string{5: "<folded@x>", 2: "\r\n <target@x> ", 6: "<first@x>"} {
		if err := NewConnector().MoveMessage(cfg, MoveRequest{Mailbox: "INBOX", UID: uid, MessageID: id, Destination: "Trash"}); err != nil {
			t.Errorf("uid %d: %v", uid, err)
		}
	}
	if got, want := contents(t, srv, "INBOX"), `one flagged[\Deleted] no-id`; got != want {
		t.Errorf("INBOX = %s, want %s", got, want)
	}
}

// TestMoveMessageServerErrors: a refused MOVE or COPY changes nothing; a
// fallback that fails after COPY says what is left (EG0124 D7).
func TestMoveMessageServerErrors(t *testing.T) {
	fallback := emailtest.IMAPOptions{NoMove: true, UIDPlus: true}
	failStore, failExpunge := fallback, fallback
	failStore.FailStore, failExpunge.FailUIDExpunge = true, true
	for _, tc := range []struct {
		name, dest, want, inbox, trash string
		opts                           emailtest.IMAPOptions
	}{
		{"MOVE to a missing mailbox", "Nowhere", "moving uid 2 to Nowhere", untouched, "", emailtest.IMAPOptions{}},
		{"COPY to a missing mailbox", "Nowhere", "copying uid 2 to Nowhere", untouched, "", fallback},
		{"STORE fails", "Trash", "copied to Trash but may still be in INBOX", untouched, "target", failStore},
		{"UID EXPUNGE fails", "Trash", "may still be in INBOX, flagged deleted",
			`one target[\Deleted] flagged[\Deleted] no-id folded twice`, "target", failExpunge},
		{"FETCH fails", "Trash", "fetching uid 2", untouched, "", emailtest.IMAPOptions{FailFetch: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, cfg := moveServer(t, tc.opts)
			err := NewConnector().MoveMessage(cfg, MoveRequest{Mailbox: "INBOX", UID: 2, MessageID: "<target@x>", Destination: tc.dest})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if got := contents(t, srv, "INBOX"); got != tc.inbox {
				t.Errorf("INBOX = %s, want %s", got, tc.inbox)
			}
			if got := contents(t, srv, "Trash"); got != tc.trash {
				t.Errorf("Trash = %s, want %s", got, tc.trash)
			}
			if cmd := plainExpungeRE.FindString(srv.Traffic()); cmd != "" {
				t.Errorf("%q sent", cmd)
			}
		})
	}
}

// TestMoveMessageLostReply: a connection that drops after the server moved the
// mail is an error, and repeating the call finds no mail at the uid instead of
// moving another one or adding a second copy (EG0124 D6).
func TestMoveMessageLostReply(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		opts       emailtest.IMAPOptions
	}{
		{"MOVE", "moving uid 2 to Trash", emailtest.IMAPOptions{DropReply: true}},
		{"UID EXPUNGE", "may still be in INBOX, flagged deleted", emailtest.IMAPOptions{NoMove: true, UIDPlus: true, DropReply: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, cfg := moveServer(t, tc.opts)
			req := MoveRequest{Mailbox: "INBOX", UID: 2, MessageID: "<target@x>", Destination: "Trash"}
			for _, want := range []string{tc.want, "message uid 2 not found"} {
				if err := NewConnector().MoveMessage(cfg, req); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q", err, want)
				}
				if got, want := contents(t, srv, "INBOX"), `one flagged[\Deleted] no-id folded twice`; got != want {
					t.Errorf("INBOX = %s, want %s", got, want)
				}
				if got := contents(t, srv, "Trash"); got != "target" {
					t.Errorf("Trash = %s, want one target", got)
				}
			}
		})
	}
}

func TestNormalizeMessageID(t *testing.T) {
	for in, want := range map[string]string{
		"<a@x>":               "<a@x>",
		"\r\n <a@x>\t":        "<a@x>",
		"<a\r\n\t b@x>":       "<a b@x>", // as textproto unfolds it
		" \r\n\t":             "",
		"<a@x>\r\nX-Other: 1": "<a@x> X-Other: 1",
	} {
		if got := normalizeMessageID(in); got != want {
			t.Errorf("normalizeMessageID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHeaderMessageID(t *testing.T) {
	if id, err := headerMessageID(nil); id != "" || err != nil {
		t.Errorf("NIL section: %q, %v, want no id and no error", id, err)
	}
	if id, err := headerMessageID(strings.NewReader("Message-ID: <a\r\n\tb@x>\r\n\r\n")); id != normalizeMessageID("<a\r\n\tb@x>") || err != nil {
		t.Errorf("id folded inside: %q, %v", id, err)
	}
	id, err := headerMessageID(strings.NewReader("Message-ID: <secret\x01@x>\r\n\r\n"))
	if id != "" || err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("malformed header: %q, %v, want an error without the line", id, err)
	}
}
