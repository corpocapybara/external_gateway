package client

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"strings"
	"testing"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/responses"

	"github.com/external_gateway/internal/connectors/email/emailtest"
)

// itemNames is a FETCH response whose two item names have n bytes together.
func itemNames(n int) string {
	a, b := strings.Repeat("a", n/2), strings.Repeat("b", n-n/2)
	return fmt.Sprintf("* 1 FETCH (%s secret \"%s\" secret)\r\n", a, b)
}

// overLimit are responses over a limit. The parser sees a line end only after item
// names, which are checked in a whole response, and after a literal's length, where
// it would allocate the literal next (EG0130).
var overLimit = []struct {
	name, resp string
	want       error
}{
	{"nested", "* secret " + strings.Repeat("(", maxDepth+1), errDepth},
	{"nested in a status", "* OK [secret " + strings.Repeat("(", maxDepth+1), errDepth},
	{"nested after closed lists", "* secret (" + strings.Repeat("()", 5) + " \")))\" BODY[)))] " + strings.Repeat("(", maxDepth), errDepth},
	{"literal", fmt.Sprintf("* secret {%d}\r\n", maxLiterals+1), errLiterals},
	{"literal+", fmt.Sprintf("* secret {%d+}\r\n", maxLiterals+1), errLiterals},
	{"literal over 32 bits", "* secret {4294967296}\r\n", errLiterals},
	{"literals together", fmt.Sprintf("* secret {1}\r\nx {%d}\r\n", maxLiterals), errLiterals},
	{"text", "* secret \"" + strings.Repeat("a", maxText), errText},
	{"text without a line end", "* OK secret " + strings.Repeat("a", maxText), errText},
	{"unended literal length", "* secret {" + strings.Repeat("1", maxText), errText},
	{"atom", "* secret " + strings.Repeat("a", maxAtom+1), errAtom},
	{"atom whose error ReadResp drops", "* " + strings.Repeat("a", maxAtom+1), errAtom},
	{"tag", strings.Repeat("a", maxAtom+1), errAtom},
	{"list in an atom", "* secret BODY[" + strings.Repeat("(", maxAtom), errAtom},
	{"quoted item name", `* 1 FETCH ("BODY[` + strings.Repeat("(", maxDepth+1) + `]" secret)` + "\r\n", errNames},
	{"item names together", itemNames(maxNames + 1), errNames},
	{"literal in an item name", "* 1 FETCH (BODY[{4294967295}] secret)\r\n", errName},
	{"literal in a quoted item name", "* 1 FETCH (UID 1 \"BODY[({4294967295}]\" secret)\r\n", errName},
	{"item names after the name", strings.Replace(itemNames(maxNames+1), "1 FETCH", "fetch 1", 1), errNames},
}

// TestResponseLimits: a response over a limit ends the connection with an error
// that names the limit and nothing of the response (EG0130).
func TestResponseLimits(t *testing.T) {
	// The server keeps the connection open: only the client can end it.
	closed := func(srv net.Conn, resp string) <-chan error {
		end := make(chan error, 1)
		go func() {
			io.WriteString(srv, resp)
			_, err := srv.Read(make([]byte, 1))
			end <- err
		}()
		return end
	}
	for _, tc := range overLimit {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, srv, _ := pipeClient(t)
			end := closed(srv, tc.resp)
			within(t, "the reader", func() { <-c.LoggedOut() })
			var srvErr error
			within(t, "the server", func() { srvErr = <-end })
			if srvErr != io.EOF {
				t.Errorf("the server reads %v, want EOF", srvErr)
			}
			if err := c.closedErr(); !errors.Is(err, errClosed) || err.Error() != errClosed.Error()+": "+tc.want.Error() {
				t.Errorf("commands return %q, want %q", err, tc.want)
			}
		})
	}
	t.Run("greeting nested", func(t *testing.T) {
		t.Parallel()
		conn, srv := net.Pipe()
		defer conn.Close()
		end := closed(srv, "* "+strings.Repeat("(", maxDepth+1))
		var err error
		within(t, "the client", func() {
			_, err = New(conn)
			<-end
		})
		if !errors.Is(err, errDepth) {
			t.Errorf("got error %v, want %v", err, errDepth)
		}
	})
}

// TestLimitsAfterStartTLS: the limits hold on the upgraded connection too (EG0130).
func TestLimitsAfterStartTLS(t *testing.T) {
	certs, err := emailtest.NewTLS()
	if err != nil {
		t.Fatal(err)
	}
	c, srv, _ := pipeClient(t)
	end := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(srv).ReadString('\n')
		if err != nil {
			end <- err
			return
		}
		io.WriteString(srv, strings.Fields(line)[0]+" OK go\r\n")
		conn := tls.Server(srv, certs.Server)
		io.WriteString(conn, "* secret "+strings.Repeat("(", maxDepth+1))
		_, err = conn.Read(make([]byte, 1))
		end <- err
	}()
	within(t, "STARTTLS", func() { err = c.StartTLS(&tls.Config{RootCAs: certs.Roots, ServerName: "127.0.0.1"}) })
	if err != nil {
		t.Fatal(err)
	}
	within(t, "the reader", func() { <-c.LoggedOut() })
	within(t, "the server", func() { err = <-end })
	if err != io.EOF {
		t.Errorf("the server reads %v, want EOF", err)
	}
	if err := c.closedErr(); err == nil || err.Error() != errClosed.Error()+": "+errDepth.Error() {
		t.Errorf("commands return %q, want %q", err, errDepth)
	}
}

// parse reads resp times times on one connection, as readOnce does.
func parse(resp string, times int) error {
	in := make([]io.Reader, times)
	for i := range in {
		in[i] = strings.NewReader(resp)
	}
	l := newLimitReader(imap.NewReader(bufio.NewReader(io.MultiReader(in...))))
	for range times {
		if _, err := l.readResp(); err != nil {
			return err
		}
	}
	return nil
}

// atLimit are responses exactly at a limit.
var atLimit = map[string]string{
	"nested": "* x " + strings.Repeat("(", maxDepth) + "x" + strings.Repeat(")", maxDepth) + "\r\n",
	"text":   `* x "` + strings.Repeat("a", maxText-8) + "\"\r\n",
	"info":   "* OK " + strings.Repeat("a", maxText-7) + "\r\n",
	"atom":   "* x " + strings.Repeat("a", maxAtom-1) + "\r\n", // and the CR
	"names":  itemNames(maxNames),
}

// TestLimitBoundaries: a response exactly at a limit is parsed, and a refused
// literal allocates nothing of its size (EG0130).
func TestLimitBoundaries(t *testing.T) {
	for name, resp := range atLimit {
		t.Run("at "+name, func(t *testing.T) {
			t.Parallel()
			if err := parse(resp, 1); err != nil {
				t.Error(err)
			}
		})
	}
	// The literal's bytes are missing, so this one ends at the end of the input.
	if err := parse(fmt.Sprintf("* x {%d}\r\n", maxLiterals), 1); err != io.EOF {
		t.Errorf("literal: got error %v, want EOF", err)
	}
	if err := parse("* x {secret}\r\n", 1); !imap.IsParseError(err) {
		t.Errorf("literal length that is no number: got error %v, want a parse error", err)
	}
	for _, tc := range overLimit {
		t.Run("over "+tc.name, func(t *testing.T) {
			// The literal cases run alone, before the parallel ones start.
			if tc.want != errLiterals {
				t.Parallel()
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			err := parse(tc.resp, 1)
			runtime.ReadMemStats(&after)
			if err != tc.want {
				t.Errorf("got error %v, want %v", err, tc.want)
			}
			if n := after.TotalAlloc - before.TotalAlloc; tc.want == errLiterals && n > 1<<20 {
				t.Errorf("%d bytes allocated", n)
			}
		})
	}
}

// TestWithinLimits: ordinary responses are read whole, and every limit starts
// anew with each response (EG0130).
func TestWithinLimits(t *testing.T) {
	anew := func(name, resp string, times int) {
		t.Run("anew "+name, func(t *testing.T) {
			t.Parallel()
			if err := parse(resp, times); err != nil {
				t.Error(err)
			}
		})
	}
	for name, resp := range atLimit {
		anew(name, resp, 2)
	}
	const literal = 17 << 20
	anew("literals", fmt.Sprintf("* x {%d}\r\n%s\r\n", literal, strings.Repeat("a", literal)), maxLiterals/literal+1)
	// Only lists in each other count: every way to close one, and many addresses.
	anew("closed lists", "* x (a) (a b) (()) ((a)(b)) (\"q)\") ({1}\r\n)) (NIL) (a ()) "+strings.Repeat("(", maxDepth)+strings.Repeat(")", maxDepth)+"\r\n", 1)
	anew("addresses", "* 1 FETCH (ENVELOPE (NIL NIL ("+strings.Repeat(`("n" NIL "a" "b.c")`, 4*maxDepth)+")))\r\n", 1)
	anew("strings of another response", strings.Replace(itemNames(maxNames+1), "FETCH", "OTHER", 1), 1)
	// The parser looks at this quote twice, as an atom and as a field.
	anew("quoted first field", `* "`+strings.Repeat("(", 2*maxDepth)+"\"\r\n", 2)

	c, srv, _ := pipeClient(t)
	const numbers = 1_000_000
	subject := strings.Repeat("(", 2*maxDepth)
	body := strings.Repeat("(", 17<<20)
	go func() {
		r := bufio.NewReader(srv)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			for range 2 {
				fmt.Fprintf(srv, "* LISTS %s\r\n", strings.Repeat("()", 3*maxDepth))
				fmt.Fprintf(srv, "* SUBJECT \"%s\"\r\n", subject)
				fmt.Fprintf(srv, "* BODY {%d}\r\n%s\r\n", len(body), body)
				io.WriteString(srv, "* SEARCH"+strings.Repeat(" 1234567", numbers)+"\r\n")
			}
			io.WriteString(srv, strings.Fields(line)[0]+" OK done\r\n")
		}
	}()

	got := map[string]int{}
	c.registerHandler(responses.HandlerFunc(func(resp imap.Resp) error {
		data, ok := resp.(*imap.DataResp)
		if !ok || len(data.Fields) == 0 || data.Fields[0] == "SEARCH" {
			return responses.ErrUnhandled
		}
		switch name := data.Fields[0].(string); name {
		case "LISTS":
			got[name] += len(data.Fields) - 1
		case "SUBJECT":
			if data.Fields[1] == subject {
				got[name]++
			}
		case "BODY":
			if b, _ := io.ReadAll(data.Fields[1].(imap.Literal)); string(b) == body {
				got[name]++
			}
		}
		return nil
	}))
	c.SetState(imap.SelectedState, &imap.MailboxStatus{})
	// The handler keeps the numbers of the last response only.
	ids, err := c.Search(imap.NewSearchCriteria())
	if err != nil || len(ids) != numbers {
		t.Errorf("SEARCH: %d numbers and error %v, want %d", len(ids), err, numbers)
	}
	if want := map[string]int{"LISTS": 6 * maxDepth, "SUBJECT": 2, "BODY": 2}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("read %v, want %v", got, want)
	}
}
