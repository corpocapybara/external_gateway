package teleport

import (
	"bufio"
	"io"
	"strings"
)

// ReadLines calls onLine for every line of r, cutting a line at MaxLineBytes
// and dropping the rest of it, until EOF or a read error.
func ReadLines(r io.Reader, onLine func(string)) {
	br := bufio.NewReaderSize(r, 4096)
	var b strings.Builder
	cut := false
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 && !cut {
			room := MaxLineBytes - b.Len()
			if len(chunk) >= room {
				chunk = chunk[:room]
				cut = true
			}
			b.Write(chunk)
		}
		if err != nil {
			if b.Len() > 0 {
				onLine(b.String())
			}
			return
		}
		if !isPrefix {
			onLine(b.String())
			b.Reset()
			cut = false
		}
	}
}
