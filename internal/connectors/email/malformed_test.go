package email

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/external_gateway/internal/connectors/email/emailtest"
)

// malformedServer is a plain-text IMAP server without LITERAL+ that sends resp as
// the answer to the command bad, or in place of a continuation ("literal") or of
// the greeting ("greeting"). It keeps the connection open.
func malformedServer(t *testing.T, bad, resp string) *Config {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		greeting := "* OK hi\r\n"
		if bad == "greeting" {
			greeting = resp
		}
		fmt.Fprint(conn, greeting)
		for r := bufio.NewReader(conn); ; {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			tag, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
			cmd = strings.TrimPrefix(cmd, "UID ")
			switch name, _, _ := strings.Cut(cmd, " "); {
			case name == bad, bad == "literal" && strings.HasSuffix(cmd, "}"):
				fmt.Fprint(conn, resp)
				continue
			case name == "CAPABILITY":
				fmt.Fprint(conn, "* CAPABILITY IMAP4rev1\r\n")
			case name == "EXAMINE":
				fmt.Fprint(conn, "* 1 EXISTS\r\n")
			}
			fmt.Fprintf(conn, "%s OK done\r\n", tag)
		}
	}()
	return &Config{ImapHost: "127.0.0.1", ImapPort: l.Addr().(*net.TCPAddr).Port, User: "u", Password: "p"}
}

// TestMalformedFetch: a FETCH response without a field list (EG0128) or with lists
// nested too deep (EG0130), also in the greeting, fails the op that is running, not the process, and no command
// waits on after it.
func TestMalformedFetch(t *testing.T) {
	c := NewConnector()
	read := func(cfg *Config) error {
		_, err := c.ReadMessage(cfg, "INBOX", 6)
		return err
	}
	const noList, panics = "* 5 FETCH\r\n", "panic on a server response"
	nested, tooDeep := "* 5 "+strings.Repeat("(", 100_001), "nests more than 100000 lists"
	for _, tc := range []struct {
		name, bad, resp, want string
		op                    func(*Config) error
	}{
		{"login", "LOGIN", noList, panics, read},
		{"fetch", "FETCH", noList, panics, read},
		{"literal", "literal", noList, panics, func(cfg *Config) error {
			_, err := c.SearchWith(cfg, "INBOX", SearchQuery{Text: "żółw"})
			return err
		}},
		{"nested", "FETCH", nested, tooDeep, read},
		{"greeting nested", "greeting", nested, tooDeep, read},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := malformedServer(t, tc.bad, tc.resp)
			done := make(chan error, 1)
			go func() { done <- tc.op(cfg) }()
			select {
			case err := <-done:
				if err == nil || errors.Is(err, ErrAuthRejected) || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("got error %v, want one with %q that is not ErrAuthRejected", err, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Error("the op still waits")
			}
		})
	}

	srv := emailtest.StartIMAP(t, emailtest.IMAPOptions{TLS: testTLS.Server, ValidToken: "tok"})
	if err := read(imapCfg(srv.Port, AuthOAuth2, "tok")); err != nil {
		t.Errorf("healthy server afterwards: %v", err)
	}
}

// TestNoUnpatchedClient: the module's own client package still panics on such a
// response, so no code imports it (EG0128).
func TestNoUnpatchedClient(t *testing.T) {
	unpatched := `"github.com/emersion/go-imap/` + `client"`
	for _, dir := range []string{"../../../internal", "../../../cmd"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || filepath.Ext(path) != ".go" {
				return err
			}
			src, err := os.ReadFile(path)
			if strings.Contains(string(src), unpatched) {
				t.Errorf("%s imports %s, use the copy in internal/connectors/third_party", path, unpatched)
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
	}
}
