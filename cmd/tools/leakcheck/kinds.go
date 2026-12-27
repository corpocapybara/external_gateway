package main

import (
	"regexp"
	"strings"
	"unicode/utf16"
)

// kind is a built-in class of private detail found by shape, with no entry in the terms file (EG0137). A match counts
// only when keep (nil: always) accepts the line and the match's submatches.
type kind struct {
	name string
	re   *regexp.Regexp
	keep func(line string, m []string) bool
}

const uuidPat = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

var kinds = []kind{
	{
		name: "<local user path>",
		// C:\Users\NAME, /c/Users/NAME, /mnt/c/Users/NAME; a name starting with a placeholder sign (<, %, $, {) is no match.
		re:   regexp.MustCompile(`(?i)(?:\b[a-z]:|(?:^|[^\w/])/[a-z]|/mnt/[a-z]|/cygdrive/[a-z])[\\/]+users[\\/]+([^\s\\/"'` + "`" + `<>|:*?%${}()\[\],;]+)`),
		keep: realUser,
	},
	{
		name: "<local user path>",
		// macOS and Linux homes, only at the start of a path or file URL: /api/users/x and /srv/home/x are none.
		re:   regexp.MustCompile(`(?:^|[\s"'` + "`" + `(\[<>,=:]|file://)(?:/Users|/home)/([A-Za-z0-9._-]+)`),
		keep: realUser,
	},
	{
		name: "<local user path>",
		// The folder name Claude Code derives from a path: C--Users-NAME-...
		re:   regexp.MustCompile(`(?i)\b[a-z]--users-([a-z0-9._]+)`),
		keep: realUser,
	},
	{
		name: "<session id>",
		re:   regexp.MustCompile(`(?i)(?:^|[^0-9a-f])(` + uuidPat + `)`),
		keep: func(line string, m []string) bool {
			if strings.Trim(m[1], "0-") == "" {
				return false
			}
			low := strings.ToLower(line)
			return strings.Contains(low, "session") || strings.Contains(low, "claude") || strings.Contains(low, "local_"+strings.ToLower(m[1]))
		},
	},
	{
		name: "<session id>",
		// The id in a claude.ai/code/session_... link, which cloud sessions put into commit messages.
		re: regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:session|cse)_0[0-9A-Za-z]{20,}`),
	},
	{
		name: "<token>",
		re: regexp.MustCompile(`(?:^|[^A-Za-z0-9_])(?:glpat-[\w-]{15,}|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_\w{30,}|xox[abcdeprs]-[A-Za-z0-9%/+-]{20,}` +
			`|AKIA[0-9A-Z]{16}|AIza[\w-]{35}|ya29\.[\w-]{20,}|1//0[\w-]{30,}|GOCSPX-[\w-]{20,}|sk-[A-Za-z0-9_-]{24,}|ATATT[\w-]{20,}` +
			`|eyJ[\w-]{15,}\.eyJ[\w-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY)`),
	},
}

// placeholderUsers are names docs and tests use where a real account name would stand, and stock CI and container accounts.
var placeholderUsers = map[string]bool{"you": true, "me": true, "user": true, "username": true, "name": true, "jdoe": true,
	"public": true, "default": true, "runneradmin": true, "x": true, "runner": true, "node": true, "ubuntu": true, "vscode": true}

func realUser(_ string, m []string) bool {
	n := strings.ToLower(strings.Trim(m[1], "."))
	return n != "" && n != "…" && !placeholderUsers[n]
}

// matchKinds returns the names of the kinds found in line, each once.
func matchKinds(line string) []string {
	var found []string
	for _, k := range kinds {
		if len(found) > 0 && found[len(found)-1] == k.name {
			continue
		}
		for _, m := range k.re.FindAllStringSubmatch(line, -1) {
			if k.keep == nil || k.keep(line, m) {
				found = append(found, k.name)
				break
			}
		}
	}
	return found
}

// minBinaryTerm is the shortest term looked for in binary data: shorter ones turn up in compressed bytes by chance.
const minBinaryTerm = 4

// blobText returns a blob as text and the terms to look for in it. UTF-16 with a byte order mark is decoded; other data
// with a NUL in its first 8000 bytes (git's own test) is binary and drops the terms shorter than minBinaryTerm.
func blobText(data []byte, terms []string) (string, []string) {
	if len(data) >= 2 && (data[0] == 0xff && data[1] == 0xfe || data[0] == 0xfe && data[1] == 0xff) {
		lo, hi := 0, 1
		if data[0] == 0xfe {
			lo, hi = 1, 0
		}
		u := make([]uint16, 0, len(data)/2)
		for i := 2; i+1 < len(data); i += 2 {
			u = append(u, uint16(data[i+lo])|uint16(data[i+hi])<<8)
		}
		return string(utf16.Decode(u)), terms
	}
	head := data
	if len(head) > 8000 {
		head = head[:8000]
	}
	if strings.IndexByte(string(head), 0) < 0 {
		return string(data), terms
	}
	var long []string
	for _, t := range terms {
		if len(strings.Trim(t, "*")) >= minBinaryTerm {
			long = append(long, t)
		}
	}
	return string(data), long
}
