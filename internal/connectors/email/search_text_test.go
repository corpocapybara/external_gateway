package email

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"

	"github.com/external_gateway/internal/connectors/email/emailtest"
)

// textInbox empties the test server's INBOX and returns an add func that stores
// a mail with the given subject, body and received date. Seeded search words
// only ever go in bodies: the memory backend matches headers case-sensitively.
func textInbox(t *testing.T, srv *emailtest.IMAPServer) func(subj, body string, at time.Time) {
	t.Helper()
	user, err := srv.Backend.Login(nil, emailtest.MemUser, emailtest.MemPassword)
	if err != nil {
		t.Fatal(err)
	}
	mb, err := user.GetMailbox("INBOX")
	if err != nil {
		t.Fatal(err)
	}
	inbox := mb.(*memory.Mailbox)
	inbox.Messages = nil
	return func(subj, body string, at time.Time) {
		t.Helper()
		raw := "From: a@example.com\r\nTo: me@example.com\r\nSubject: " + subj +
			"\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n"
		if err := inbox.CreateMessage(nil, at, strings.NewReader(raw)); err != nil {
			t.Fatal(err)
		}
	}
}

func subjects(msgs []map[string]interface{}) string {
	var s []string
	for _, m := range msgs {
		s = append(s, m["subject"].(string))
	}
	return strings.Join(s, ",")
}

func TestSearchText(t *testing.T) {
	srv := emailtest.StartIMAP(t, emailtest.IMAPOptions{TLS: testTLS.Server, ValidToken: "tok"})
	add := textInbox(t, srv)
	day := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC) }
	add("receipt-a", "Suma: 43,99 PLN", day(5))
	add("receipt-b", "Razem 43,99 zl", day(20))
	add("other", "Suma: 12,00 PLN", day(6))
	add("quoted", `say a"b\c here`, day(7))
	add("polish", "kwota trzydzieści złotych", day(8))
	c, cfg := NewConnector(), imapCfg(srv.Port, AuthOAuth2, "tok")

	cases := []struct {
		name string
		q    SearchQuery
		want string
	}{
		{"body word", SearchQuery{Text: "43,99"}, "receipt-a,receipt-b"},
		{"other case", SearchQuery{Text: "RAZEM"}, "receipt-b"},
		{"no such text", SearchQuery{Text: "zqxv-no-such-text-7731"}, ""},
		{"date range ANDed", SearchQuery{Text: "43,99", Since: day(1), Before: day(10)}, "receipt-a"},
		{"criteria narrows", SearchQuery{Text: "43,99", Criteria: "-b"}, "receipt-b"},
		{"quote and backslash", SearchQuery{Text: `a"b\c`}, "quoted"},
		{"non-ASCII literal", SearchQuery{Text: "złotych"}, "polish"},
	}
	for _, tc := range cases {
		msgs, err := c.SearchWith(cfg, "INBOX", tc.q)
		if err != nil {
			t.Fatalf("%s: SearchWith: %v", tc.name, err)
		}
		if got := subjects(msgs); got != tc.want {
			t.Fatalf("%s: subjects = %q, want %q", tc.name, got, tc.want)
		}
	}

	traffic := srv.Traffic()
	if !strings.Contains(traffic, `TEXT "a\"b\\c"`) {
		t.Fatalf("traffic lacks the quoted TEXT string `TEXT \"a\\\"b\\\\c\"`:\n%s", traffic)
	}
	if !strings.Contains(traffic, "CHARSET UTF-8") || !strings.Contains(traffic, "TEXT {") {
		t.Fatalf("traffic lacks CHARSET UTF-8 and a TEXT literal for the non-ASCII text:\n%s", traffic)
	}
	if !strings.Contains(traffic, "EXAMINE INBOX") {
		t.Fatalf("traffic lacks EXAMINE INBOX:\n%s", traffic)
	}
	for _, bad := range []string{" SELECT ", " STORE ", " UID STORE "} {
		if strings.Contains(traffic, bad) {
			t.Fatalf("traffic holds %q; the search must be read-only:\n%s", bad, traffic)
		}
	}
	for _, items := range srv.FetchItems() {
		for _, it := range items {
			if strings.HasPrefix(string(it), "BODY[") {
				t.Fatalf("fetch item %q would set \\Seen", it)
			}
		}
	}

	textInbox(t, srv) // empty the mailbox
	msgs, err := c.SearchWith(cfg, "INBOX", SearchQuery{Text: "43,99"})
	if err != nil || len(msgs) != 0 {
		t.Fatalf("empty mailbox: %v, %v; want no rows and no error", msgs, err)
	}
}

// TestSearchTextNewest200: a text search without dates lists the newest 200 matches.
func TestSearchTextNewest200(t *testing.T) {
	srv := emailtest.StartIMAP(t, emailtest.IMAPOptions{TLS: testTLS.Server, ValidToken: "tok"})
	add := textInbox(t, srv)
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 210; i++ {
		add(fmt.Sprintf("m%03d", i), "needle body", at)
	}
	msgs, err := NewConnector().SearchWith(imapCfg(srv.Port, AuthOAuth2, "tok"), "INBOX", SearchQuery{Text: "needle"})
	if err != nil {
		t.Fatalf("SearchWith: %v", err)
	}
	if len(msgs) != 200 {
		t.Fatalf("got %d rows, want 200", len(msgs))
	}
	got := subjects(msgs)
	if strings.Contains(got, "m009") || !strings.HasPrefix(got, "m010,") || !strings.HasSuffix(got, ",m209") {
		t.Fatalf("rows are not the newest 200 (m010..m209): %s...", got[:40])
	}
}

func TestSearchTextValidation(t *testing.T) {
	srv := emailtest.StartIMAP(t, emailtest.IMAPOptions{TLS: testTLS.Server, ValidToken: "tok"})
	textInbox(t, srv)("one", "body 43,99", time.Now()) // a non-empty mailbox, so the SEARCH is sent
	c, cfg := NewConnector(), imapCfg(srv.Port, AuthOAuth2, "tok")
	refused := map[string]string{
		"blank":           "   ",
		"CR":              "a\rb",
		"LF":              "a\nb",
		"TAB":             "a\tb",
		"NUL":             "a\x00b",
		"DEL":             "a\x7fb",
		"C1 NEL":          "a\u0085b",
		"invalid UTF-8":   "a\xffb",
		"201 bytes":       strings.Repeat("a", 201),
		"multibyte > 200": strings.Repeat("ł", 101), // 202 bytes, 101 runes
	}
	for name, v := range refused {
		if err := ValidateSearchText(v); err == nil {
			t.Fatalf("%s: ValidateSearchText(%q) = nil, want an error", name, v)
		}
		if _, err := c.SearchWith(cfg, "INBOX", SearchQuery{Text: v}); err == nil {
			t.Fatalf("%s: SearchWith accepted %q", name, v)
		}
	}
	if n := srv.AuthAttempts(); n != 0 {
		t.Fatalf("refused values reached the server: %d auth attempts, want 0", n)
	}
	for _, v := range []string{strings.Repeat("a", 200), " 43,99 ", `a"b\c`, "złotych"} {
		if err := ValidateSearchText(v); err != nil {
			t.Fatalf("ValidateSearchText(%q) = %v, want nil", v, err)
		}
	}
	// Leading and trailing spaces are sent as given, not trimmed.
	if _, err := c.SearchWith(cfg, "INBOX", SearchQuery{Text: " 43,99 "}); err != nil {
		t.Fatalf("SearchWith(spaced): %v", err)
	}
	if !strings.Contains(srv.Traffic(), `TEXT " 43,99 "`) {
		t.Fatalf("spaced text was not sent as given:\n%s", srv.Traffic())
	}
}

func TestSearchTextServerRefuses(t *testing.T) {
	srv := emailtest.StartIMAP(t, emailtest.IMAPOptions{TLS: testTLS.Server, ValidToken: "tok", FailSearch: true})
	add := textInbox(t, srv)
	add("receipt", "43,99", time.Now())
	msgs, err := NewConnector().SearchWith(imapCfg(srv.Port, AuthOAuth2, "tok"), "INBOX", SearchQuery{Text: "43,99"})
	if err == nil || !strings.HasPrefix(err.Error(), "searching INBOX: ") || msgs != nil {
		t.Fatalf("SearchWith = %v, %v; want an error starting `searching INBOX: `", msgs, err)
	}
}
