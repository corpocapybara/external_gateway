package client

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"

	"github.com/external_gateway/internal/connectors/email/emailtest"
)

// logLines passes what the client logs to the test.
type logLines chan string

func (l logLines) Printf(format string, v ...interface{}) { l <- fmt.Sprintf(format, v...) }
func (l logLines) Println(v ...interface{})               { l <- fmt.Sprintln(v...) }

// pipeClient returns a connected client that knows its capabilities, and the
// server's end of the connection.
func pipeClient(t *testing.T) (*Client, net.Conn, logLines) {
	t.Helper()
	conn, srv := net.Pipe()
	t.Cleanup(func() { conn.Close(); srv.Close() })
	go io.WriteString(srv, "* OK [CAPABILITY IMAP4rev1] hi\r\n")
	c, err := New(conn)
	if err != nil {
		t.Fatal(err)
	}
	lines := make(logLines, 10)
	c.ErrorLog = lines
	return c, srv, lines
}

// within fails the test when f has not returned after 10 s.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s still waits", what)
	}
}

// TestPanicReleasesLocks: a response handler that panics ends the connection,
// leaves no lock held, and logs no part of the response (EG0128).
func TestPanicReleasesLocks(t *testing.T) {
	for _, line := range []string{
		"* 5 FETCH",
		"* EXISTS",          // no number
		"* 5 EXISTS secret", // Items is nil
		"* 5 RECENT secret",
	} {
		t.Run(line, func(t *testing.T) {
			c, srv, lines := pipeClient(t)
			mbox := &imap.MailboxStatus{}
			c.SetState(imap.SelectedState, mbox)

			within(t, "the reader", func() {
				io.WriteString(srv, line+"\r\n")
				<-c.LoggedOut()
			})
			within(t, "the server's read", func() {
				if _, err := srv.Read(make([]byte, 1)); err != io.EOF {
					t.Errorf("the server reads %v, want EOF: the connection is still open", err)
				}
			})
			if log := <-lines; !strings.Contains(log, "panic") || strings.Contains(log, "secret") {
				t.Errorf("logged %q, want the panic without the response", log)
			}
			if !c.handlersLocker.TryLock() {
				t.Error("handlersLocker is still held")
			}
			if !c.locker.TryLock() {
				t.Error("locker is still held")
			}
			if !mbox.ItemsLocker.TryLock() {
				t.Error("ItemsLocker is still held")
			}
		})
	}
}

// TestUpdateMailboxCleared: Select may clear the mailbox after the handler
// looked for one (EG0128).
func TestUpdateMailboxCleared(t *testing.T) {
	c, _, _ := pipeClient(t)
	c.updateMailbox(imap.StatusMessages, func(*imap.MailboxStatus) { t.Error("called without a mailbox") })
	if !c.locker.TryLock() {
		t.Error("locker is still held")
	}
}

// TestLiteralWaitEnds: a command that waits to send a literal returns when the
// connection ends without a panic (EG0128).
func TestLiteralWaitEnds(t *testing.T) {
	for _, silent := range []bool{true, false} {
		t.Run(fmt.Sprintf("silent=%v", silent), func(t *testing.T) {
			c, srv, _ := pipeClient(t)
			c.Timeout = 10 * time.Second
			if silent {
				c.Timeout = 100 * time.Millisecond
			}
			go func() {
				bufio.NewReader(srv).ReadString('}')
				if !silent {
					srv.Close()
				}
			}()
			within(t, "LOGIN", func() {
				if err := c.Login("u", "żółw"); err == nil {
					t.Error("LOGIN succeeded")
				}
			})
		})
	}
}

// TestDialSilentServer: a server that greets without its capabilities and then
// falls silent fails the dial at the dialer's timeout, also when it answers the
// first CAPABILITY without listing any, which makes New ask again (EG0128).
func TestDialSilentServer(t *testing.T) {
	certs, err := emailtest.NewTLS()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name            string
		useTLS, answers bool
	}{
		{"plain", false, false},
		{"tls", true, false},
		{"second CAPABILITY", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			if tc.useTLS {
				l = tls.NewListener(l, certs.Server)
			}
			asked := make(chan string, 1)
			go func() {
				if conn, err := l.Accept(); err == nil {
					io.WriteString(conn, "* OK hi\r\n")
					r := bufio.NewReader(conn)
					line, _ := r.ReadString('\n')
					if tc.answers {
						io.WriteString(conn, strings.Fields(line)[0]+" OK done\r\n")
						line, _ = r.ReadString('\n')
					}
					asked <- line
				}
			}()
			dialer := &net.Dialer{Timeout: 500 * time.Millisecond}
			within(t, "the dial", func() {
				var err error
				if tc.useTLS {
					_, err = DialWithDialerTLS(dialer, l.Addr().String(), &tls.Config{RootCAs: certs.Roots})
				} else {
					_, err = DialWithDialer(dialer, l.Addr().String())
				}
				if err != errClosed {
					t.Errorf("got error %v, want %v", err, errClosed)
				}
			})
			within(t, "the server", func() {
				if line := <-asked; !strings.Contains(line, "CAPABILITY") {
					t.Errorf("the server got %q, want CAPABILITY", line)
				}
			})
		})
	}
}

// deadlineConn records the last deadline set.
type deadlineConn struct {
	net.Conn
	last time.Time
}

func (c *deadlineConn) SetDeadline(t time.Time) error {
	c.last = t
	return c.Conn.SetDeadline(t)
}

// TestDialTimeoutEnds: the dial timeout does not outlive the dial (EG0128).
func TestDialTimeoutEnds(t *testing.T) {
	pipe, srv := net.Pipe()
	defer srv.Close()
	go func() {
		io.WriteString(srv, "* OK hi\r\n")
		line, _ := bufio.NewReader(srv).ReadString('\n')
		io.WriteString(srv, "* CAPABILITY IMAP4rev1\r\n"+strings.Fields(line)[0]+" OK done\r\n")
	}()
	conn := &deadlineConn{Conn: pipe}
	within(t, "the client", func() {
		c, err := newClient(conn, 10*time.Second)
		if err != nil {
			t.Error(err)
		} else if c.Timeout != 0 || !conn.last.IsZero() {
			t.Errorf("Timeout %v and deadline %v are left, want none", c.Timeout, conn.last)
		}
	})
	pipe.Close()
}
