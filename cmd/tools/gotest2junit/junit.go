package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"
)

// textBudget is the raw output text a report starts from: each testcase's
// share, at most caseCap. XML escaping can grow text up to 5x (a newline is
// written as &#xA;), so renderJUnit then halves the share until the file is
// at most maxReport; the hub skips a report over 16 MiB (D7).
const (
	textBudget = 8 << 20
	maxReport  = 12 << 20
)

type xmlSuites struct {
	XMLName  xml.Name   `xml:"testsuites"`
	Tests    int        `xml:"tests,attr"`
	Failures int        `xml:"failures,attr"`
	Skipped  int        `xml:"skipped,attr"`
	Time     string     `xml:"time,attr"`
	Suites   []xmlSuite `xml:"testsuite"`
}

type xmlSuite struct {
	Name     string    `xml:"name,attr"`
	Tests    int       `xml:"tests,attr"`
	Failures int       `xml:"failures,attr"`
	Skipped  int       `xml:"skipped,attr"`
	Time     string    `xml:"time,attr"`
	Cases    []xmlCase `xml:"testcase"`
}

type xmlCase struct {
	Classname string     `xml:"classname,attr"`
	Name      string     `xml:"name,attr"`
	Time      string     `xml:"time,attr"`
	Failure   *xmlDetail `xml:"failure,omitempty"`
	Skipped   *xmlDetail `xml:"skipped,omitempty"`
}

type xmlDetail struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

// caseTextCap is each testcase's share of the text budget.
func caseTextCap(cases []testcase) int {
	n := 0
	for _, tc := range cases {
		if tc.Status != statusPass && len(tc.Output) > 0 {
			n++
		}
	}
	if n == 0 {
		return caseCap
	}
	per := textBudget / n
	if per > caseCap {
		per = caseCap
	}
	return per
}

// renderJUnit builds the report document, shrinking each testcase's text
// until the file fits maxReport (with no text left, names alone remain).
func renderJUnit(cases []testcase) []byte {
	limit := caseTextCap(cases)
	for {
		doc := renderWithLimit(cases, limit)
		if len(doc) <= maxReport || limit == 0 {
			return doc
		}
		if limit /= 2; limit < 256 {
			limit = 0
		}
	}
}

// renderWithLimit renders cases keeping the last limit bytes of each text.
// Package order follows first appearance in cases.
func renderWithLimit(cases []testcase, limit int) []byte {
	doc := xmlSuites{}
	index := map[string]int{}
	pkgTime := map[string]float64{}
	for _, tc := range cases {
		i, ok := index[tc.Package]
		if !ok {
			i = len(doc.Suites)
			index[tc.Package] = i
			doc.Suites = append(doc.Suites, xmlSuite{Name: xmlSafe(tc.Package)})
		}
		s := &doc.Suites[i]
		xc := xmlCase{Classname: xmlSafe(tc.Package), Name: xmlSafe(tc.Name), Time: seconds(tc.Elapsed)}
		text := xmlSafe(string(tail(tc.Output, limit)))
		switch tc.Status {
		case statusFail:
			xc.Failure = &xmlDetail{Message: "Failed", Text: text}
			s.Failures++
		case statusSkip:
			xc.Skipped = &xmlDetail{Message: "Skipped", Text: text}
			s.Skipped++
		}
		s.Tests++
		s.Cases = append(s.Cases, xc)
		pkgTime[tc.Package] += tc.Elapsed
	}
	total := 0.0
	for i := range doc.Suites {
		s := &doc.Suites[i]
		s.Time = seconds(pkgTime[s.Name])
		total += pkgTime[s.Name]
		doc.Tests += s.Tests
		doc.Failures += s.Failures
		doc.Skipped += s.Skipped
	}
	doc.Time = seconds(total)
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		// Every string is sanitised, so this cannot happen; keep the file valid anyway.
		buf.Reset()
		buf.WriteString(xml.Header + "<testsuites tests=\"0\"></testsuites>")
	}
	buf.WriteString("\n")
	return buf.Bytes()
}

func seconds(f float64) string { return strconv.FormatFloat(f, 'f', 3, 64) }

// xmlSafe drops what XML 1.0 cannot carry: invalid UTF-8 (including a rune
// cut by truncation), control characters other than tab, LF and CR, and
// U+FFFE/U+FFFF.
func xmlSafe(s string) string {
	ok := true
	for _, r := range s {
		if !xmlRune(r) {
			ok = false
			break
		}
	}
	if ok && utf8.ValidString(s) {
		return s
	}
	b := make([]rune, 0, len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !(r == utf8.RuneError && size <= 1) && xmlRune(r) {
			b = append(b, r)
		}
		i += size
	}
	return string(b)
}

func xmlRune(r rune) bool {
	if r == '\t' || r == '\n' || r == '\r' {
		return true
	}
	// Surrogates never come out of utf8 decoding; U+FFFD from invalid bytes is
	// filtered by the caller, a real one is kept.
	return r >= 0x20 && r != 0xFFFE && r != 0xFFFF
}

// renameTries and renameWait bound the retries when a reader holds the
// report open on Windows (D4).
var (
	renameTries = 10
	renameWait  = 100 * time.Millisecond
)

// writeReport writes data to path through a temp file and a rename, retrying
// while the target is held open, then falls back to writing it in place.
func writeReport(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// A unique temp name, so two runs in one module never rename each
	// other's half-written file.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	for i := 0; i < renameTries; i++ {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		time.Sleep(renameWait)
	}
	os.Remove(tmp)
	if werr := os.WriteFile(path, data, 0o644); werr != nil {
		return fmt.Errorf("rename: %v; direct write: %w", err, werr)
	}
	return nil
}
