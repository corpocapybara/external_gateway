package client

import (
	"errors"
	"strconv"
	"strings"

	"github.com/emersion/go-imap"
)

// EG0130: what one response may hold. go-imap's parser recurses for each list,
// allocates a literal's announced size and copies an atom for each character of
// it, and neither a stack overflow nor running out of memory can be recovered.
// Measured in docs/design/EG0130-imap-response-limits.md.
const (
	maxLists    = 100_000   // lists opened; nested, they take 32 MiB of stack
	maxAtom     = 8 << 10   // bytes of one atom and the separators around it
	maxText     = 16 << 20  // bytes outside literals
	maxLiterals = 256 << 20 // bytes announced by literals
	maxNames    = 8 << 10   // bytes of a FETCH response's item names together
)

// The errors of a response over a limit. They are no parse errors, after which
// the client would read on in the middle of the response.
var (
	errLists    = errors.New("imap: a server response opens more than 100000 lists")
	errAtom     = errors.New("imap: a server response has an atom of more than 8 KiB")
	errText     = errors.New("imap: a server response has more than 16 MiB outside literals")
	errLiterals = errors.New("imap: a server response has more than 256 MiB of literals")
	errNames    = errors.New("imap: a server response has more than 8 KiB of FETCH item names")
)

// limitReader hands responses to go-imap's parser and fails once one is over a
// limit. The parser looks at the first character of each field, puts it back and
// reads it again, so a character read after UnreadRune tells what follows: '('
// opens a list, '"' a quoted string. Everything else is read as atoms.
type limitReader struct {
	*imap.Reader // the connection's

	lists, text, atom int
	literals          uint64

	putBack bool  // UnreadRune was the last call
	quoted  bool  // in a quoted string, or the separators after it
	size    int   // bytes of the last rune
	list    int   // 1 when the last rune was counted as a list
	err     error // the limit passed; it stays, because ReadResp drops some errors
}

// readResp reads the next response from resps, a parser on l.
func (l *limitReader) readResp(resps *imap.Reader) (imap.Resp, error) {
	*l = limitReader{Reader: l.Reader}
	resp, err := imap.ReadResp(resps)
	if err != nil {
		return nil, err
	}
	if l.err = checkNames(resp); l.err != nil {
		return nil, l.err
	}
	return resp, nil
}

// checkNames limits the item names of a FETCH response. imap.Message.Parse hands
// them to a recursive parser of its own, which limitReader does not see, and a
// quoted name has no limit but maxText.
func checkNames(resp imap.Resp) error {
	name, fields, ok := imap.ParseNamedResp(resp)
	if !ok || name != "FETCH" || len(fields) < 2 {
		return nil
	}
	items, _ := fields[1].([]interface{})
	n := 0
	for i := 0; i < len(items); i += 2 {
		if s, ok := items[i].(string); ok {
			n += len(s)
		}
	}
	if n > maxNames {
		return errNames
	}
	return nil
}

func (l *limitReader) ReadRune() (r rune, size int, err error) {
	if l.err != nil {
		return 0, 0, l.err
	}
	if r, size, err = l.Reader.ReadRune(); err != nil {
		return r, size, err
	}
	l.size, l.list = size, 0
	if l.putBack {
		l.putBack, l.quoted, l.atom = false, r == '"', 0
		if r == '(' {
			l.list = 1
		}
	}
	l.lists += l.list
	l.text += size
	if !l.quoted {
		l.atom += size
	}
	switch {
	case l.lists > maxLists:
		l.err = errLists
	case l.atom > maxAtom:
		l.err = errAtom
	case l.text > maxText:
		l.err = errText
	}
	return r, size, l.err
}

func (l *limitReader) UnreadRune() error {
	if err := l.Reader.UnreadRune(); err != nil {
		return err
	}
	l.lists -= l.list
	l.text -= l.size
	l.size, l.list = 0, 0
	l.putBack = true
	return nil
}

// ReadString reads byte by byte, so that a text without delim ends at the limit.
// The parser reads up to a '}' only for the length of a literal, whose memory it
// allocates next.
func (l *limitReader) ReadString(delim byte) (string, error) {
	var s strings.Builder
	for b := make([]byte, 1); l.err == nil; {
		if _, err := l.Reader.Read(b); err != nil {
			return s.String(), err
		}
		s.WriteByte(b[0])
		if l.text++; l.text > maxText {
			l.err = errText
		} else if b[0] == delim {
			break
		}
	}
	if delim == '}' && l.err == nil {
		// A length that is no number is the parser's error.
		n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSuffix(s.String(), "}"), "+"), 10, 32)
		if l.literals += n; l.literals > maxLiterals {
			l.err = errLiterals
		}
	}
	return s.String(), l.err
}
