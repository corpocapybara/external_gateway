package email

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/commands"

	"github.com/external_gateway/internal/connectors/third_party/go-imap/client"
)

// MoveRequest names the one message MoveMessage moves.
type MoveRequest struct {
	Mailbox string
	UID     uint32
	// MessageID must equal the Message-ID header of the message at UID (line
	// folding and outer white space aside), or nothing is moved.
	MessageID   string
	Destination string
	// CheckFrom, when set, sees the message's From (as ReadMessage returns it)
	// before anything changes; its error refuses the move.
	CheckFrom func(from Addresses) error
}

// MoveMessage moves one message to another mailbox: UID MOVE when the server
// has it, else UID COPY, UID STORE +FLAGS \Deleted and UID EXPUNGE of that one
// uid. A server with neither MOVE nor UIDPLUS is refused before any change:
// go-imap's own UidMove would fall back to a plain EXPUNGE, which also removes
// every other message flagged \Deleted (EG0124 D2). The destination is never
// created.
func (c *Connector) MoveMessage(cfg *Config, req MoveRequest) error {
	if req.UID == 0 {
		return errors.New("uid must be at least 1")
	}
	wantID := normalizeMessageID(req.MessageID)
	if wantID == "" {
		return errors.New("message_id must not be blank")
	}
	if req.Mailbox == "" || req.Destination == "" {
		return errors.New("mailbox and destination must not be empty")
	}
	if strings.EqualFold(req.Mailbox, req.Destination) {
		return fmt.Errorf("message is already in %s", req.Destination)
	}

	imapClient, err := dialImap(cfg)
	if err != nil {
		return err
	}
	// LOGOUT, never CLOSE: CLOSE expunges everything flagged \Deleted.
	defer imapClient.Logout()

	hasMove, err := imapClient.Support("MOVE")
	if err != nil {
		return fmt.Errorf("imap capability: %w", err)
	}
	if !hasMove {
		hasUIDPlus, err := imapClient.Support("UIDPLUS")
		if err != nil {
			return fmt.Errorf("imap capability: %w", err)
		}
		if !hasUIDPlus {
			return errors.New("imap server supports neither MOVE nor UIDPLUS; nothing was moved")
		}
	}

	mbox, err := imapClient.Select(req.Mailbox, false)
	if err != nil {
		return fmt.Errorf("selecting %s: %w", req.Mailbox, err)
	}
	if mbox.ReadOnly {
		return fmt.Errorf("mailbox %s is read-only; nothing was moved", req.Mailbox)
	}

	gotID, from, err := fetchMessageID(imapClient, req.UID)
	if err != nil {
		return err
	}
	if gotID == "" {
		return fmt.Errorf("message at uid %d in %s has no Message-ID header; nothing was moved", req.UID, req.Mailbox)
	}
	if gotID != wantID {
		return fmt.Errorf("message_id does not match the message at uid %d in %s; nothing was moved", req.UID, req.Mailbox)
	}
	if req.CheckFrom != nil {
		if err := req.CheckFrom(from); err != nil {
			return err
		}
	}

	set := new(imap.SeqSet)
	set.AddNum(req.UID)
	if hasMove {
		if err := runUID(imapClient, &commands.Move{SeqSet: set, Mailbox: req.Destination}); err != nil {
			return fmt.Errorf("moving uid %d to %s: %w", req.UID, req.Destination, err)
		}
		return nil
	}
	if err := imapClient.UidCopy(set, req.Destination); err != nil {
		return fmt.Errorf("copying uid %d to %s: %w", req.UID, req.Destination, err)
	}
	// From here a failure leaves a copy in the destination and, unless only the
	// reply was lost, the original in the source; removing the copy would need
	// another delete (EG0124 D7).
	item := imap.FormatFlagsOp(imap.AddFlags, true)
	if err := imapClient.UidStore(set, item, []interface{}{imap.DeletedFlag}, nil); err != nil {
		return fmt.Errorf("uid %d was copied to %s but may still be in %s: flagging it deleted: %w", req.UID, req.Destination, req.Mailbox, err)
	}
	if err := runUID(imapClient, uidExpunge{set}); err != nil {
		return fmt.Errorf("uid %d was copied to %s but may still be in %s, flagged deleted: removing it: %w", req.UID, req.Destination, req.Mailbox, err)
	}
	return nil
}

// runUID sends cmd as a UID command and returns the server's NO or BAD as an error.
func runUID(c *client.Client, cmd imap.Commander) error {
	status, err := c.Execute(&commands.Uid{Cmd: cmd}, nil)
	if err != nil {
		return err
	}
	return status.Err()
}

// uidExpunge is the EXPUNGE of UID EXPUNGE (RFC 4315), which go-imap v1 lacks.
// Send it only through runUID: without UID it would not be a valid command.
type uidExpunge struct{ set *imap.SeqSet }

func (e uidExpunge) Command() *imap.Command {
	return &imap.Command{Name: "EXPUNGE", Arguments: []interface{}{e.set}}
}

// fetchMessageID returns the normalized Message-ID header ("" when the message
// has none) and the From of the message at uid in the selected mailbox, without
// setting \Seen.
func fetchMessageID(c *client.Client, uid uint32) (id string, from Addresses, err error) {
	set := new(imap.SeqSet)
	set.AddNum(uid)
	section := &imap.BodySectionName{
		BodyPartName: imap.BodyPartName{Specifier: imap.HeaderSpecifier, Fields: []string{"Message-ID"}},
		Peek:         true,
	}
	items := []imap.FetchItem{imap.FetchUid, imap.FetchEnvelope, section.FetchItem()}
	messages := make(chan *imap.Message, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.UidFetch(set, items, messages)
	}()
	// Drain before any return, as in ReadMessage (EG0071).
	var msg *imap.Message
	for m := range messages {
		if msg == nil && m.Uid == uid && m.Envelope != nil {
			msg = m
		}
	}
	if err := <-done; err != nil {
		return "", nil, fmt.Errorf("fetching uid %d: %w", uid, err)
	}
	if msg == nil {
		return "", nil, fmt.Errorf("message uid %d not found", uid)
	}
	for _, literal := range msg.Body {
		if id, err = headerMessageID(literal); err != nil {
			return "", nil, fmt.Errorf("uid %d: %w", uid, err)
		}
		break // one section was asked for
	}
	return id, newAddresses(msg.Envelope.From), nil
}

// headerMessageID returns the first Message-ID of a header section, normalized,
// or "" when there is none. A server that answers NIL gives a nil section.
func headerMessageID(section io.Reader) (string, error) {
	if section == nil {
		return "", nil
	}
	header, err := textproto.NewReader(bufio.NewReader(section)).ReadMIMEHeader()
	if err != nil && !errors.Is(err, io.EOF) {
		// Not wrapped: textproto quotes the line, which is mail content.
		return "", errors.New("its Message-ID header is malformed; nothing was moved")
	}
	return normalizeMessageID(header.Get("Message-ID")), nil
}

// normalizeMessageID turns each run of white space, line folding included, into
// one space and drops it at both ends: textproto unfolds the header that way, so
// a caller's raw, folded value compares equal.
func normalizeMessageID(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
