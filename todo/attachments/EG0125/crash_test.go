//go:build egprobe

package probe

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"

	"github.com/emersion/go-imap/client"
)

func TestShortFetch(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		c, _ := l.Accept()
		r := bufio.NewReader(c)
		c.Write([]byte("* OK hi\r\n"))
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			c.Write([]byte("* 5 FETCH\r\n" + strings.Fields(line)[0] + " OK done\r\n"))
		}
	}()
	c, err := client.Dial(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Timeout = 3 * time.Second
	t.Log(c.Login("u", "p"))
	set := new(imap.SeqSet)
	set.AddNum(7)
	c.SetState(imap.SelectedState, nil)
	ch := make(chan *imap.Message, 4)
	t.Log(c.UidFetch(set, []imap.FetchItem{imap.FetchUid}, ch))
}
