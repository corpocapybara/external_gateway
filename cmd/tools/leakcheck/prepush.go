package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// allowRel is the optional gitignored file of whole lines (or paths, ref names, identity lines without their time) the
// pre-push check accepts, next to the terms file.
const allowRel = ".ai/leakcheck-allow.txt"

const pushHint = "leakcheck: push refused (EG0137): the commits above hold private details and this push would publish them. " +
	"Rewrite those commits; a deliberate false positive gets " + allowMarker + " on its line, or its whole line, path, ref or identity in " + allowRel

// loadAllow reads an allow file: one whole line per line, trimmed; blank and # lines are ignored.
func loadAllow(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	allow := map[string]bool{}
	for _, l := range strings.Split(strings.TrimPrefix(string(data), "\xef\xbb\xbf"), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			allow[l] = true
		}
	}
	return allow, nil
}

// pushRef is one line git gives a pre-push hook: what is pushed and what the remote has there now.
type pushRef struct{ localOid, remoteRef, remoteOid string }

func zeroOid(oid string) bool { return strings.Trim(oid, "0") == "" }

// runPrePush refuses a push whose new objects hold a term or a kind: file contents, paths, commit and tag headers and
// messages, and the name of the pushed ref. args are git's: the remote's name and URL. Hits name the commit and the file,
// never the value found: hook output ends up in logs and todos.
func runPrePush(args []string, dir string, stdin io.Reader, stderr io.Writer) int {
	var refs []pushRef
	sc := bufio.NewScanner(stdin)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) != 4 {
			return fail(stderr, fmt.Errorf("pre-push: unexpected input line with %d fields", len(f)))
		}
		if !zeroOid(f[1]) { // a deletion publishes nothing
			refs = append(refs, pushRef{f[1], f[2], f[3]})
		}
	}
	if err := sc.Err(); err != nil {
		return fail(stderr, err)
	}
	if len(refs) == 0 {
		return 0
	}
	root, err := mainCheckout(dir)
	if err != nil {
		return fail(stderr, err)
	}
	terms, err := loadTerms(root)
	if err != nil {
		return fail(stderr, err)
	}
	allow, err := loadAllow(filepath.Join(root, filepath.FromSlash(allowRel)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(stderr, err)
	}
	hits, err := pushHits(args[0], dir, refs, terms, allow)
	if err != nil {
		return fail(stderr, err)
	}
	if len(hits) == 0 {
		return 0
	}
	const most = 50
	for i, h := range hits {
		if i == most {
			fmt.Fprintf(stderr, "leakcheck: ... and %d more\n", len(hits)-most)
			break
		}
		fmt.Fprintf(stderr, "leakcheck: %s\n", h)
	}
	fmt.Fprintln(stderr, pushHint)
	return 1
}

// pushRevs are the rev-list arguments for what the push publishes: the pushed objects without those the remote is known
// to have. A forced push (the remote's commit is not an ancestor, or not known here) counts nothing as known: it is the
// push that replaces history, so all of it is scanned.
func pushRevs(remote, dir string, refs []pushRef) []string {
	revs, known := []string{}, []string{"--not", "--remotes=" + remote}
	for _, r := range refs {
		revs = append(revs, r.localOid)
		if zeroOid(r.remoteOid) {
			continue
		}
		if _, err := git(dir, "merge-base", "--is-ancestor", r.remoteOid, r.localOid); err != nil {
			known = nil
		} else if known != nil {
			known = append(known, r.remoteOid)
		}
	}
	return append(revs, known...)
}

func pushHits(remote, dir string, refs []pushRef, terms []string, allow map[string]bool) ([]string, error) {
	var hits []string
	for _, r := range refs {
		if found := matchTerms(r.remoteRef, terms); len(found) > 0 && !allow[r.remoteRef] {
			hits = append(hits, fmt.Sprintf("ref %s: %s", redact(r.remoteRef, terms), describe(found)))
		}
	}
	scan := func(where, text string, terms []string) {
		scanLines(text, terms, allow, func(n int, found []string) {
			hits = append(hits, fmt.Sprintf("%s:%d: %s", where, n, describe(found)))
		})
	}

	out, err := git(dir, append([]string{"--no-replace-objects", "-c", "core.quotePath=false", "rev-list", "--reverse", "--objects"},
		pushRevs(remote, dir, refs)...)...)
	if err != nil {
		return nil, err
	}
	type object struct{ oid, path string }
	var objects []object
	var commits bytes.Buffer
	cf := &catFile{dir: dir}
	defer cf.kill()
	for _, l := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		oid, path, _ := strings.Cut(l, " ")
		if oid == "" {
			continue
		}
		typ, data, err := cf.readAny(oid)
		if err != nil {
			return nil, err
		}
		switch typ {
		case "tree": // its new paths come from the commits' diffs below
		case "blob":
			objects = append(objects, object{oid, path})
		default:
			if typ == "commit" {
				commits.WriteString(oid + "\n")
			}
			// Header lines hold the author, committer or tagger; the message follows. The line number counts both.
			scan(typ+" "+short(oid)+" header and message", dropTimes(string(data)), terms)
		}
	}

	// The files each new commit changes, oldest commit first: they give every new path and name the commit that brought
	// a blob in. -c lists of a merge only what differs from all parents; the rest is in the parents' own commits.
	first := map[string]blobRef{}
	if commits.Len() > 0 {
		cmd := gitCommand(dir, "--no-replace-objects", "diff-tree", "--stdin", "--root", "-r", "-c", "-z", "--raw", "--no-abbrev",
			"--no-renames", "--no-ext-diff")
		var errOut bytes.Buffer
		cmd.Stdin, cmd.Stderr = &commits, &errOut
		raw, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git diff-tree: %v: %s", err, strings.TrimSpace(errOut.String()))
		}
		commit, seen := "", map[string]bool{}
		for f := strings.Split(string(raw), "\x00"); len(f) > 0; f = f[1:] {
			rec := strings.TrimPrefix(f[0], "\n")
			if !strings.HasPrefix(rec, ":") {
				if rec != "" {
					commit = strings.Fields(rec)[0]
				}
				continue
			}
			// One colon, old mode and old id per parent: :oldmode.. newmode oldoid.. newoid status, a status letter each.
			parents := len(rec) - len(strings.TrimLeft(rec, ":"))
			c := strings.Fields(rec)
			if len(c) != 2*parents+3 || len(f) < 2 {
				return nil, fmt.Errorf("git diff-tree: unexpected record of %d fields", len(c))
			}
			path := f[1]
			f = f[1:]
			oid, status := c[2*parents+1], c[2*parents+2]
			if _, ok := first[oid]; !ok {
				first[oid] = blobRef{oid, commit, path}
			}
			if strings.Trim(status, "A") != "" || seen[path] {
				continue
			}
			seen[path] = true
			if found := matchTerms(path, terms); len(found) > 0 && !allow[path] {
				hits = append(hits, fmt.Sprintf("commit %s path %s: %s", short(commit), redact(path, terms), describe(found)))
			}
		}
	}

	for _, o := range objects {
		data, err := cf.read(o.oid, "blob")
		if err != nil {
			return nil, err
		}
		ref, ok := first[o.oid]
		if !ok {
			ref = blobRef{o.oid, o.oid, o.path}
		}
		text, use := blobText(data, terms)
		scan(fmt.Sprintf("commit %s file %s", short(ref.commit), redact(ref.path, terms)), text, use)
	}
	return hits, cf.finish()
}

// scanLines calls fn with the number (from 1) and the terms and kinds of each line of text that holds any and is not in
// allow.
func scanLines(text string, terms []string, allow map[string]bool, fn func(n int, found []string)) {
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if allow[strings.TrimSpace(line)] {
			continue
		}
		if found := lineHits(line, terms); len(found) > 0 {
			fn(i+1, found)
		}
	}
}

var identityTime = regexp.MustCompile(`(?m)^((?:author|committer|tagger) .*>) \d+ [+-]\d+$`)

// dropTimes cuts the time off the identity lines of a commit or tag, so that one line of the allow file covers them all.
func dropTimes(raw string) string { return identityTime.ReplaceAllString(raw, "$1") }

func short(oid string) string {
	if len(oid) > 12 {
		return oid[:12]
	}
	return oid
}

// describe names what was found without its value: a kind by its name, a term only as a term.
func describe(found []string) string {
	var out []string
	term := false
	for _, f := range found {
		if strings.HasPrefix(f, "<") {
			out = append(out, strings.Trim(f, "<>"))
		} else if !term {
			term = true
			out = append(out, "private name ("+termsRel+" or a config host)")
		}
	}
	return strings.Join(out, ", ")
}

// redact replaces what a path or ref name holds of terms and kinds by ***: longer terms first, so that a shorter one
// inside leaves no rest, and every kind by shape alone, as the line that proves it (a session id) may be elsewhere.
func redact(s string, terms []string) string {
	bare := func(t string) string { return strings.Trim(t, "*") }
	found := append([]string(nil), matchTerms(s, terms)...)
	sort.SliceStable(found, func(i, j int) bool { return len(bare(found[i])) > len(bare(found[j])) })
	for _, f := range found {
		if !strings.HasPrefix(f, "<") {
			s = regexp.MustCompile("(?i)"+regexp.QuoteMeta(bare(f))).ReplaceAllString(s, "***")
		}
	}
	for _, k := range kinds {
		s = k.re.ReplaceAllString(s, "***")
	}
	return s
}
