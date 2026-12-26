package email

import (
	"encoding/json"
	"strings"

	"github.com/emersion/go-imap"
)

// Addresses are the addresses of one envelope field. In text and JSON they are
// one string, joined by "; "; the sender policy matches each one (EG0129).
type Addresses []string

func (a Addresses) String() string { return strings.Join(a, "; ") }

func (a Addresses) MarshalJSON() ([]byte, error) { return json.Marshal(a.String()) }

// newAddresses writes an address with an empty local part as @host, so that the
// sender policy sees its domain, and one without a host as its local part.
func newAddresses(addrs []*imap.Address) Addresses {
	list := make(Addresses, len(addrs))
	for i, a := range addrs {
		list[i] = a.MailboxName
		if a.HostName != "" {
			list[i] += "@" + a.HostName
		}
	}
	return list
}
